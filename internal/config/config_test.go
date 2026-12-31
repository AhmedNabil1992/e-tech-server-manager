package config

import (
	"strings"
	"testing"
	"time"
)

func TestSampleIntervalBounds(t *testing.T) {
	for _, bad := range []string{"1s", "4s", "6m", "2h"} {
		t.Setenv("GATE_SAMPLE_INTERVAL", bad)
		if _, err := LoadCommon(); err == nil {
			t.Errorf("GATE_SAMPLE_INTERVAL=%s accepted", bad)
		}
	}
	for _, ok := range []string{"5s", "15s", "5m"} {
		t.Setenv("GATE_SAMPLE_INTERVAL", ok)
		if _, err := LoadCommon(); err != nil {
			t.Errorf("GATE_SAMPLE_INTERVAL=%s: %v", ok, err)
		}
	}
}

func TestAdminPasswordBounds(t *testing.T) {
	t.Setenv("GATE_ADMIN_USER", "admin")
	for _, bad := range []string{"", "short-11-ch", strings.Repeat("a", MaxPassword+1)} {
		t.Setenv("GATE_ADMIN_PASSWORD", bad)
		if _, err := Load(); err == nil {
			t.Errorf("password of len %d accepted", len(bad))
		}
	}
	for _, ok := range []string{strings.Repeat("a", MinPassword), strings.Repeat("a", MaxPassword)} {
		t.Setenv("GATE_ADMIN_PASSWORD", ok)
		if _, err := Load(); err != nil {
			t.Errorf("password of len %d: %v", len(ok), err)
		}
	}
}

func TestAgentMonitoringVPNDefaults(t *testing.T) {
	t.Setenv("GATE_AGENT_TOKEN", "test")
	t.Setenv("GATE_MONITOR_ONLY", "")
	t.Setenv("GATE_AGENT_BIND", "192.168.30.20")
	t.Setenv("GATE_AGENT_ALLOW", "192.168.30.10")
	c, err := LoadAgent()
	if err != nil || !c.MonitorOnly {
		t.Fatalf("expected monitor-only default, got %v, %v", c, err)
	}
	for _, bad := range []string{"", "0.0.0.0", "127.0.0.1", "8.8.8.8", "192.168.30.0/24", "example.com"} {
		t.Setenv("GATE_AGENT_BIND", bad)
		if _, err := LoadAgent(); err == nil {
			t.Errorf("accepted unsafe bind %q", bad)
		}
	}
	t.Setenv("GATE_AGENT_BIND", "192.168.30.20")
	for _, bad := range []string{"", "0.0.0.0/0", "192.168.30.0/24", "8.8.8.8", "example.com"} {
		t.Setenv("GATE_AGENT_ALLOW", bad)
		if _, err := LoadAgent(); err == nil {
			t.Errorf("accepted unsafe allow %q", bad)
		}
	}
	// Full agent management remains an explicit opt-in.
	t.Setenv("GATE_MONITOR_ONLY", "off")
	t.Setenv("GATE_AGENT_ALLOW", "192.168.30.10")
	if c, err := LoadAgent(); err != nil || c.MonitorOnly {
		t.Fatalf("full mode: %v %v", c, err)
	}
}

func TestNativeMode(t *testing.T) {
	t.Setenv("GATE_NATIVE", "on")
	t.Setenv("GATE_ADMIN_PASSWORD", strings.Repeat("a", 24))
	t.Setenv("GATE_FLEET_VPN_IP", "192.168.30.10")
	t.Setenv("GATE_LISTEN", "127.0.0.1:7070")
	t.Setenv("GATE_SERVICES", "nginx.service,mariadb.service")
	t.Setenv("GATE_DISKS", "/var/lib/mysql,/var/backups")
	t.Setenv("GATE_MYSQL_DEFAULTS_FILE", "/etc/monitor.cnf")
	t.Setenv("GATE_MYSQL_SOCKET", "/run/mysqld/mysqld.sock")
	c, err := Load()
	if err != nil || !c.Native || !c.MonitorOnly || c.HostProc != "/proc" || c.HostRoot != "/" || len(c.NativeChecks.Services) != 2 || len(c.NativeChecks.Disks) != 2 {
		t.Fatalf("%+v %v", c, err)
	}
	t.Setenv("GATE_LISTEN", "0.0.0.0:7070")
	if _, err := Load(); err == nil {
		t.Fatal("native core bound publicly")
	}
	t.Setenv("GATE_AGENT_BIND", "192.168.30.20")
	t.Setenv("GATE_AGENT_ALLOW", "192.168.30.10")
	t.Setenv("GATE_AGENT_TOKEN", "test")
	t.Setenv("GATE_AGENT_LISTEN", "192.168.30.20:7443")
	c, err = LoadAgent()
	if err != nil || !c.NativeAgent || c.AgentListen != "192.168.30.20:7443" {
		t.Fatalf("%+v %v", c, err)
	}
	for _, listen := range []string{":7443", "0.0.0.0:7443", "192.168.30.30:7443", "192.168.30.20:80"} {
		t.Setenv("GATE_AGENT_LISTEN", listen)
		if _, err := LoadAgent(); err == nil {
			t.Fatalf("accepted %q", listen)
		}
	}
	t.Setenv("GATE_AGENT_LISTEN", "192.168.30.20:7443")
	t.Setenv("GATE_MONITOR_ONLY", "off")
	if _, err := LoadAgent(); err == nil {
		t.Fatal("accepted mutable native agent")
	}
}

func TestNativeBackupConfig(t *testing.T) {
	t.Setenv("GATE_NATIVE", "on")
	t.Setenv("GATE_MYSQL_BACKUP_STATUS_FILE", "/var/lib/etech-backup-status/status.json")
	t.Setenv("GATE_MYSQL_BACKUP_MAX_AGE", "36h")
	c, err := LoadCommon()
	if err != nil || c.NativeChecks.BackupMaxAge != 36*time.Hour {
		t.Fatalf("%+v %v", c, err)
	}
	t.Setenv("GATE_MYSQL_BACKUP_MAX_AGE", "3m")
	if _, err := LoadCommon(); err == nil {
		t.Fatal("accepted unsafe backup age")
	}
	t.Setenv("GATE_MYSQL_BACKUP_MAX_AGE", "36h")
	t.Setenv("GATE_MYSQL_BACKUP_STATUS_FILE", "relative")
	if _, err := LoadCommon(); err == nil {
		t.Fatal("accepted relative backup status")
	}
}
