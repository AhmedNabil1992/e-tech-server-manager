package node

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"servergate/internal/config"
)

func TestMonitorOnlyPolicy(t *testing.T) {
	handler := monitorOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/overview", 204},
		{"HEAD", "/metrics/host", 204},
		{"GET", "/containers/abc/logs", 204},
		{"GET", "/docker/storage", 204},
		{"PUT", "/alerts/settings", 204},
		{"POST", "/containers/abc/restart", 403},
		{"DELETE", "/containers/abc", 403},
		{"POST", "/docker/prune", 403},
		{"POST", "/docker/cleanup", 403},
		{"POST", "/deploys", 403},
		{"PUT", "/backup", 403},
		{"POST", "/update", 403},
		{"PUT", "/domains/id", 403},
		{"GET", "/compose/web", 403},
		{"GET", "/pm2", 403},
		{"GET", "/nginx/status", 403},
		{"GET", "/nginx/config", 403},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.want {
			t.Errorf("%s %s: %d want %d", tc.method, tc.path, w.Code, tc.want)
		}
	}
}
func TestNodeMonitorOnlyCannotReachHandlers(t *testing.T) {
	n := &Node{cfg: &config.Config{MonitorOnly: true}}
	for _, route := range []string{"/containers/abc/restart", "/update", "/nginx/reload", "/deploys"} {
		w := httptest.NewRecorder()
		n.Handler().ServeHTTP(w, httptest.NewRequest("POST", route, nil))
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s: %d", route, w.Code)
		}
	}
}

func TestPanelUpdateManualByDefault(t *testing.T) {
	n := &Node{cfg: &config.Config{}}
	for _, body := range []string{"{\"action\":\"check\"}", "{\"action\":\"apply\"}"} {
		w := httptest.NewRecorder()
		n.Handler().ServeHTTP(w, httptest.NewRequest("POST", "/update", strings.NewReader(body)))
		if w.Code != http.StatusForbidden {
			t.Fatalf("panel update allowed: %d", w.Code)
		}
	}
}

func TestNativeRoutesFailClosed(t *testing.T) {
	n := &Node{cfg: &config.Config{Native: true, NativeAgent: true, MonitorOnly: true}}
	for _, tc := range []struct{ method, path string }{
		{"GET", "/containers"}, {"GET", "/docker/storage"}, {"GET", "/nginx/config"},
		{"GET", "/metrics/memory"}, {"GET", "/pm2"}, {"GET", "/disk/folders"},
		{"POST", "/containers/id/restart"}, {"POST", "/alerts/test"}, {"POST", "/deploys"},
		{"POST", "/update"}, {"PUT", "/domains/id"}, {"DELETE", "/metrics/peaks"},
	} {
		rec := httptest.NewRecorder()
		n.Handler().ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code < 400 || rec.Code >= 500 {
			t.Fatalf("%s %s: got %d", tc.method, tc.path, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	n.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/update", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "\"manualOnly\":true") {
		t.Fatalf("manual update: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	n.Handler().ServeHTTP(rec, httptest.NewRequest("PUT", "/backup", strings.NewReader("{\"domains\":[{}]}")))
	if rec.Code != 400 {
		t.Fatalf("legacy domain restore: %d", rec.Code)
	}
}
