// Package cloudflare knows the address ranges Cloudflare's edge connects from, so the
// gate can believe the X-Forwarded-For it writes when a domain is proxied through
// Cloudflare. A list is built in; Fetch refreshes it from cloudflare.com.
package cloudflare

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

// builtin is https://www.cloudflare.com/ips-v4 and ips-v6 as of 2026-12-27. It is
// used until a fetch succeeds, and when cloudflare.com can't be reached.
var builtin = []string{
	"173.245.48.0/20", "103.21.244.0/22", "103.22.200.0/22", "103.31.4.0/22",
	"141.101.64.0/18", "108.162.192.0/18", "190.93.240.0/20", "188.114.96.0/20",
	"197.234.240.0/22", "198.41.128.0/17", "162.158.0.0/15", "104.16.0.0/13",
	"104.24.0.0/14", "172.64.0.0/13", "131.0.72.0/22",
	"2400:cb00::/32", "2606:4700::/32", "2803:f800::/32", "2405:b500::/32",
	"2405:8100::/32", "2a06:98c0::/29", "2c0f:f248::/32",
}

// Builtin returns the built-in ranges.
func Builtin() []netip.Prefix {
	out := make([]netip.Prefix, len(builtin))
	for i, s := range builtin {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

// Source is where Fetch reads the lists; tests point it elsewhere.
var Source = "https://www.cloudflare.com"

const (
	maxBody   = 16 << 10
	maxRanges = 200
	// The widest range accepted. Cloudflare's are /12 and /29 at their widest; a
	// broader one means the answer is not what it should be, and trusting it would let
	// a large part of the internet choose the IP the gate sees.
	minBits4 = 10
	minBits6 = 24
)

// Fetch reads the current IPv4 and IPv6 lists. It fails, and the caller keeps what
// it has, unless both lists parse and every range is plausible.
func Fetch(ctx context.Context, c *http.Client) ([]netip.Prefix, error) {
	if c == nil {
		c = &http.Client{Timeout: 20 * time.Second}
	}
	var all []netip.Prefix
	for _, v := range []int{4, 6} {
		list, err := fetchOne(ctx, c, fmt.Sprintf("%s/ips-v%d", Source, v), v)
		if err != nil {
			return nil, err
		}
		all = append(all, list...)
	}
	return all, nil
}

func fetchOne(ctx context.Context, c *http.Client, url string, v int) ([]netip.Prefix, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxBody {
		return nil, fmt.Errorf("%s: answer too large", url)
	}
	return Parse(string(body), v)
}

// Parse reads one list, a range per line, all of IP version v.
func Parse(body string, v int) ([]netip.Prefix, error) {
	var out []netip.Prefix
	sc := bufio.NewScanner(strings.NewReader(body))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		p, err := netip.ParsePrefix(line)
		if err != nil {
			return nil, fmt.Errorf("invalid range %q", line)
		}
		a := p.Addr()
		switch {
		case a.Zone() != "" || a.Is4In6():
			return nil, fmt.Errorf("invalid range %q", line)
		case v == 4 && (!a.Is4() || p.Bits() < minBits4),
			v == 6 && (!a.Is6() || p.Bits() < minBits6):
			return nil, fmt.Errorf("unexpected range %q in the IPv%d list", line, v)
		}
		out = append(out, p.Masked())
	}
	if len(out) == 0 {
		return nil, errors.New("empty list")
	}
	if len(out) > maxRanges {
		return nil, errors.New("too many ranges")
	}
	return out, nil
}
