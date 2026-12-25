package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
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
