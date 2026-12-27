package main

import (
	"strings"
	"testing"

	"servergate/internal/config"
)

func TestHealthPort(t *testing.T) {
	cases := map[string]string{
		"":               "7070",
		":7070":          "7070",
		":8080":          "8080",
		"127.0.0.1:7071": "7071",
		"0.0.0.0:9000":   "9000",
		"[::]:9001":      "9001",
		"invalid":        "7070",
	}
	for in, want := range cases {
		if got := healthPort(in); got != want {
			t.Errorf("healthPort(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCheckPasswordMaxLen(t *testing.T) {
	if err := checkPassword(strings.Repeat("a", config.MinPassword)); err != nil {
		t.Errorf("min password rejected: %v", err)
	}
	if err := checkPassword(strings.Repeat("a", config.MaxPassword)); err != nil {
		t.Errorf("max password rejected: %v", err)
	}
	if err := checkPassword(strings.Repeat("a", config.MaxPassword+1)); err == nil {
		t.Error("password > 72 bytes accepted")
	}
}
