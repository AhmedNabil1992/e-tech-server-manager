package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"servergate/internal/auth"
	"servergate/internal/config"
	"servergate/internal/fleet"
	"servergate/internal/store"
)

func newTestServer(t *testing.T) (http.Handler, *Server) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := auth.HashPassword("test-password-123")
	_ = st.Update(func(s *store.State) error { s.Users = []store.User{{Name: "admin", PassHash: hash}}; return nil })
	fl, err := fleet.New(st, "test")
	if err != nil {
		t.Fatal(err)
	}
	nodeAPI := http.NewServeMux()
	nodeAPI.HandleFunc("GET /overview", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"host":{"hostname":"core-host"},"user":"`+r.Header.Get("X-Gate-User")+`"}`)
	})
	nodeAPI.HandleFunc("POST /containers/{id}/{action}", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"id":"`+r.PathValue("id")+`","action":"`+r.PathValue("action")+`"}`)
	})
	s := New(context.Background(), Deps{Config: &config.Config{}, Store: st, Node: nodeAPI, Fleet: fl,
		ACME: func(w http.ResponseWriter, r *http.Request) {}, Static: fstest.MapFS{"index.html": {Data: []byte("ui")}}, Version: "test"})
	return s.Handler(), s
}

func login(t *testing.T, h http.Handler) *http.Cookie {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"username":"admin","password":"test-password-123"}`))
	req.Header.Set("X-Gate", "1")
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	return rec.Result().Cookies()[0]
}

func do(h http.Handler, c *http.Cookie, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:1234"
	if c != nil {
		req.AddCookie(c)
	}
	if method != http.MethodGet {
		req.Header.Set("X-Gate", "1")
	}
	req.Header.Set("X-Gate-User", "forged")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestNodeRoutes(t *testing.T) {
	h, _ := newTestServer(t)
	if r := do(h, nil, "GET", "/api/s/local/overview", ""); r.Code != http.StatusUnauthorized {
		t.Fatalf("no session: %d", r.Code)
	}
	c := login(t, h)
	r := do(h, c, "GET", "/api/s/local/overview", "")
	if r.Code != 200 || !strings.Contains(r.Body.String(), `"user":"admin"`) {
		t.Fatalf("local overview: %d %s", r.Code, r.Body)
	}
	r = do(h, c, "POST", "/api/s/local/containers/web/restart", "{}")
	if r.Code != 200 || !strings.Contains(r.Body.String(), `"action":"restart"`) {
		t.Fatalf("local action: %d %s", r.Code, r.Body)
	}
	if r := do(h, c, "GET", "/api/s/nope/overview", ""); r.Code != http.StatusNotFound {
		t.Fatalf("unknown server: %d", r.Code)
	}
}

func TestServersAPI(t *testing.T) {
	h, s := newTestServer(t)
	c := login(t, h)
	r := do(h, c, "POST", "/api/servers", `{"name":"web-2","address":"203.0.113.20","port":443}`)
	if r.Code != http.StatusBadRequest {
		t.Fatalf("port 443 accepted: %d", r.Code)
	}
	r = do(h, c, "POST", "/api/servers", `{"name":"web-2","address":"203.0.113.20","port":7443}`)
	if r.Code != http.StatusCreated || !strings.Contains(r.Body.String(), "sga1.") || !strings.Contains(r.Body.String(), "-port 7443") {
		t.Fatalf("add: %d %s", r.Code, r.Body)
	}
	snap := s.st.Snapshot()
	if len(snap.Servers) != 1 {
		t.Fatal("server not stored")
	}
	id := snap.Servers[0].ID
	if r := do(h, c, "GET", "/api/servers", ""); r.Code != 200 || !strings.Contains(r.Body.String(), `"web-2"`) {
		t.Fatalf("list: %d %s", r.Code, r.Body)
	}
	// Not linked yet: node calls say so instead of hanging.
	if r := do(h, c, "GET", "/api/s/"+id+"/overview", ""); r.Code != http.StatusServiceUnavailable {
		t.Fatalf("unlinked agent: %d %s", r.Code, r.Body)
	}
	// An agent's alert settings come from the core.
	if r := do(h, c, "PUT", "/api/s/"+id+"/alerts/settings", `{"cpuPct":50}`); r.Code != http.StatusConflict {
		t.Fatalf("agent alert settings: %d %s", r.Code, r.Body)
	}
	// Editing a server rejects a duplicate address:port of another server, while keeping its own.
	r = do(h, c, "POST", "/api/servers", `{"name":"web-3","address":"203.0.113.21","port":7443}`)
	if r.Code != http.StatusCreated {
		t.Fatalf("add second server: %d %s", r.Code, r.Body)
	}
	id2 := s.st.Snapshot().Servers[1].ID
	if r := do(h, c, "PUT", "/api/servers/"+id2, `{"name":"web-3","address":"203.0.113.20","port":7443}`); r.Code != http.StatusBadRequest {
		t.Fatalf("duplicate address:port on PUT accepted: %d %s", r.Code, r.Body)
	}
	if r := do(h, c, "PUT", "/api/servers/"+id2, `{"name":"web-3-renamed","address":"203.0.113.21","port":7443}`); r.Code != http.StatusOK {
		t.Fatalf("rename with same address:port failed: %d %s", r.Code, r.Body)
	}
	_ = do(h, c, "DELETE", "/api/servers/"+id2, "")
	if r := do(h, c, "DELETE", "/api/servers/"+id, ""); r.Code != 200 {
		t.Fatalf("delete: %d", r.Code)
	}
	if r := do(h, c, "GET", "/api/s/"+id+"/overview", ""); r.Code != http.StatusNotFound {
		t.Fatalf("removed server still routed: %d", r.Code)
	}
}
