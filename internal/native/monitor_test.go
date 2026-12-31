package native

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNativeUnits(t *testing.T) {
	got, err := Units("nginx.service, php8.3-fpm.service eplay-worker@1.service nginx.service")
	if err != nil || len(got) != 3 {
		t.Fatalf("%v %v", got, err)
	}
	for _, raw := range []string{"--help.service", "nginx", "foo.service;id", "../foo.service", "foo*.service", "x.timer", strings.Repeat("a", 130) + ".service"} {
		if _, err := Units(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestNativeMonitor(t *testing.T) {
	m := New(Config{Services: []string{"nginx.service", "mysql.service"}, DefaultsFile: "/etc/monitor.cnf", Socket: "/run/mysqld/mysqld.sock"})
	m.client = "/usr/bin/mysql"
	m.run = func(_ context.Context, binary string, args ...string) ([]byte, error) {
		if binary == "/usr/bin/systemctl" {
			unit := args[len(args)-1]
			if unit == "nginx.service" {
				return []byte("LoadState=loaded\nActiveState=active\nSubState=running\n"), nil
			}
			return []byte("LoadState=loaded\nActiveState=failed\nSubState=failed\n"), nil
		}
		if binary != m.client || args[0] != "--defaults-file=/etc/monitor.cnf" || args[1] != "--protocol=socket" || args[2] != "--socket=/run/mysqld/mysqld.sock" || args[len(args)-1] != "--execute="+query {
			t.Errorf("unexpected fixed-command arguments: %s %v", binary, args)
			return nil, errors.New("unexpected args")
		}
		return []byte("Uptime\t1200\nThreads_connected\t12\nMax_connections\t150\nversion\t10.11.6-MariaDB\nUnknown_secret\t1234\n"), nil
	}
	m.sample(context.Background())
	s := m.Latest()
	if s.Database == nil || s.Database.State != "healthy" || s.Database.Metrics["threads_connected"] != 12 || len(s.Database.Metrics) != 3 {
		t.Fatalf("unexpected db snapshot: %+v", s.Database)
	}
	if s.Services[0].State != "active" || s.Services[1].State != "failed" {
		t.Fatalf("%+v", s.Services)
	}
	p := m.Problems(time.Now())
	if len(p) != 1 || p["native.service.mysql.service"] == "" {
		t.Fatalf("%v", p)
	}
	if p = m.Problems(time.Now().Add(2 * time.Minute)); len(p) != 1 || p["native.stale"] == "" {
		t.Fatalf("%v", p)
	}
}

func TestNativeDatabaseBadOutput(t *testing.T) {
	for _, b := range []string{"", "Uptime\tbad\nversion\t10.11.6", "Uptime\t10\nversion\t<script>"} {
		if d := parseDB([]byte(b)); d.State == "healthy" {
			t.Fatalf("accepted bad sample %q", b)
		}
	}
	m := New(Config{DefaultsFile: "/etc/monitor.cnf", Socket: "/run/mysqld/mysqld.sock"})
	m.client = "/usr/bin/mysql"
	m.run = func(context.Context, string, ...string) ([]byte, error) {
		return []byte("private"), errors.New("secret")
	}
	m.sample(context.Background())
	if m.Latest().Database.State != "unavailable" || m.Problems(time.Now())["native.database"] == "" {
		t.Fatal("failed db check did not raise condition")
	}
}

func TestNativeBoundedOutput(t *testing.T) {
	var b boundedBuffer
	if _, err := b.Write(make([]byte, maxOutput)); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write([]byte("x")); err == nil {
		t.Fatal("unbounded output")
	}
}

func TestNativeDisksAndConnectionAlert(t *testing.T) {
	p, err := Disks("/var/lib/mysql, /var/lib/mysql, /var/backups")
	if err != nil || len(p) != 2 {
		t.Fatalf("%v %v", p, err)
	}
	for _, path := range []string{"relative", "/var/../etc", "/var//lib", "/bad\npath"} {
		if _, err := Disks(path); err == nil {
			t.Errorf("accepted %q", path)
		}
	}
	m := New(Config{})
	m.last = Snapshot{CheckedAt: time.Now(), Disks: []Disk{{Path: "/data", State: "ok", Percent: 93}}, Database: &Database{State: "healthy", Metrics: map[string]uint64{"max_connections": 100, "threads_connected": 91}}}
	if m.Problems(time.Now())["native.db.connections"] == "" || m.DiskProblems(time.Now(), 90)["native.disk.full./data"] == "" {
		t.Fatal("expected capacity alerts")
	}
	m.last.Disks[0].State = "unavailable"
	if !m.UnknownFor(time.Now(), "native.disk.full./data") {
		t.Fatal("unavailable disk would incorrectly resolve alert")
	}
	m.last.Database.State = "unavailable"
	if !m.UnknownFor(time.Now(), "native.db.connections") {
		t.Fatal("unavailable database would incorrectly resolve alert")
	}
}

func TestNativeBackupAlert(t *testing.T) {
	m := New(Config{BackupStatusFile: "/var/lib/nonexistent-etech-test/status.json", BackupMaxAge: 36 * time.Hour})
	m.sample(context.Background())
	s := m.Latest()
	if s.Backup == nil || s.Backup.State != "missing" || m.Problems(time.Now())["native.backup.missing"] == "" {
		t.Fatalf("%+v", s.Backup)
	}
}
