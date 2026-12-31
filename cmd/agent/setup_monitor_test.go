package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"servergate/internal/link"
)

func TestSetupMonitoringProfile(t *testing.T) {
	tok := link.Token{Secret: make([]byte, 32), CoreFP: strings.Repeat("a", 64)}.String()
	dir := t.TempDir()
	args := []string{"-dir", dir, "-token", tok, "-port", "7443", "-allow", "192.168.30.10", "-bind", "192.168.30.20"}
	if rc := setup(args); rc != 0 {
		t.Fatalf("setup returned %d", rc)
	}
	b, err := os.ReadFile(filepath.Join(dir, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"GATE_MONITOR_ONLY=on", "GATE_AGENT_BIND=192.168.30.20", "COMPOSE_PROFILES=\n"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("missing %s", want)
		}
	}
}
func TestSetupMonitorRejectsPublicBind(t *testing.T) {
	tok := link.Token{Secret: make([]byte, 32), CoreFP: strings.Repeat("a", 64)}.String()
	dir := t.TempDir()
	if rc := setup([]string{"-dir", dir, "-token", tok, "-port", "7443", "-allow", "192.168.30.10", "-bind", "0.0.0.0"}); rc != 2 {
		t.Fatalf("expected refusal, got %d", rc)
	}
	if _, err := os.Stat(filepath.Join(dir, ".env")); !os.IsNotExist(err) {
		t.Fatal("unsafe setup wrote .env")
	}
}
