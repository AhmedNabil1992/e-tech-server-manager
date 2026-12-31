//go:build linux

package nativebackup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T) Config {
	t.Helper()
	dir := t.TempDir()
	mount := filepath.Join(dir, "mount")
	repo := filepath.Join(mount, "repo")
	if err := os.MkdirAll(repo, 0700); err != nil {
		t.Fatal(err)
	}
	c := Config{Engine: "mysql", Programmable: "include", Databases: []string{"test_shop", "demo-2"}, DefaultsFile: filepath.Join(dir, "db.cnf"), PasswordFile: filepath.Join(dir, "pw"), Socket: "/run/mysqld/mysqld.sock",
		Mount: mount, Repository: repo, StatusFile: filepath.Join(dir, "status.json")}
	for _, p := range []string{c.DefaultsFile, c.PasswordFile} {
		if err := os.WriteFile(p, []byte("synthetic fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

func TestNativeBackupArgsAndValidation(t *testing.T) {
	c := fixture(t)
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	a := c.arguments()
	for _, flag := range []string{"--stdin-from-command", "--", "/usr/bin/mysqldump", "--protocol=socket", "--single-transaction", "--quick", "--skip-lock-tables", "--set-gtid-purged=OFF", "--databases", "test_shop", "demo-2"} {
		if !slices.Contains(a, flag) {
			t.Fatal("missing flag", flag)
		}
	}
	c.Engine = "mariadb"
	c.Programmable = "exclude"
	a = c.arguments()
	if !slices.Contains(a, "/usr/bin/mariadb-dump") || slices.Contains(a, "--set-gtid-purged=OFF") || !slices.Contains(a, "--skip-triggers") {
		t.Fatal("incorrect MariaDB arguments")
	}
	for _, name := range []string{"--force", "mysql", "SYS", "information_schema", "a; touch x", "../../file"} {
		bad := c
		bad.Databases = []string{name}
		if bad.Validate() == nil {
			t.Fatalf("accepted %q", name)
		}
	}
	c.Repository = c.Mount + "-elsewhere/repo"
	if c.Validate() == nil {
		t.Fatal("accepted repo outside mount")
	}
}

func TestNativeBackupSuccessfulAndFailedAttempt(t *testing.T) {
	c := fixture(t)
	base := time.Now().UTC().Truncate(time.Second)
	calls := 0
	good := func(_ context.Context, path string, args, env []string) ([]byte, error) {
		calls++
		if path == "/usr/bin/mountpoint" {
			if !slices.Equal(args, []string{"-q", "--", c.Mount}) {
				t.Fatal(args)
			}
			return nil, nil
		}
		if path != "/usr/bin/restic" || !slices.Contains(env, "RESTIC_PASSWORD_FILE="+c.PasswordFile) || !slices.Contains(args, "--stdin-from-command") {
			t.Fatal("incorrect backup command")
		}
		return []byte("{\"message_type\":\"summary\",\"snapshot_id\":\"1234abcd\",\"total_bytes_processed\":42000}\n"), nil
	}
	if err := run(context.Background(), c, good, func() time.Time { return base }); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatal(calls)
	}
	s, err := ReadStatus(c.StatusFile)
	if err != nil || s.Outcome != "success" || s.Bytes != 42000 || s.SnapshotID != "1234abcd" {
		t.Fatalf("%+v %v", s, err)
	}
	view := ReadView(c.StatusFile, 36*time.Hour, base)
	b, _ := json.Marshal(view)
	if view.State != "healthy" || strings.Contains(string(b), "1234abcd") || strings.Contains(string(b), c.Repository) {
		t.Fatal(string(b))
	}
	if ReadView(c.StatusFile, 36*time.Hour, base.Add(37*time.Hour)).State != "overdue" {
		t.Fatal("did not detect expired backup")
	}
	failed := func(_ context.Context, path string, args, env []string) ([]byte, error) {
		if path == "/usr/bin/mountpoint" {
			return nil, nil
		}
		return []byte("private SQL error"), errors.New("private password")
	}
	now := base.Add(time.Hour)
	err = run(context.Background(), c, failed, func() time.Time { return now })
	if err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal("did not sanitize error")
	}
	s, err = ReadStatus(c.StatusFile)
	if err != nil || s.Outcome != "failed" || !s.LastSuccess.Equal(base) || s.SnapshotID != "1234abcd" {
		t.Fatalf("%+v %v", s, err)
	}
	if ReadView(c.StatusFile, 36*time.Hour, now).State != "failed" {
		t.Fatal("missed backup failure")
	}
}

func TestNativeBackupFailsClosed(t *testing.T) {
	c := fixture(t)
	calls := 0
	noMount := func(_ context.Context, path string, args, env []string) ([]byte, error) {
		calls++
		if path != "/usr/bin/mountpoint" {
			t.Fatal("ran backup with mount absent")
		}
		return nil, errors.New("not mounted")
	}
	if err := run(context.Background(), c, noMount, time.Now); err == nil || calls != 1 {
		t.Fatalf("unexpected result %v, %d", err, calls)
	}
	s, err := ReadStatus(c.StatusFile)
	if err != nil || s.Outcome != "failed" || !s.LastSuccess.IsZero() {
		t.Fatalf("%+v %v", s, err)
	}
	for _, output := range []string{"", "{\"message_type\":\"summary\",\"snapshot_id\":\"1234abcd\",\"total_bytes_processed\":0}", "{\"message_type\":\"summary\",\"snapshot_id\":\"bad\",\"total_bytes_processed\":99}"} {
		if _, _, err := summary([]byte(output)); err == nil {
			t.Fatalf("accepted %s", output)
		}
	}
	if err := os.Chmod(c.PasswordFile, 0644); err != nil {
		t.Fatal(err)
	}
	if err := run(context.Background(), c, noMount, time.Now); err == nil || calls != 1 {
		t.Fatal("accepted exposed secret")
	}
}

func TestNativeBackupStatusRejectsUnsafeFiles(t *testing.T) {
	c := fixture(t)
	if err := os.Symlink(c.PasswordFile, c.StatusFile); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadStatus(c.StatusFile); err == nil {
		t.Fatal("followed symlink")
	}
	if err := os.Remove(c.StatusFile); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.StatusFile, make([]byte, MaxStatusBytes+1), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadStatus(c.StatusFile); err == nil {
		t.Fatal("accepted oversized status")
	}
	l, err := lockStatus(c.StatusFile)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if second, err := lockStatus(c.StatusFile); err == nil {
		second.Close()
		t.Fatal("allowed concurrent job")
	}
}

func TestNativeBackupFirstRunAndFutureTimestamp(t *testing.T) {
	c := fixture(t)
	now := time.Now().UTC()
	s := Status{Version: 1, LastAttempt: now, Outcome: "running"}
	if err := WriteStatus(c.StatusFile, s); err != nil {
		t.Fatal(err)
	}
	if v := ReadView(c.StatusFile, 36*time.Hour, now); v.State != "first-backup-running" {
		t.Fatal(v)
	}
	if v := ReadView(c.StatusFile, 36*time.Hour, now.Add(7*time.Hour)); v.State != "missing" {
		t.Fatal(v)
	}
	s.LastAttempt = now.Add(time.Hour)
	if err := WriteStatus(c.StatusFile, s); err != nil {
		t.Fatal(err)
	}
	if v := ReadView(c.StatusFile, 36*time.Hour, now); v.State != "unavailable" {
		t.Fatal(v)
	}
}
