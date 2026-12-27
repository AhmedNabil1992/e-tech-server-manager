// Package agent is the agent side of a core-to-agent link: a listener that only lets
// the core's addresses in, and the mutual-TLS control server behind it.
package agent

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"servergate/internal/config"
)

// Allowlist holds IPs and CIDRs, plus host names that are resolved again from time to time.
type Allowlist struct {
	fixed    []netip.Prefix
	names    []string
	rmu      sync.Mutex
	byName   map[string][]netip.Addr
	resolved atomic.Pointer[[]netip.Addr]
	lookup   func(ctx context.Context, host string) ([]netip.Addr, error)
}

// NewAllowlist parses entries: an IP, a CIDR, or a host name.
func NewAllowlist(entries []string) (*Allowlist, error) {
	a := &Allowlist{
		byName: map[string][]netip.Addr{},
		lookup: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		},
	}
	for _, e := range entries {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		if p, err := config.ParsePrefix(e); err == nil {
			a.fixed = append(a.fixed, p)
			continue
		}
		h := strings.TrimSuffix(strings.ToLower(e), ".")
		if !validHost(h) {
			return nil, fmt.Errorf("%q is not an IP, CIDR or domain name", e)
		}
		a.names = append(a.names, h)
	}
	if len(a.fixed) == 0 && len(a.names) == 0 {
		return nil, fmt.Errorf("the allowlist is empty: give the core's IP or domain")
	}
	empty := []netip.Addr{}
	a.resolved.Store(&empty)
	return a, nil
}

func validHost(h string) bool {
	if len(h) == 0 || len(h) > 253 {
		return false
	}
	for _, l := range strings.Split(h, ".") {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for _, c := range l {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// Refresh resolves the host names. On a failed lookup the old addresses of that
// name are kept, so a DNS hiccup never locks the core out.
func (a *Allowlist) Refresh(ctx context.Context) {
	if len(a.names) == 0 {
		return
	}
	a.rmu.Lock()
	defer a.rmu.Unlock()
	for _, n := range a.names {
		lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		addrs, err := a.lookup(lctx, n)
		cancel()
		if err != nil {
			log.Printf("agent: cannot resolve allowed host %s: %v", n, err)
			continue
		}
		clean := make([]netip.Addr, 0, len(addrs))
		for _, ad := range addrs {
			clean = append(clean, ad.Unmap())
		}
		a.byName[n] = clean
	}
	seen := map[netip.Addr]bool{}
	var next []netip.Addr
	for _, n := range a.names {
		for _, ad := range a.byName[n] {
			if !seen[ad] {
				seen[ad] = true
				next = append(next, ad)
			}
		}
	}
	a.resolved.Store(&next)
}

// Run refreshes the host names every interval until ctx ends.
func (a *Allowlist) Run(ctx context.Context, every time.Duration) {
	if len(a.names) == 0 {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a.Refresh(ctx)
		}
	}
}

func (a *Allowlist) Allowed(ip netip.Addr) bool {
	ip = ip.Unmap()
	for _, p := range a.fixed {
		if p.Contains(ip) {
			return true
		}
	}
	for _, r := range *a.resolved.Load() {
		if r == ip {
			return true
		}
	}
	return false
}

func (a *Allowlist) String() string {
	parts := make([]string, 0, len(a.fixed)+len(a.names))
	for _, p := range a.fixed {
		parts = append(parts, p.String())
	}
	return strings.Join(append(parts, a.names...), ", ")
}

// Listener closes every connection whose source address is not allowed, before a
// single byte is read from it.
type Listener struct {
	net.Listener
	Allow *Allowlist

	mu       sync.Mutex
	lastLog  time.Time
	refusals int
}

func (l *Listener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		ap, perr := netip.ParseAddrPort(c.RemoteAddr().String())
		if perr == nil && l.Allow.Allowed(ap.Addr()) {
			return c, nil
		}
		c.Close()
		l.logRefusal(c.RemoteAddr().String())
	}
}

// logRefusal logs at most one line a minute, so a port scan cannot flood the log.
func (l *Listener) logRefusal(from string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.refusals++
	if time.Since(l.lastLog) < time.Minute {
		return
	}
	log.Printf("agent: refused %d connection(s) from addresses not in GATE_AGENT_ALLOW (latest %s)", l.refusals, from)
	l.lastLog, l.refusals = time.Now(), 0
}
