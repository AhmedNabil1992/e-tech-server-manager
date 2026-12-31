// Package native monitors explicitly configured Linux services and a local
// MySQL/MariaDB instance. No HTTP input can select commands or credentials.
package native

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"servergate/internal/nativebackup"
	"strconv"
	"strings"
	"sync"
	"time"
)

const interval = 30 * time.Second
const timeout = 5 * time.Second
const maxOutput = 64 << 10

var versionValue = regexp.MustCompile(`^[A-Za-z0-9._+~: -]+$`)
var unitName = regexp.MustCompile(`^[A-Za-z0-9_.@-]{1,120}\.service$`)

// Units validates a local administrator's required systemd services.
func Units(raw string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, unit := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' }) {
		if !unitName.MatchString(unit) || strings.HasPrefix(unit, "-") {
			return nil, fmt.Errorf("invalid systemd service name: %q", unit)
		}
		if !seen[unit] {
			seen[unit] = true
			out = append(out, unit)
		}
	}
	if len(out) > 16 {
		return nil, fmt.Errorf("configure at most 16 required services")
	}
	return out, nil
}

// Disks are explicitly configured local paths, not supplied by API requests.
func Disks(raw string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, path := range strings.Split(raw, ",") {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || len(path) > 256 || strings.ContainsAny(path, "\r\n\t") {
			return nil, fmt.Errorf("invalid native disk path")
		}
		if !seen[path] {
			seen[path] = true
			out = append(out, path)
		}
	}
	if len(out) > 8 {
		return nil, fmt.Errorf("configure at most eight local disk paths")
	}
	return out, nil
}

type Disk struct {
	Path      string  `json:"path"`
	State     string  `json:"state"`
	Total     uint64  `json:"total"`
	Used      uint64  `json:"used"`
	Available uint64  `json:"available"`
	Percent   float64 `json:"percent"`
}

type Service struct {
	Name   string `json:"name"`
	State  string `json:"state"` // active, inactive, failed, activating, not-found, unknown
	Detail string `json:"detail,omitempty"`
}

type Database struct {
	State   string            `json:"state"` // healthy, unavailable, unknown
	Version string            `json:"version,omitempty"`
	Metrics map[string]uint64 `json:"metrics,omitempty"`
}

type Snapshot struct {
	CheckedAt time.Time          `json:"checkedAt"`
	Services  []Service          `json:"services"`
	Disks     []Disk             `json:"disks"`
	Database  *Database          `json:"database,omitempty"`
	Backup    *nativebackup.View `json:"backup,omitempty"`
}

type Config struct {
	Services         []string
	Disks            []string
	DefaultsFile     string // optional local client option file, never read or sent by the API
	Socket           string // local Unix socket
	BackupStatusFile string
	BackupMaxAge     time.Duration
}

type Monitor struct {
	cfg     Config
	mu      sync.RWMutex
	last    Snapshot
	client  string
	started time.Time
	run     func(context.Context, string, ...string) ([]byte, error)
}

func New(cfg Config) *Monitor {
	m := &Monitor{cfg: cfg, run: runCommand, client: mysqlClient(), started: time.Now(), last: Snapshot{Services: []Service{}, Disks: []Disk{}}}
	for _, u := range cfg.Services {
		m.last.Services = append(m.last.Services, Service{Name: u, State: "unknown"})
	}
	for _, path := range cfg.Disks {
		m.last.Disks = append(m.last.Disks, Disk{Path: path, State: "unknown"})
	}
	if cfg.BackupStatusFile != "" {
		m.last.Backup = &nativebackup.View{State: "unknown", MaxAgeSeconds: int64(cfg.BackupMaxAge.Seconds())}
	}
	if cfg.DefaultsFile != "" {
		m.last.Database = &Database{State: "unknown"}
	}
	return m
}

func (m *Monitor) Latest() Snapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	// Samples are immutable after publication.
	return m.last
}

func (m *Monitor) Run(ctx context.Context) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		m.sample(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (m *Monitor) sample(ctx context.Context) {
	out := Snapshot{Services: make([]Service, len(m.cfg.Services)), Disks: make([]Disk, len(m.cfg.Disks))}
	var wg sync.WaitGroup
	// At most 16 locally configured units and one database; no request-triggered work.
	for i, u := range m.cfg.Services {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out.Services[i] = m.service(ctx, u)
		}()
	}
	for i, path := range m.cfg.Disks {
		wg.Add(1)
		go func() { defer wg.Done(); out.Disks[i] = diskUsage(path) }()
	}
	if m.cfg.DefaultsFile != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out.Database = m.database(ctx)
		}()
	}
	if m.cfg.BackupStatusFile != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v := nativebackup.ReadView(m.cfg.BackupStatusFile, m.cfg.BackupMaxAge, time.Now())
			out.Backup = &v
		}()
	}
	wg.Wait()
	out.CheckedAt = time.Now()
	m.mu.Lock()
	m.last = out
	m.mu.Unlock()
}

func (m *Monitor) service(ctx context.Context, unit string) Service {
	s := Service{Name: unit, State: "unknown"}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	b, err := m.run(ctx, "/usr/bin/systemctl", "--no-pager", "show", "--property=LoadState,ActiveState,SubState", "--", unit)
	if err != nil {
		return s
	}
	fields := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if ok {
			fields[k] = v
		}
	}
	if fields["LoadState"] == "not-found" {
		s.State = "not-found"
		return s
	}
	if fields["LoadState"] != "loaded" {
		return s
	}
	switch fields["ActiveState"] {
	case "active", "inactive", "failed", "activating", "deactivating", "reloading", "maintenance":
		s.State = fields["ActiveState"]
	}
	// Only known non-sensitive detail states, never arbitrary command output.
	switch fields["SubState"] {
	case "running", "exited", "dead", "failed", "start", "stop", "auto-restart":
		s.Detail = fields["SubState"]
	}
	return s
}

const query = "SHOW GLOBAL STATUS WHERE Variable_name IN ('Threads_connected','Threads_running','Questions','Slow_queries','Uptime','Aborted_connects','Connections','Bytes_received','Bytes_sent'); SHOW GLOBAL VARIABLES WHERE Variable_name IN ('max_connections','version');"

var allowedMetrics = map[string]bool{
	"threads_connected": true, "threads_running": true, "questions": true, "slow_queries": true,
	"uptime": true, "aborted_connects": true, "connections": true, "max_connections": true,
	"bytes_received": true, "bytes_sent": true,
}

func mysqlClient() string {
	for _, p := range []string{"/usr/bin/mariadb", "/usr/bin/mysql"} {
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Mode()&0111 != 0 {
			return p
		}
	}
	return ""
}

func (m *Monitor) database(ctx context.Context) *Database {
	p := m.client
	if p == "" {
		return &Database{State: "unavailable"}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// Only a local Unix socket and a fixed query; result and errors never contain credentials.
	b, err := m.run(ctx, p, "--defaults-file="+m.cfg.DefaultsFile, "--protocol=socket",
		"--socket="+m.cfg.Socket, "--connect-timeout=3", "--skip-reconnect", "--batch",
		"--skip-column-names", "--local-infile=0", "--execute="+query)
	if err != nil {
		return &Database{State: "unavailable"}
	}
	return parseDB(b)
}

func parseDB(b []byte) *Database {
	d := &Database{State: "unknown", Metrics: map[string]uint64{}}
	for _, line := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		k = strings.ToLower(k)
		if k == "version" && len(v) <= 120 && versionValue.MatchString(v) {
			d.Version = v
		}
		if allowedMetrics[k] {
			if n, err := strconv.ParseUint(v, 10, 64); err == nil {
				d.Metrics[k] = n
			}
		}
	}
	if _, ok := d.Metrics["uptime"]; ok && d.Version != "" {
		d.State = "healthy"
	}
	return d
}

// Problems feeds the existing alert tracker, which also relays agent incidents.
func (m *Monitor) Problems(now time.Time) map[string]string {
	s := m.Latest()
	out := map[string]string{}
	if s.CheckedAt.IsZero() {
		if now.Sub(m.started) > 2*interval+timeout {
			out["native.stale"] = "Native monitoring has not completed its first sample"
		}
		return out
	}
	if now.Sub(s.CheckedAt) > 2*interval+timeout {
		out["native.stale"] = "Native monitoring samples are stale"
		return out
	}
	for _, u := range s.Services {
		if u.State != "active" {
			out["native.service."+u.Name] = fmt.Sprintf("Required service %s: %s", u.Name, u.State)
		}
	}
	if d := s.Database; d != nil {
		if d.State != "healthy" {
			out["native.database"] = "Local MySQL/MariaDB health check is not reporting healthy"
		}
		if max := d.Metrics["max_connections"]; d.State == "healthy" && max > 0 && 100*float64(d.Metrics["threads_connected"])/float64(max) >= 90 {
			out["native.db.connections"] = "MySQL/MariaDB is using at least 90% of its connection limit"
		}
	}
	if b := s.Backup; b != nil {
		switch b.State {
		case "healthy", "running", "first-backup-running": // first run is explicitly shown as not protected yet
		case "failed":
			out["native.backup.failed"] = "Last local MySQL/MariaDB backup failed"
		case "overdue":
			out["native.backup.overdue"] = "Last successful local database backup is overdue"
		default:
			out["native.backup.missing"] = "Local database backup success status is missing or unavailable"
		}
	}
	for _, disk := range s.Disks {
		if disk.State != "ok" {
			out["native.disk."+disk.Path] = "Unable to read local disk usage for " + disk.Path
		}
	}
	return out
}

func (m *Monitor) DiskProblems(now time.Time, threshold float64) map[string]string {
	out := map[string]string{}
	if threshold <= 0 || m.Unknown(now) {
		return out
	}
	for _, disk := range m.Latest().Disks {
		if disk.State == "ok" && disk.Percent >= threshold {
			out["native.disk.full."+disk.Path] = fmt.Sprintf("Disk at %s is %.0f%% full (threshold %.0f%%)", disk.Path, disk.Percent, threshold)
		}
	}
	return out
}
func (m *Monitor) UnknownFor(now time.Time, key string) bool {
	if m.Unknown(now) {
		return true
	}
	s := m.Latest()
	if key == "native.db.connections" {
		return s.Database != nil && s.Database.State != "healthy"
	}
	if path, ok := strings.CutPrefix(key, "native.disk.full."); ok {
		for _, d := range s.Disks {
			if d.Path == path {
				return d.State != "ok"
			}
		}
	}
	return false
}

func (m *Monitor) Unknown(now time.Time) bool {
	s := m.Latest()
	return s.CheckedAt.IsZero() || now.Sub(s.CheckedAt) > 2*interval+timeout
}

// boundedBuffer discards excess output and fails closed; no command ever returns
// stderr to an API consumer. Child environment is deliberately minimal.
type boundedBuffer struct{ bytes.Buffer }

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if len(p) > maxOutput-b.Len() {
		return 0, fmt.Errorf("native check output exceeded limit")
	}
	return b.Buffer.Write(p)
}

func runCommand(ctx context.Context, binary string, args ...string) ([]byte, error) {
	if !filepath.IsAbs(binary) {
		return nil, fmt.Errorf("invalid native check executable")
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C", "LC_ALL=C", "HOME=/nonexistent", "SYSTEMD_PAGER=cat"}
	cmd.WaitDelay = time.Second
	var out boundedBuffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("native check failed")
	}
	return out.Bytes(), nil
}
