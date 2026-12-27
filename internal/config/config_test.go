package config

import (
	"strings"
	"testing"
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
