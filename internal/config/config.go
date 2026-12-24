// Package config reads the gate's settings from environment variables.
package config

import (
	"fmt"
	"net/netip"
	"os"
	"regexp"
	"strings"
	"time"
)

type Config struct {
	Listen         string // address the HTTP server binds to inside the container
	DataDir        string // state.json and metrics history
	DockerSocket   string // path to the Docker Engine socket
	HostProc       string // host /proc mounted read-only
	HostRoot       string // host / mounted read-only (disk usage only)
	NginxContainer string // name of the nginx container the gate drives
	VhostDir       string // where the gate writes its vhosts (as the gate sees it)
	CertDir        string // where the gate writes certificates (as the gate sees it)
	NginxCertDir   string // the same certificate folder as nginx sees it
	GateUpstream   string // host:port nginx uses to reach the gate; detected when empty
	ACMEDirectory  string // ACME directory URL (Let's Encrypt production by default)
	ACMEEmail      string // optional contact for the ACME account
	AllowedIPs     []netip.Prefix
	TrustedProxies []netip.Prefix
	SampleInterval time.Duration
	AdminUser      string // GATE_ADMIN_USER, default admin
	AdminPassword  string // GATE_ADMIN_PASSWORD, required
}

// MinPassword is the shortest admin password the gate accepts.
const MinPassword = 12

var userRe = regexp.MustCompile(`^[a-zA-Z0-9_.-]{2,32}$`)

func Load() (*Config, error) {
	c := &Config{
		Listen:         env("GATE_LISTEN", ":7070"),
		DataDir:        env("GATE_DATA_DIR", "/data"),
		DockerSocket:   env("GATE_DOCKER_SOCKET", "/var/run/docker.sock"),
		HostProc:       env("GATE_HOST_PROC", "/host/proc"),
		HostRoot:       env("GATE_HOST_ROOT", "/host/root"),
		NginxContainer: env("GATE_NGINX_CONTAINER", "gate-nginx"),
		VhostDir:       env("GATE_VHOST_DIR", "/nginx/gate.d"),
		CertDir:        env("GATE_CERT_DIR", "/nginx/certs"),
		NginxCertDir:   env("GATE_NGINX_CERT_DIR", "/etc/nginx/gate-certs"),
		GateUpstream:   os.Getenv("GATE_UPSTREAM"),
		ACMEDirectory:  env("GATE_ACME_DIRECTORY", "https://acme-v02.api.letsencrypt.org/directory"),
		ACMEEmail:      strings.TrimSpace(os.Getenv("GATE_ACME_EMAIL")),
		AdminUser:      env("GATE_ADMIN_USER", "admin"),
		AdminPassword:  os.Getenv("GATE_ADMIN_PASSWORD"),
	}
	var err error
	if c.AllowedIPs, err = ParsePrefixes(os.Getenv("GATE_ALLOWED_IPS")); err != nil {
		return nil, fmt.Errorf("GATE_ALLOWED_IPS: %w", err)
	}
	// nginx reaches the gate over a Docker network, so private ranges are trusted to
	// set X-Forwarded-For by default. Never publish the gate's port to the internet.
	if c.TrustedProxies, err = ParsePrefixes(env("GATE_TRUSTED_PROXIES",
		"10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,127.0.0.0/8,::1/128,fc00::/7")); err != nil {
		return nil, fmt.Errorf("GATE_TRUSTED_PROXIES: %w", err)
	}
	if c.SampleInterval, err = time.ParseDuration(env("GATE_SAMPLE_INTERVAL", "15s")); err != nil {
		return nil, fmt.Errorf("GATE_SAMPLE_INTERVAL: %w", err)
	}
	if c.SampleInterval < 5*time.Second {
		return nil, fmt.Errorf("GATE_SAMPLE_INTERVAL must be at least 5s")
	}
	if !userRe.MatchString(c.AdminUser) {
		return nil, fmt.Errorf("GATE_ADMIN_USER: use 2-32 letters, digits, dot, dash or underscore")
	}
	if len(c.AdminPassword) < MinPassword {
		return nil, fmt.Errorf("GATE_ADMIN_PASSWORD must be set in .env and be at least %d characters", MinPassword)
	}
	return c, nil
}

// ParsePrefixes accepts IPs and CIDRs separated by commas, spaces or newlines.
func ParsePrefixes(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, f := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\n' || r == '\r' || r == '\t' || r == ';'
	}) {
		p, err := ParsePrefix(f)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func ParsePrefix(s string) (netip.Prefix, error) {
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return netip.Prefix{}, fmt.Errorf("invalid CIDR %q", s)
		}
		return p.Masked(), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("invalid IP %q", s)
	}
	a = a.Unmap()
	return netip.PrefixFrom(a, a.BitLen()), nil
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}
