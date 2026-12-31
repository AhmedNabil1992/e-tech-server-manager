package server

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	"servergate/internal/config"
)

const fibTrie = `Main:
  +-- 0.0.0.0/0 3 0 5
     |-- 0.0.0.0
        /0 universe UNICAST
     +-- 95.111.239.0/24 2 0 2
        |-- 95.111.239.0
           /24 link UNICAST
        |-- 95.111.239.24
           /32 host LOCAL
     |-- 100.101.102.103
        /32 host LOCAL
     |-- 172.17.0.1
        /32 host LOCAL
  +-- 127.0.0.0/8 2 0 2
     |-- 127.0.0.1
        /32 host LOCAL
Local:
  +-- 0.0.0.0/0 3 0 5
     |-- 95.111.239.24
        /32 host LOCAL
`

const ifInet6 = `00000000000000000000000000000001 01 80 10 80       lo
20010db8000000000000000000000024 02 40 00 80     eth0
fe80000000000000025056fffe000001 02 40 20 80     eth0
fd000000000000000000000000000001 03 40 00 80  docker0
`

func writeProc(t *testing.T, fib, inet6 string) string {
	t.Helper()
	proc := t.TempDir()
	if err := os.MkdirAll(filepath.Join(proc, "1", "net"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"fib_trie": fib, "if_inet6": inet6} {
		if err := os.WriteFile(filepath.Join(proc, "1", "net", name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return proc
}

func TestCoreAllow(t *testing.T) {
	req := func(host string) *http.Request { r := httptest.NewRequest("GET", "/", nil); r.Host = host; return r }

	// Public interface addresses win over the panel's domain.
	proc := writeProc(t, fibTrie, ifInet6)
	if got := coreAllow(req("track.example.com"), proc); got != "95.111.239.24,2001:db8::24" {
		t.Fatalf("interfaces: %q", got)
	}

	// Behind NAT: no public interface address, so the public IP the panel was opened on.
	nat := writeProc(t, "Main:\n     |-- 10.0.0.5\n        /32 host LOCAL\n", "")
	if got := coreAllow(req("203.0.113.7:8080"), nat); got != "203.0.113.7" {
		t.Fatalf("nat, ip host: %q", got)
	}
	// A domain is never used, nor a private or loopback address.
	for _, host := range []string{"track.example.com", "localhost:7070", "127.0.0.1:7070", "10.0.0.5"} {
		if got := coreAllow(req(host), nat); got != corePlaceholder {
			t.Fatalf("%s: %q", host, got)
		}
	}
	// No host /proc at all.
	if got := coreAllow(req("panel.example.com"), filepath.Join(t.TempDir(), "none")); got != corePlaceholder {
		t.Fatalf("no proc: %q", got)
	}
}

func TestVPNAgentAddresses(t *testing.T) {
	allow, bind := vpnAgentAddresses(netip.MustParseAddr("192.168.30.10"), "192.168.30.20")
	if allow != "192.168.30.10" || bind != "192.168.30.20" {
		t.Fatalf("unexpected addresses %q %q", allow, bind)
	}
	allow, bind = vpnAgentAddresses(netip.Addr{}, "8.8.8.8")
	if allow != "<core-vpn-ip>" || bind != "<agent-vpn-ip>" {
		t.Fatalf("unsafe fallback %q %q", allow, bind)
	}
}

func TestVPNServerInputRejectsPublicAndDNS(t *testing.T) {
	s := &Server{cfg: &config.Config{FleetVPNIP: netip.MustParseAddr("192.168.30.10")}}
	for _, a := range []string{"8.8.8.8", "example.com", "127.0.0.1", "0.0.0.0"} {
		if _, _, err := s.checkServerInput(serverInput{Name: "node", Address: a, Port: 7443}); err == nil {
			t.Errorf("VPN core accepted %s", a)
		}
	}
	if _, addr, err := s.checkServerInput(serverInput{Name: "node", Address: "192.168.30.20", Port: 7443}); err != nil || addr != "192.168.30.20" {
		t.Fatalf("VPN core rejected private agent: %s %v", addr, err)
	}
}

func TestNativeCoreProxyPolicy(t *testing.T) {
	for _, path := range []string{"containers", "nginx/config", "docker/storage", "deploys", "disk/folders", "metrics/memory"} {
		if nativeNodeRoute("GET", path, false) {
			t.Fatalf("unsafe remote route %s", path)
		}
	}
	if !nativeNodeRoute("GET", "native", false) || nativeNodeRoute("PUT", "alerts/settings", false) || !nativeNodeRoute("PUT", "alerts/settings", true) || nativeNodeRoute("POST", "update", true) {
		t.Fatal("incorrect native policy")
	}
}
