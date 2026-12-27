// Package deploy runs apps from git: the core keeps each app's settings, watches its
// branch (webhook or polling) and asks every target server to deploy; each server runs
// the checkout and the deploy command in a short-lived runner container.
package deploy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// Remote is a parsed repository URL.
type Remote struct {
	SSH   bool
	HTTPS bool   // an https:// URL: the only kind an access token is sent to
	User  string // ssh user, usually git
	Host string
	Port int
	Path string // as sent to the server: owner/repo.git (scp form) or /owner/repo.git
	URL  string // the URL as given, for git itself
}

var (
	scpRe    = regexp.MustCompile(`^([a-zA-Z0-9._-]+)@([a-zA-Z0-9.-]+):([a-zA-Z0-9._~/-]+)$`)
	pathRe   = regexp.MustCompile(`^/?[a-zA-Z0-9._~/-]+$`)
	branchRe = regexp.MustCompile(`^[a-zA-Z0-9._/-]{1,200}$`)
)

// ParseRemote accepts git@host:owner/repo.git, ssh://git@host[:port]/owner/repo.git and
// https://host/owner/repo(.git).
func ParseRemote(s string) (Remote, error) {
	s = strings.TrimSpace(s)
	bad := fmt.Errorf("%q is not a repository URL: use git@github.com:owner/repo.git or https://github.com/owner/repo.git", s)
	if s == "" || len(s) > 512 || strings.HasPrefix(s, "-") || strings.ContainsAny(s, " \t\r\n'\"\\`$;&|<>") {
		return Remote{}, bad
	}
	if m := scpRe.FindStringSubmatch(s); m != nil && !strings.Contains(s, "://") {
		if strings.Contains(m[3], "..") {
			return Remote{}, bad
		}
		return Remote{SSH: true, User: m[1], Host: strings.ToLower(m[2]), Port: 22, Path: m[3], URL: s}, nil
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || !pathRe.MatchString(u.Path) ||
		strings.Contains(u.Path, "..") || len(strings.Trim(u.Path, "/")) == 0 {
		return Remote{}, bad
	}
	r := Remote{Host: strings.ToLower(u.Hostname()), Path: u.Path, URL: s, HTTPS: u.Scheme == "https"}
	if p := u.Port(); p != "" {
		if r.Port, err = strconv.Atoi(p); err != nil || r.Port < 1 || r.Port > 65535 {
			return Remote{}, bad
		}
	}
	switch u.Scheme {
	case "ssh":
		r.SSH = true
		r.User = u.User.Username()
		if r.User == "" {
			r.User = "git"
		}
		if _, hasPass := u.User.Password(); hasPass {
			return Remote{}, errors.New("put no password in the repository URL")
		}
		if r.Port == 0 {
			r.Port = 22
		}
	case "https", "http":
		if u.User != nil {
			return Remote{}, errors.New("put no user or token in the repository URL: choose \"Access token\" and paste the token there")
		}
		if r.Port == 0 {
			r.Port = map[string]int{"https": 443, "http": 80}[u.Scheme]
		}
	default:
		return Remote{}, bad
	}
	return r, nil
}

// ErrTokenHTTP refuses an access token for a plain http:// repository, which would
// send it unencrypted.
var ErrTokenHTTP = errors.New("an access token is sent only over https: use the https:// URL of the repository")

// ErrPlainHTTP refuses to deploy from an http:// repository: anyone on the network
// path could swap the code, which then runs with control of the server.
var ErrPlainHTTP = errors.New("code is deployed only over https or SSH: use the https:// URL of the repository")

// CheckAccess reports whether auth can be used with the repository r.
func CheckAccess(r Remote, auth string) error {
	if auth == "none" && !r.SSH && !r.HTTPS {
		return ErrPlainHTTP
	}
	switch auth {
	case "key":
		if !r.SSH {
			return errors.New("a deploy key works with the SSH URL of the repository (git@github.com:owner/repo.git)")
		}
	case "token":
		if r.SSH {
			return errors.New("an access token works with the HTTPS URL of the repository (https://github.com/owner/repo.git)")
		}
		if !r.HTTPS {
			return ErrTokenHTTP
		}
	case "none":
	default:
		return errors.New(`access must be "key", "token" or "none"`)
	}
	return nil
}

// ValidBranch reports whether b is a branch name the gate accepts.
func ValidBranch(b string) bool {
	return branchRe.MatchString(b) && !strings.Contains(b, "..") && !strings.HasPrefix(b, "-") &&
		!strings.HasPrefix(b, "/") && !strings.HasSuffix(b, "/") && !strings.HasSuffix(b, ".lock")
}

// httpPrefix is the scheme://host[:port]/ an HTTPS token is sent to, and only to.
func (r Remote) httpPrefix() string {
	u, _ := url.Parse(r.URL)
	return u.Scheme + "://" + u.Host + "/"
}

// BasicAuth is the base64 user:token pair for an HTTPS token. A token typed as
// user:token keeps its user; otherwise the user GitLab or GitHub expects is used.
func BasicAuth(host, token string) string {
	user := "x-access-token"
	if strings.Contains(host, "gitlab") {
		user = "oauth2"
	}
	if u, t, ok := strings.Cut(token, ":"); ok && u != "" && t != "" {
		user, token = u, t
	}
	return base64.StdEncoding.EncodeToString([]byte(user + ":" + token))
}

// ---- deploy keys -------------------------------------------------------------------

// NewDeployKey makes an ed25519 key pair: the OpenSSH private key and the public key
// line to add to the repository as a read-only deploy key.
func NewDeployKey(comment string) (priv, pub string, err error) {
	pk, sk, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	blk, err := ssh.MarshalPrivateKey(sk, comment)
	if err != nil {
		return "", "", err
	}
	sp, err := ssh.NewPublicKey(pk)
	if err != nil {
		return "", "", err
	}
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp)))
	return string(pem.EncodeToMemory(blk)), line + " " + comment, nil
}

// ---- host keys ------------------------------------------------------------------------

// wellKnown are the published SSH host keys of the big git hosts, so the first
// contact with them is checked as well.
const wellKnown = `github.com ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl
github.com ecdsa-sha2-nistp256 AAAAE2VjZHNhLXNoYTItbmlzdHAyNTYAAAAIbmlzdHAyNTYAAABBBEmKSENjQEezOmxkZMy7opKgwFB9nkt5YRrYMjNuG5N87uRgg6CLrbo5wAdT/y6v0mKV0U2w0WZ2YB/++Tpockg=
gitlab.com ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAfuCHKVTjquxvt6CM6tdG4SLp1Btn/nOeHHE5UOzRdf
gitlab.com ecdsa-sha2-nistp256 AAAAE2VjZHNhLXNoYTItbmlzdHAyNTYAAAAIbmlzdHAyNTYAAABBBFSMqzJeV9rUzU4kWitGjeR4PWSa29SPqJ1fVkhtj3Hw9xjLVXVYrU9QlYWrOLXBpQ6KWjbjTDTdDkoohFzgbEY=
`

// KnownHostsFile is the known_hosts the runner's ssh checks: the well-known hosts
// plus what was pinned for this app.
func KnownHostsFile(pinned string) string {
	return wellKnown + strings.TrimSpace(pinned) + "\n"
}

func hostKeysFor(pinned, addr string) []ssh.PublicKey {
	var out []ssh.PublicKey
	in := []byte(wellKnown + pinned)
	for len(in) > 0 {
		_, hosts, key, _, rest, err := ssh.ParseKnownHosts(in)
		if err != nil {
			break
		}
		for _, h := range hosts {
			if h == addr {
				out = append(out, key)
			}
		}
		in = rest
	}
	return out
}

// hostKeyCheck accepts the keys known for the host; for a host never seen it accepts
// the key and reports it in *learned (trust on first use).
func hostKeyCheck(pinned string, learned *string) ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		addr := knownhosts.Normalize(hostname)
		known := hostKeysFor(pinned, addr)
		if len(known) == 0 {
			*learned = knownhosts.Line([]string{addr}, key)
			return nil
		}
		for _, k := range known {
			if bytes.Equal(k.Marshal(), key.Marshal()) {
				return nil
			}
		}
		return fmt.Errorf("the SSH host key of %s is not the one pinned for this app (%s): if the host really changed its key, clear the pinned key in the app's settings", addr, ssh.FingerprintSHA256(key))
	}
}

// ---- ls-remote --------------------------------------------------------------------------

// Access is what LsRemote needs to read a repository.
type Access struct {
	Auth       string // key | token | none
	Key        string // OpenSSH private key
	Token      string
	KnownHosts string // pinned host keys
}

// Head returns the commit at the tip of branch, without a git binary. For an SSH
// remote it also returns a host key line it learned on first contact ("" otherwise).
func Head(ctx context.Context, repo, branch string, a Access) (commit, learned string, err error) {
	r, err := ParseRemote(repo)
	if err != nil {
		return "", "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var refs map[string]string
	if r.SSH {
		refs, learned, err = lsRemoteSSH(ctx, r, a)
	} else {
		refs, err = lsRemoteHTTP(ctx, r, a)
	}
	if err != nil {
		return "", learned, err
	}
	c, ok := refs["refs/heads/"+branch]
	if !ok {
		return "", learned, fmt.Errorf("the repository has no branch %q", branch)
	}
	return c, learned, nil
}

func lsRemoteHTTP(ctx context.Context, r Remote, a Access) (map[string]string, error) {
	refs, _, err := advertiseHTTP(ctx, r, a)
	return refs, err
}

// gitRequest is a request to the repository's smart HTTP service, signed in with the
// app's token, and the client to send it with.
func gitRequest(ctx context.Context, r Remote, a Access, method, path string, body io.Reader) (*http.Client, *http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(r.URL, "/")+path, body)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", "git/2.45.0 (mg-server-gate)")
	if a.Auth == "token" && a.Token != "" {
		if !r.HTTPS {
			return nil, nil, ErrTokenHTTP
		}
		req.Header.Set("Authorization", "Basic "+BasicAuth(r.Host, a.Token))
	}
	return &http.Client{Transport: gitTransport, CheckRedirect: keepTokenOn(req.URL)}, req, nil
}

// httpStatusErr explains a git server's HTTP answer that is not 200.
func httpStatusErr(r Remote, a Access, code int) error {
	switch {
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		if a.Auth == "token" {
			return fmt.Errorf("%s refused the token (HTTP %d): check it can read this repository and has not expired", r.Host, code)
		}
		return fmt.Errorf("%s asks for sign-in (HTTP %d): the repository is private, so choose a deploy key or an access token", r.Host, code)
	case code == http.StatusNotFound:
		return fmt.Errorf("%s says the repository does not exist (HTTP 404): check the URL; a private repository also answers 404 without access", r.Host)
	default:
		return fmt.Errorf("%s answered HTTP %d", r.Host, code)
	}
}

// advertiseHTTP reads the refs of an HTTPS repository and the server's capabilities.
func advertiseHTTP(ctx context.Context, r Remote, a Access) (map[string]string, string, error) {
	c, req, err := gitRequest(ctx, r, a, http.MethodGet, "/info/refs?service=git-upload-pack", nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("cannot reach %s: %v", r.Host, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", httpStatusErr(r, a, resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "git-upload-pack-advertisement") {
		return nil, "", fmt.Errorf("%s did not answer as a git server (content type %q): check the URL", r.Host, ct)
	}
	br := bufio.NewReader(io.LimitReader(resp.Body, 32<<20))
	// "# service=git-upload-pack" and a flush come before the refs.
	first, err := readPkt(br)
	if err != nil {
		return nil, "", err
	}
	if !strings.HasPrefix(string(first), "# service=") {
		return parseAdvert(br, first)
	}
	if _, err := readPkt(br); err != nil { // the flush
		return nil, "", err
	}
	return parseAdvert(br, nil)
}

// gitTransport is what lsRemoteHTTP connects with (nil: Go's default). Tests set it.
var gitTransport http.RoundTripper

// keepTokenOn is the redirect policy for reading a repository: the token goes only
// to the host it was given for, and only over https.
func keepTokenOn(orig *url.URL) func(*http.Request, []*http.Request) error {
	return func(next *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if next.URL.Host != orig.Host || next.URL.Scheme != "https" {
			next.Header.Del("Authorization")
		}
		return nil
	}
}

func lsRemoteSSH(ctx context.Context, r Remote, a Access) (map[string]string, string, error) {
	c, learned, err := dialUploadPack(ctx, r, a)
	if err != nil {
		return nil, learned, err
	}
	defer c.Close()
	refs, _, err := parseAdvert(c.out, nil)
	_, _ = c.stdin.Write([]byte("0000")) // we want no pack: end the conversation
	_ = c.stdin.Close()
	if err != nil {
		return nil, learned, c.explain(err)
	}
	return refs, learned, nil
}

// uploadPack is a git-upload-pack running on the git server over SSH.
type uploadPack struct {
	host   string
	nc     net.Conn
	client *ssh.Client
	sess   *ssh.Session
	stdin  io.WriteCloser
	out    *bufio.Reader
	stderr bytes.Buffer
}

func (c *uploadPack) Close() {
	c.sess.Close()
	c.client.Close()
	c.nc.Close()
}

// explain prefers what the git server said on stderr to a protocol error.
func (c *uploadPack) explain(err error) error {
	if msg := strings.TrimSpace(c.stderr.String()); msg != "" {
		return fmt.Errorf("%s: %s", c.host, firstLine(msg))
	}
	return err
}

// dialUploadPack signs in with the deploy key and starts git-upload-pack for the
// repository. It also returns a host key line learned on first contact.
func dialUploadPack(ctx context.Context, r Remote, a Access) (*uploadPack, string, error) {
	if a.Auth != "key" || a.Key == "" {
		return nil, "", errors.New("an SSH repository URL needs a deploy key: choose \"Deploy key\", or use the https:// URL")
	}
	signer, err := ssh.ParsePrivateKey([]byte(a.Key))
	if err != nil {
		return nil, "", fmt.Errorf("the app's deploy key is not valid: %v", err)
	}
	var learned string
	cfg := &ssh.ClientConfig{User: r.User, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: hostKeyCheck(a.KnownHosts, &learned), Timeout: 15 * time.Second}
	addr := net.JoinHostPort(r.Host, strconv.Itoa(r.Port))
	var d net.Dialer
	nc, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, "", fmt.Errorf("cannot reach %s: %v", addr, err)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = nc.SetDeadline(dl)
	}
	cc, chans, reqs, err := ssh.NewClientConn(nc, addr, cfg)
	if err != nil {
		nc.Close()
		if strings.Contains(err.Error(), "unable to authenticate") {
			return nil, learned, fmt.Errorf("%s refused the deploy key: add the public key shown here to the repository (Settings, Deploy keys)", r.Host)
		}
		return nil, learned, fmt.Errorf("%s: %v", addr, err)
	}
	c := &uploadPack{host: r.Host, nc: nc, client: ssh.NewClient(cc, chans, reqs)}
	if c.sess, err = c.client.NewSession(); err != nil {
		c.client.Close()
		nc.Close()
		return nil, learned, err
	}
	c.stdin, _ = c.sess.StdinPipe()
	stdout, _ := c.sess.StdoutPipe()
	c.sess.Stderr = &c.stderr
	if err := c.sess.Start("git-upload-pack " + shellQuote(r.Path)); err != nil {
		c.Close()
		return nil, learned, err
	}
	c.out = bufio.NewReaderSize(io.LimitReader(stdout, 64<<20), 64<<10)
	return c, learned, nil
}

// readPkt reads one git pkt-line; a flush packet returns nil, nil.
func readPkt(r *bufio.Reader) ([]byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, fmt.Errorf("reading the git server's answer: %w", err)
	}
	var n [2]byte
	if _, err := hex.Decode(n[:], hdr[:]); err != nil {
		if bytes.HasPrefix(hdr[:], []byte("ERR")) || bytes.HasPrefix(hdr[:], []byte("fata")) {
			rest, _ := r.ReadString('\n')
			return nil, fmt.Errorf("git server: %s", strings.TrimSpace(string(hdr[:])+rest))
		}
		return nil, errors.New("the git server's answer is not git protocol")
	}
	size := int(n[0])<<8 | int(n[1])
	if size == 0 || size == 1 || size == 2 { // flush, delim, response-end
		return nil, nil
	}
	if size < 4 {
		return nil, errors.New("bad pkt-line length")
	}
	b := make([]byte, size-4)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, fmt.Errorf("reading the git server's answer: %w", err)
	}
	return b, nil
}

// parseRefs reads a v0 ref advertisement up to its flush (first is an already read line).
func parseRefs(r *bufio.Reader, first []byte) (map[string]string, error) {
	refs, _, err := parseAdvert(r, first)
	return refs, err
}

// parseAdvert is parseRefs that also returns the capabilities the server listed.
func parseAdvert(r *bufio.Reader, first []byte) (map[string]string, string, error) {
	refs := map[string]string{}
	var caps string
	line := first
	for {
		if line == nil {
			var err error
			if line, err = readPkt(r); err != nil {
				return nil, "", err
			}
			if line == nil {
				return refs, caps, nil
			}
		}
		s := strings.TrimRight(string(line), "\n")
		if strings.HasPrefix(s, "ERR ") {
			return nil, "", fmt.Errorf("git server: %s", s[4:])
		}
		s, c, hasCaps := strings.Cut(s, "\x00") // capabilities after the first ref
		if hasCaps && caps == "" {
			caps = c
		}
		if sha, name, ok := strings.Cut(s, " "); ok && isSHA(sha) {
			refs[name] = sha
		}
		line = nil
	}
}

func isSHA(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// shellQuote single-quotes s for a POSIX shell.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return s
}
