package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"servergate/internal/auth"
	"servergate/internal/config"
	"servergate/internal/fleet"
	"servergate/internal/store"
)

func TestBackupRestore(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := auth.HashPassword("test-password-123")
	_ = st.Update(func(s *store.State) error {
		s.Users = []store.User{{Name: "admin", PassHash: hash}}
		s.Servers = []store.Agent{{ID: "abc123", Name: "web-2", Address: "203.0.113.9", Port: 7443, Secret: "x", Created: time.Now()}}
		s.Apps = []store.App{{ID: "app1", Name: "site", Targets: []store.AppTarget{
			{Server: "local", Last: &store.AppRunRef{ID: "r1", State: "running"}},
			{Server: "gone", Auto: true},
		}}}
		s.Alerts.WebhookURL = "https://hooks.example/1"
		return nil
	})
	fl, err := fleet.New(st, "test")
	if err != nil {
		t.Fatal(err)
	}
	var pushed string
	nodeAPI := http.NewServeMux()
	nodeAPI.HandleFunc("GET /overview", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{}`) })
	nodeAPI.HandleFunc("GET /backup", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"domains":[{"id":"d1","names":["a.example.com"],"targetKind":"host","targetPort":3000}]}`)
	})
	nodeAPI.HandleFunc("PUT /backup", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		pushed = string(b)
		io.WriteString(w, `{"ok":true,"domains":1,"disabled":[]}`)
	})
	s := New(context.Background(), Deps{Config: &config.Config{}, Store: st, Node: nodeAPI, Fleet: fl,
		ACME: func(w http.ResponseWriter, r *http.Request) {}, Static: fstest.MapFS{"index.html": {Data: []byte("ui")}}, Version: "test"})
	h := s.Handler()
	c := login(t, h)

	rec := do(h, c, http.MethodGet, "/api/backup", "")
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("backup: %d %s", rec.Code, rec.Body)
	}
	file := rec.Body.String()
	var bf backupFile
	if err := json.Unmarshal([]byte(file), &bf); err != nil {
		t.Fatal(err)
	}
	if bf.Kind != backupKind || len(bf.Core.Servers) != 1 || bf.Core.CoreTLS == nil || len(bf.Servers["local"].Domains) != 1 {
		t.Fatalf("backup content: %+v", bf)
	}
	if _, ok := bf.Missing["abc123"]; !ok { // the agent is not linked
		t.Fatalf("unlinked agent should be listed as missing: %+v", bf.Missing)
	}
	if strings.Contains(file, "passHash") {
		t.Fatal("backup must not carry password hashes")
	}

	// Lose everything, then restore.
	oldFP := fl.CoreFP()
	_ = st.Update(func(s *store.State) error {
		s.Servers, s.Apps, s.Alerts.WebhookURL = nil, nil, ""
		s.CoreTLS = nil
		return nil
	})
	rec = do(h, c, http.MethodPost, "/api/restore", file)
	if rec.Code != 200 {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body)
	}
	snap := st.Snapshot()
	if len(snap.Servers) != 1 || snap.Servers[0].ID != "abc123" || snap.Alerts.WebhookURL != "https://hooks.example/1" {
		t.Fatalf("restored state: %+v", snap)
	}
	if len(snap.Apps) != 1 || len(snap.Apps[0].Targets) != 1 || snap.Apps[0].Targets[0].Last.State != "failed" {
		t.Fatalf("restored apps: %+v", snap.Apps)
	}
	if snap.User("admin") == nil {
		t.Fatal("restore must keep the sign-in")
	}
	if fl.CoreFP() != oldFP {
		t.Fatal("core certificate not restored")
	}
	if !strings.Contains(pushed, "a.example.com") {
		t.Fatalf("local domains not pushed: %s", pushed)
	}

	// Refusals change nothing.
	if rec := do(h, c, http.MethodPost, "/api/restore", `{"kind":"other"}`); rec.Code != 400 {
		t.Fatalf("wrong kind: %d", rec.Code)
	}
	locked := strings.Replace(file, `"allowedIPs": []`, `"allowedIPs": ["198.51.100.1"]`, 1)
	if rec := do(h, c, http.MethodPost, "/api/restore", locked); rec.Code != 400 || !strings.Contains(rec.Body.String(), "lock you out") {
		t.Fatalf("lockout: %d %s", rec.Code, rec.Body)
	}
}
