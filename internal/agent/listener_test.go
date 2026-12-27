package agent

import (
	"context"
	"net/netip"
	"testing"
)

func TestAllowlist(t *testing.T) {
	a, err := NewAllowlist([]string{"203.0.113.7", "10.1.0.0/16", "core.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	a.lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("198.51.100.9")}, nil
	}
	a.Refresh(context.Background())
	for ip, want := range map[string]bool{
		"203.0.113.7": true, "::ffff:203.0.113.7": true, "10.1.2.3": true, "198.51.100.9": true,
		"203.0.113.8": false, "10.2.0.1": false, "127.0.0.1": false,
	} {
		if got := a.Allowed(netip.MustParseAddr(ip)); got != want {
			t.Errorf("%s: allowed=%v, want %v", ip, got, want)
		}
	}
	if _, err := NewAllowlist(nil); err == nil {
		t.Error("empty allowlist accepted")
	}
	if _, err := NewAllowlist([]string{"not a host!"}); err == nil {
		t.Error("bad entry accepted")
	}
}

func TestAllowlistPartialFailureNoGrowth(t *testing.T) {
	a, err := NewAllowlist([]string{"ok.example.com", "flaky.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	failFlaky := false
	okIP := "198.51.100.1"
	a.lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
		if host == "ok.example.com" {
			return []netip.Addr{netip.MustParseAddr(okIP)}, nil
		}
		if failFlaky {
			return nil, context.DeadlineExceeded
		}
		return []netip.Addr{netip.MustParseAddr("198.51.100.2")}, nil
	}
	a.Refresh(context.Background())
	failFlaky = true
	okIP = "198.51.100.3"
	for range 10 {
		a.Refresh(context.Background())
	}
	got := *a.resolved.Load()
	if len(got) != 2 {
		t.Fatalf("expected 2 deduplicated IPs after repeated partial failures, got %d: %v", len(got), got)
	}
	if !a.Allowed(netip.MustParseAddr("198.51.100.3")) || !a.Allowed(netip.MustParseAddr("198.51.100.2")) {
		t.Fatalf("expected updated ok IP and cached flaky IP, got %v", got)
	}
	if a.Allowed(netip.MustParseAddr("198.51.100.1")) {
		t.Fatalf("stale IP of healthy host was kept: %v", got)
	}
}
