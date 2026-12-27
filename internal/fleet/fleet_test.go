package fleet

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"servergate/internal/agent"
	"servergate/internal/link"
	"servergate/internal/node"
	"servergate/internal/store"
)

type rig struct {
	core  *Manager
	cst   *store.Store
	a     store.Agent
	agent *agent.Server
	stop  func()
}

// newRig starts an agent on 127.0.0.1 and registers it in a core. allow is the
// agent's allowlist; secretForAgent lets a test install the agent with a wrong token.
func newRig(t *testing.T, allow []string, wrongToken bool) *rig {
	t.Helper()
	dir := t.TempDir()
	cst, err := store.Open(filepath.Join(dir, "core.json"))
	if err != nil {
		t.Fatal(err)
	}
	core, err := New(cst, "test")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	a := store.Agent{ID: "srv1", Name: "one", Address: "127.0.0.1", Port: port, Secret: NewSecret()}
	if err := cst.Update(func(s *store.State) error { s.Servers = append(s.Servers, a); return nil }); err != nil {
		t.Fatal(err)
	}
	tok, err := link.ParseToken(core.Token(a))
	if err != nil {
		t.Fatal(err)
	}
	if wrongToken {
		tok.Secret = link.NewSecret()
	}
	ast, err := store.Open(filepath.Join(dir, "agent.json"))
	if err != nil {
		t.Fatal(err)
	}
	al, err := agent.NewAllowlist(allow)
	if err != nil {
		t.Fatal(err)
	}
	nodeAPI := http.NewServeMux()
	nodeAPI.HandleFunc("GET /overview", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"host":{"hostname":"agent-host"},"gate":{"version":"test"},"user":"`+r.Header.Get(node.UserHeader)+`"}`)
	})
	as := &agent.Server{Token: tok, Allow: al, Node: nodeAPI, Version: "test", Hostname: func() string { return "agent-host" }}
	if err := as.LoadCert(ast); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go as.Serve(ctx, ln)
	return &rig{core: core, cst: cst, a: a, agent: as, stop: cancel}
}

func (r *rig) current() store.Agent {
	snap := r.cst.Snapshot()
	return *snap.Server(r.a.ID)
}

func TestPairAndProxy(t *testing.T) {
	r := newRig(t, []string{"127.0.0.1"}, false)
	defer r.stop()
	ctx := context.Background()
	r.core.check(ctx, r.a)
	st := r.core.Status(r.a.ID)
	if !st.Online || !st.Paired || st.Hostname != "agent-host" {
		t.Fatalf("status after check: %+v", st)
	}
	if got := r.current().AgentFP; got != r.agent.FP() {
		t.Fatalf("pinned %s, agent has %s", got, r.agent.FP())
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/overview", nil)
	req.Header.Set("Cookie", "gate_session=secret")
	r.core.Proxy(rec, req, r.a.ID, "alice")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"user":"alice"`) {
		t.Fatalf("proxy: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	r.core.Proxy(rec, httptest.NewRequest(http.MethodGet, "/overview", nil), "nope", "alice")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown server: %d", rec.Code)
	}
}

func TestWrongTokenDoesNotPair(t *testing.T) {
	r := newRig(t, []string{"127.0.0.1"}, true)
	defer r.stop()
	err := r.core.Pair(context.Background(), r.a)
	if err == nil {
		t.Fatal("paired with an agent holding another secret")
	}
	if r.current().AgentFP != "" {
		t.Fatal("fingerprint pinned after a failed pairing")
	}
}

func TestPinnedFingerprintEnforced(t *testing.T) {
	r := newRig(t, []string{"127.0.0.1"}, false)
	defer r.stop()
	a := r.a
	a.AgentFP = strings.Repeat("0", 64)
	if _, err := r.core.get(context.Background(), a, "/agent/info"); err == nil || !strings.Contains(err.Error(), "different certificate") {
		t.Fatalf("wrong pin: %v", err)
	}
}

func TestAgentRefusesOthers(t *testing.T) {
	// Not on the allowlist: the connection is closed before TLS.
	r := newRig(t, []string{"203.0.113.7"}, false)
	defer r.stop()
	if err := r.core.Pair(context.Background(), r.a); err == nil {
		t.Fatal("paired from an address that is not allowed")
	}

	// Allowed address, but a client without the core's certificate.
	r2 := newRig(t, []string{"127.0.0.1"}, false)
	defer r2.stop()
	c := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	if resp, err := c.Get(baseURL(r2.a) + "/agent/info"); err == nil {
		resp.Body.Close()
		t.Fatal("agent answered a client without a certificate")
	}

	// Allowed address, a certificate, but not the core's.
	kp, _ := link.NewKeyPair("intruder")
	cert, _, _ := link.Load(kp)
	c = &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{
		InsecureSkipVerify: true, Certificates: []tls.Certificate{cert}}}}
	if resp, err := c.Get(baseURL(r2.a) + "/agent/info"); err == nil {
		resp.Body.Close()
		t.Fatal("agent answered a client with another certificate")
	}
}

func TestTokenCarriesCoreFP(t *testing.T) {
	r := newRig(t, []string{"127.0.0.1"}, false)
	defer r.stop()
	tok, _ := link.ParseToken(r.core.Token(r.a))
	if tok.CoreFP != r.core.CoreFP() {
		t.Fatal("token does not carry the core fingerprint")
	}
	if base64.RawURLEncoding.EncodeToString(tok.Secret) != r.a.Secret {
		t.Fatal("token does not carry the stored secret")
	}
}

func TestSetCertConcurrentPair(t *testing.T) {
	r := newRig(t, []string{"127.0.0.1"}, false)
	defer r.stop()
	kp := *r.cst.Snapshot().CoreTLS
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 20 {
			_ = r.core.SetCert(kp)
		}
	}()
	for range 20 {
		_ = r.core.Pair(context.Background(), r.a)
	}
	<-done
}
