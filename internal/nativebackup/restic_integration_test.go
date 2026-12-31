//go:build linux

package nativebackup

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Opt-in integration test. All files are disposable, and the fixture is not
// customer data or a real database. This tests Restic storage/recovery, not SQL.
func TestNativeResticRoundTrip(t *testing.T) {
	if os.Getenv("ETECH_BACKUP_RESTIC_TEST") != "1" {
		t.Skip("opt in with a verified local Restic binary")
	}
	restic, err := exec.LookPath("restic")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	pw := filepath.Join(dir, "password")
	if err := os.WriteFile(pw, []byte("synthetic-restic-test-only"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	run := func(args ...string) ([]byte, error) {
		base := []string{"--repo", repo, "--password-file", pw, "--no-cache"}
		cmd := exec.CommandContext(ctx, restic, append(base, args...)...)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + dir, "LANG=C", "LC_ALL=C"}
		return cmd.Output()
	}
	if _, err := run("init"); err != nil {
		t.Fatal("temporary Restic init failed", err)
	}
	const fixture = "synthetic SQL fixture; not real customer data"
	args := []string{"backup", "--json", "--quiet", "--tag", "etech-native-mysql", "--stdin-filename", "mysql.sql", "--stdin-from-command", "--", "/bin/sh", "-c"}
	good, err := run(append(slicesCopy(args), "printf '%s' '"+fixture+"'")...)
	if err != nil {
		t.Fatal("fixture backup failed", err)
	}
	id, size, err := summary(good)
	if err != nil || size != uint64(len(fixture)) {
		t.Fatalf("invalid summary: %s %d %v", id, size, err)
	}
	restored, err := run("dump", id, "/mysql.sql")
	if err != nil || string(restored) != fixture {
		t.Fatal("fixture restore mismatched", err)
	}
	if _, err := run(append(slicesCopy(args), "printf incomplete; exit 2")...); err == nil {
		t.Fatal("failed dump accepted")
	}
	b, err := run("snapshots", "--json", "--tag", "etech-native-mysql")
	var snapshots []json.RawMessage
	if err != nil || json.Unmarshal(b, &snapshots) != nil || len(snapshots) != 1 {
		t.Fatal("failed command left an unexpected snapshot", err, strings.TrimSpace(string(b)))
	}
}

func slicesCopy(v []string) []string { return append([]string(nil), v...) }
