package fleet

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"servergate/internal/agent"
	"servergate/internal/alerts"
	"servergate/internal/link"
	"servergate/internal/store"
)

type sent struct {
	mu  sync.Mutex
	got []string // "host|state|message"
}

func (s *sent) add(host string, e alerts.Event) {
	s.mu.Lock()
	s.got = append(s.got, host+"|"+e.State+"|"+e.Message)
	s.mu.Unlock()
}

func (s *sent) wait(t *testing.T, n int) []string {
	t.Helper()
	for range 100 {
		s.mu.Lock()
		if len(s.got) >= n {
			out := s.got
			s.got = nil
			s.mu.Unlock()
			return out
		}
		s.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t.Fatalf("wanted %d notifications, got %v", n, s.got)
	return nil
}

// trackingListener remembers the connections it accepted so a test can cut them.
type trackingListener struct {
	net.Listener
	mu    sync.Mutex
	conns []net.Conn
}

func (l *trackingListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.mu.Lock()
		l.conns = append(l.conns, c)
		l.mu.Unlock()
	}
	return c, err
}

func (l *trackingListener) closeConns() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, c := range l.conns {
		c.Close()
	}
}

func TestCoreRelaysAgentAlerts(t *testing.T) {
	dir := t.TempDir()
	cst, _ := store.Open(filepath.Join(dir, "core.json"))
	if err := cst.Update(func(s *store.State) error {
		s.Alerts = store.DefaultAlerts()
		s.Alerts.CPUPct, s.Alerts.ForMinutes, s.Alerts.WebhookURL = 70, 2, "https://hooks.example/x"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	core, _ := New(cst, "test")
	out := &sent{}
	core.relay.notify = func(_ context.Context, a store.AlertSettings, host string, e alerts.Event) error {
		if a.WebhookURL == "" {
			t.Error("notified without the core's channels")
		}
		out.add(host, e)
		return nil
	}
	now := time.Now()
	core.relay.now = func() time.Time { return now }

	raw, _ := net.Listen("tcp", "127.0.0.1:0")
	ln := &trackingListener{Listener: raw}
	a := store.Agent{ID: "srv1", Name: "web-1", Address: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, Secret: NewSecret()}
	_ = cst.Update(func(s *store.State) error { s.Servers = append(s.Servers, a); return nil })
	tok, _ := link.ParseToken(core.Token(a))
	ast, _ := store.Open(filepath.Join(dir, "agent.json"))
	allow, _ := agent.NewAllowlist([]string{"127.0.0.1"})

	var mu sync.Mutex
	firing := `[{"key":"host.cpu","since":"2026-01-01T00:00:00Z","message":"CPU averaged 95%"}]`
	var pushed store.AlertSettings
	pushes := 0
	api := http.NewServeMux()
	api.HandleFunc("GET /overview", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		io.WriteString(w, `{"host":{"hostname":"h"},"gate":{"version":"test"},"alerts":`+firing+`}`)
	})
	api.HandleFunc("PUT /alerts/settings", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		pushes++
		_ = json.NewDecoder(r.Body).Decode(&pushed)
		io.WriteString(w, `{"ok":true}`)
	})
	as := &agent.Server{Token: tok, Allow: allow, Node: api, Version: "test", Hostname: func() string { return "h" }}
	if err := as.LoadCert(ast); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go as.Serve(ctx, ln)

	core.pollAll(context.Background())
	mu.Lock()
	if pushes != 1 || pushed.CPUPct != 70 || pushed.ForMinutes != 2 || pushed.WebhookURL != "" {
		t.Fatalf("pushed %d times: %+v", pushes, pushed)
	}
	mu.Unlock()
	if got := out.wait(t, 1); got[0] != "web-1|firing|CPU averaged 95%" {
		t.Fatalf("first poll sent %v", got)
	}

	// Nothing new: nothing sent, thresholds not pushed again.
	core.pollAll(context.Background())
	time.Sleep(50 * time.Millisecond)
	if len(out.got) != 0 || pushes != 1 {
		t.Fatalf("unchanged poll: sent %v, pushes %d", out.got, pushes)
	}

	// The core's thresholds change: pushed on the next poll.
	_ = cst.Update(func(s *store.State) error { s.Alerts.MemPct = 50; return nil })
	mu.Lock()
	firing = `[]`
	mu.Unlock()
	core.pollAll(context.Background())
	if got := out.wait(t, 1); got[0] != "web-1|resolved|Resolved: CPU averaged 95%" {
		t.Fatalf("resolve sent %v", got)
	}
	if pushes != 2 || pushed.MemPct != 50 {
		t.Fatalf("new thresholds not pushed: %d %+v", pushes, pushed)
	}

	// Simulate an agent reset (new self-signed certificate): the core re-pairs and
	// must push alert thresholds again to the fresh agent.
	freshStore, _ := store.Open(filepath.Join(dir, "agent-fresh.json"))
	if err := as.LoadCert(freshStore); err != nil {
		t.Fatal(err)
	}
	cancel()
	ln.Close()
	ln.closeConns()
	raw2, _ := net.Listen("tcp", "127.0.0.1:0")
	ln = &trackingListener{Listener: raw2}
	_ = cst.Update(func(s *store.State) error {
		s.Server(a.ID).Port = ln.Addr().(*net.TCPAddr).Port
		return nil
	})
	ctx, cancel = context.WithCancel(context.Background())
	go as.Serve(ctx, ln)
	core.pollAll(context.Background())
	mu.Lock()
	gotPushes := pushes
	mu.Unlock()
	if gotPushes != 3 {
		t.Fatalf("thresholds not re-pushed after agent re-pair: pushes=%d, want 3", gotPushes)
	}

	// The agent stops answering: an alert once it has been down for ForMinutes.
	// cancel only starts the agent's shutdown in the background; until it closes the
	// idle keep-alive connection the core could reuse it and still see the agent
	// online. Close everything now so the very next poll finds it down.
	cancel()
	ln.Close()
	ln.closeConns()
	core.pollAll(context.Background())
	if st := core.Status(a.ID); st.Online {
		t.Fatalf("agent still online after it stopped: %+v", st)
	}
	now = now.Add(time.Minute)
	core.pollAll(context.Background())
	time.Sleep(50 * time.Millisecond)
	if len(out.got) != 0 {
		t.Fatalf("down alert too early: %v", out.got)
	}
	now = now.Add(2 * time.Minute)
	core.pollAll(context.Background())
	if got := out.wait(t, 1); !strings.HasPrefix(got[0], "web-1|firing|web-1 has not answered for 3m0s") {
		t.Fatalf("down alert: %v", got)
	}
}
