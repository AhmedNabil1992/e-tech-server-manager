package server

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
)

// cgnat is 100.64.0.0/10: carrier NAT and overlay networks such as Tailscale. Not public.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

func isPublic(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsValid() && a.IsGlobalUnicast() && !a.IsPrivate() && !cgnat.Contains(a)
}

// hostPublicIPs lists the public addresses on the host's own interfaces, IPv4 first.
// It reads the host's network namespace through the mounted host /proc (PID 1), so
// Docker bridge addresses never show up. A server behind 1:1 NAT (AWS, GCP) has only
// private addresses on its interfaces, and this returns nothing.
func hostPublicIPs(proc string) []netip.Addr {
	var out []netip.Addr
	seen := map[netip.Addr]bool{}
	add := func(a netip.Addr) {
		if isPublic(a) && !seen[a] && len(out) < 4 {
			seen[a] = true
			out = append(out, a)
		}
	}
	for _, a := range parseFibTrie(readProc(proc, "1/net/fib_trie")) {
		add(a)
	}
	for _, a := range parseIfInet6(readProc(proc, "1/net/if_inet6")) {
		add(a)
	}
	return out
}

func readProc(proc, name string) []byte {
	b, _ := os.ReadFile(filepath.Join(proc, name))
	return b
}

// parseFibTrie returns the local IPv4 addresses in /proc/net/fib_trie: a "|-- a.b.c.d"
// line followed by "/32 host LOCAL".
func parseFibTrie(b []byte) []netip.Addr {
	var out []netip.Addr
	var last netip.Addr
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if rest, ok := strings.CutPrefix(line, "|-- "); ok {
			last, _ = netip.ParseAddr(strings.TrimSpace(rest))
			continue
		}
		if last.IsValid() && strings.HasPrefix(line, "/32 host LOCAL") {
			out = append(out, last)
		}
	}
	return out
}

// parseIfInet6 returns the global-scope addresses in /proc/net/if_inet6
// ("<32 hex digits> <ifindex> <prefixlen> <scope> <flags> <name>").
func parseIfInet6(b []byte) []netip.Addr {
	var out []netip.Addr
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 6 || f[3] != "00" {
			continue
		}
		raw, err := hex.DecodeString(f[0])
		if err != nil || len(raw) != 16 {
			continue
		}
		out = append(out, netip.AddrFrom16([16]byte(raw)))
	}
	return out
}
