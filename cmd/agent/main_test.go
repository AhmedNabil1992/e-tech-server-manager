package main

import "testing"

func TestHealthPort(t *testing.T) {
	cases := map[string]string{
		"":               "7070",
		":7070":          "7070",
		"127.0.0.1:7071": "7071",
		"[::1]:8081":     "8081",
	}
	for in, want := range cases {
		if got := healthPort(in); got != want {
			t.Errorf("healthPort(%q) = %q, want %q", in, got, want)
		}
	}
}
