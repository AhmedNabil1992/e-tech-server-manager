package nativebackup

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type Config struct {
	Engine                                                            string
	Programmable                                                      string // explicit include or exclude for routines, triggers and events
	Databases                                                         []string
	DefaultsFile, Socket, Mount, Repository, PasswordFile, StatusFile string
}

var dbName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_$-]{0,63}$`)

func Load() (Config, error) {
	c := Config{Engine: os.Getenv("GATE_BACKUP_ENGINE"), Programmable: os.Getenv("GATE_BACKUP_PROGRAMMABLE"), DefaultsFile: os.Getenv("GATE_BACKUP_DEFAULTS_FILE"), Socket: os.Getenv("GATE_BACKUP_SOCKET"),
		Mount: os.Getenv("GATE_BACKUP_MOUNT"), Repository: os.Getenv("GATE_BACKUP_REPO"), PasswordFile: os.Getenv("GATE_BACKUP_PASSWORD_FILE"), StatusFile: os.Getenv("GATE_BACKUP_STATUS_FILE")}
	if c.Socket == "" {
		c.Socket = "/run/mysqld/mysqld.sock"
	}
	if c.StatusFile == "" {
		c.StatusFile = "/var/lib/etech-backup-status/status.json"
	}
	for _, s := range strings.Split(os.Getenv("GATE_BACKUP_DATABASES"), ",") {
		if s = strings.TrimSpace(s); s != "" {
			c.Databases = append(c.Databases, s)
		}
	}
	return c, c.Validate()
}

func (c Config) Validate() error {
	if c.Engine != "mysql" && c.Engine != "mariadb" {
		return errors.New("select mysql or mariadb explicitly")
	}
	if c.Programmable != "include" && c.Programmable != "exclude" {
		return errors.New("set GATE_BACKUP_PROGRAMMABLE to include or exclude explicitly")
	}
	if len(c.Databases) < 1 || len(c.Databases) > 64 {
		return errors.New("configure 1-64 explicit application database names")
	}
	seen := map[string]bool{}
	for _, name := range c.Databases {
		lower := strings.ToLower(name)
		if !dbName.MatchString(name) || seen[lower] || lower == "mysql" || lower == "sys" || lower == "performance_schema" || lower == "information_schema" {
			return errors.New("invalid, repeated or system database name")
		}
		seen[lower] = true
	}
	for _, p := range []string{c.DefaultsFile, c.Socket, c.Mount, c.Repository, c.PasswordFile, c.StatusFile} {
		if !ValidPath(p) {
			return errors.New("backup paths must be absolute, clean local paths")
		}
	}
	if !within(c.Mount, c.Repository) {
		return errors.New("repository must be below the dedicated backup mount")
	}
	return nil
}

func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

func checkSecret(path string) error {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0037 != 0 || st.Size() < 1 {
		return errors.New("backup secret file must be a private regular file (0600 or 0640)")
	}
	return nil
}

func (c Config) arguments() []string {
	dump := "/usr/bin/mysqldump"
	if c.Engine == "mariadb" {
		dump = "/usr/bin/mariadb-dump"
	}
	args := []string{"--repo", c.Repository, "--no-cache", "backup", "--json", "--quiet", "--tag", "etech-native-mysql", "--stdin-filename", "mysql.sql", "--stdin-from-command", "--",
		dump, "--defaults-file=" + c.DefaultsFile, "--protocol=socket", "--socket=" + c.Socket, "--single-transaction", "--quick", "--skip-lock-tables", "--hex-blob", "--no-tablespaces",
		"--default-character-set=utf8mb4"}
	if c.Programmable == "include" {
		args = append(args, "--routines", "--events", "--triggers")
	} else {
		args = append(args, "--skip-routines", "--skip-events", "--skip-triggers")
	}
	if c.Engine == "mysql" {
		args = append(args, "--set-gtid-purged=OFF")
	}
	args = append(args, "--databases")
	return append(args, c.Databases...)
}

type commandFunc func(context.Context, string, []string, []string) ([]byte, error)

func Run(ctx context.Context, c Config) error { return run(ctx, c, command, time.Now) }

func run(ctx context.Context, c Config, exec commandFunc, now func() time.Time) error {
	if err := c.Validate(); err != nil {
		return err
	}
	lock, err := lockStatus(c.StatusFile)
	if err != nil {
		return errors.New("backup job is already running or status directory is unavailable")
	}
	defer lock.Close()
	// Preserve the last completed good snapshot if a later job fails. Never
	// expose raw command output, database passwords, or dump content.
	s, err := ReadStatus(c.StatusFile)
	if err != nil && !os.IsNotExist(err) {
		return errors.New("existing status is invalid; review it locally before retrying")
	}
	s.Version = 1
	s.LastAttempt = now().UTC()
	s.Outcome = "running"
	if err := WriteStatus(c.StatusFile, s); err != nil {
		return errors.New("cannot publish backup status")
	}
	fail := func(message string) error {
		s.Outcome = "failed"
		if err := WriteStatus(c.StatusFile, s); err != nil {
			return fmt.Errorf("%s; could not write failure status", message)
		}
		return errors.New(message)
	}
	if err := checkSecret(c.DefaultsFile); err != nil {
		return fail("database credential file unavailable or unsafe")
	}
	if err := checkSecret(c.PasswordFile); err != nil {
		return fail("Restic password file unavailable or unsafe")
	}
	mount, err := filepath.EvalSymlinks(c.Mount)
	if err != nil || mount != c.Mount {
		return fail("backup mount is missing or not canonical")
	}
	repo, err := filepath.EvalSymlinks(c.Repository)
	if err != nil || repo != c.Repository || !within(mount, repo) {
		return fail("backup repository is missing or not canonical")
	}
	if st, err := os.Stat(repo); err != nil || !st.IsDir() {
		return fail("backup repository is not a directory")
	}
	env := []string{"PATH=/usr/bin:/bin", "LANG=C", "LC_ALL=C", "HOME=/nonexistent", "RESTIC_PASSWORD_FILE=" + c.PasswordFile}
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	_, err = exec(probe, "/usr/bin/mountpoint", []string{"-q", "--", mount}, env)
	cancel()
	if err != nil {
		return fail("backup disk is not mounted; refusing backup")
	}
	// The repository must already exist; no automatic creation, deletion,
	// pruning, unlock, or restore. Restic cancels a snapshot on dump failure.
	job, cancel := context.WithTimeout(ctx, 6*time.Hour)
	b, err := exec(job, "/usr/bin/restic", c.arguments(), env)
	cancel()
	if err != nil {
		return fail("database backup command failed")
	}
	id, size, err := summary(b)
	if err != nil {
		return fail("backup command did not report a nonempty snapshot")
	}
	s.Outcome, s.LastSuccess, s.SnapshotID, s.Bytes = "success", now().UTC(), id, size
	if err := WriteStatus(c.StatusFile, s); err != nil {
		return errors.New("backup completed but status could not be published")
	}
	return nil
}

func summary(b []byte) (string, uint64, error) {
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 4096), 256<<10)
	var id string
	var size uint64
	for sc.Scan() {
		var msg struct {
			Type  string `json:"message_type"`
			ID    string `json:"snapshot_id"`
			Bytes uint64 `json:"total_bytes_processed"`
		}
		if json.Unmarshal(sc.Bytes(), &msg) == nil && msg.Type == "summary" {
			id, size = msg.ID, msg.Bytes
		}
	}
	if sc.Err() != nil || !snapshotID.MatchString(id) || size == 0 {
		return "", 0, errors.New("invalid backup summary")
	}
	return id, size, nil
}

type output struct{ bytes.Buffer }

func (b *output) Write(p []byte) (int, error) {
	if len(p) > 1<<20-b.Len() {
		return 0, errors.New("backup output exceeded limit")
	}
	return b.Buffer.Write(p)
}
func command(ctx context.Context, path string, args, env []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = env
	cmd.Stderr = io.Discard
	var b output
	cmd.Stdout = &b
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return nil, errors.New("native backup command failed")
	}
	return b.Bytes(), nil
}
