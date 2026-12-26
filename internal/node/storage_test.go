package node

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"servergate/internal/docker"
)

func TestScanFolders(t *testing.T) {
	root := t.TempDir()
	write := func(rel string, n int) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("var/log/syslog", 300_000)
	write("var/log/nginx/access.log", 200_000)
	write("var/cache/apt/x.deb", 100_000)
	write("var/lib/docker/overlay2/big", 900_000)
	write("home/me/backup.tar", 500_000)
	write("swapfile", 50_000)

	res, err := scanFolders(context.Background(), root, []string{"var/lib/docker"})
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]*folder{}
	for _, f := range res.Folders {
		by[f.Path] = f
	}
	v, h := by["/var"], by["/home"]
	if v == nil || h == nil || by["/swapfile"] == nil {
		t.Fatalf("folders: %+v", res.Folders)
	}
	// Block counts round up, so sizes are at least the bytes written.
	if v.Size < 600_000 || v.Size >= 900_000 {
		t.Errorf("/var = %d: docker's folder must be left out", v.Size)
	}
	if res.Folders[0].Path != "/var" {
		t.Errorf("largest first: got %s", res.Folders[0].Path)
	}
	if len(v.Children) == 0 || v.Children[0].Path != "/var/log" || v.Children[0].Size < 500_000 {
		t.Errorf("/var children: %+v", v.Children)
	}
	for _, c := range v.Children {
		if strings.HasPrefix(c.Path, "/var/lib") && c.Size > 0 {
			t.Errorf("%s counted %d", c.Path, c.Size)
		}
	}
	if len(res.Skipped) != 1 || res.Skipped[0] != "/var/lib/docker" {
		t.Errorf("skipped: %v", res.Skipped)
	}
}

// fakeDocker serves the Engine API calls a cleanup makes on a unix socket.
func fakeDocker(t *testing.T, df docker.DiskUsage) (*docker.Client, *[]string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "dk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("no unix sockets here: %v", err)
	}
	var mu sync.Mutex
	calls := []string{}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		switch {
		case r.URL.Path == "/system/df":
			_ = json.NewEncoder(w).Encode(df)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/volumes/"):
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/images/prune" || r.URL.Path == "/build/prune":
			_, _ = w.Write([]byte(`{"SpaceReclaimed":1000}`))
		default:
			http.NotFound(w, r)
		}
	}))
	srv.Listener = ln
	srv.Start()
	t.Cleanup(srv.Close)
	return docker.New(sock), &calls
}

func vol(name string, size, refs int64) docker.DFVolume {
	v := docker.DFVolume{Name: name}
	v.UsageData.Size, v.UsageData.RefCount = size, refs
	return v
}

// TestCleanupVolumes: only volumes the user picked, and that are still unused, go.
func TestCleanupVolumes(t *testing.T) {
	dc, calls := fakeDocker(t, docker.DiskUsage{Volumes: []docker.DFVolume{
		vol("orphan", 4000, 0), vol("db-data", 9000, 1), vol("other-orphan", 5000, 0),
	}})
	n := &Node{dc: dc}
	body := `{"images":true,"volumes":["orphan","db-data","gone"]}`
	r := httptest.NewRequest(http.MethodPost, "/docker/cleanup", strings.NewReader(body))
	w := httptest.NewRecorder()
	n.postCleanup(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var res struct {
		Reclaimed uint64
		Volumes   []string
		Errors    []string
	}
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	if len(res.Volumes) != 1 || res.Volumes[0] != "orphan" {
		t.Errorf("removed %v", res.Volumes)
	}
	if res.Reclaimed != 5000 {
		t.Errorf("reclaimed %d, want 4000 volume + 1000 images", res.Reclaimed)
	}
	if len(res.Errors) != 1 || !strings.Contains(res.Errors[0], "db-data") {
		t.Errorf("errors %v", res.Errors)
	}
	for _, c := range *calls {
		if strings.HasPrefix(c, "DELETE") && c != "DELETE /volumes/orphan" {
			t.Errorf("unexpected %s", c)
		}
	}
}

func TestCleanupRefusesDuringUpdate(t *testing.T) {
	n := &Node{}
	n.upd.state = updRestarting
	r := httptest.NewRequest(http.MethodPost, "/docker/cleanup", strings.NewReader(`{"images":true}`))
	w := httptest.NewRecorder()
	n.postCleanup(w, r)
	if w.Code != http.StatusConflict {
		t.Fatalf("got %d", w.Code)
	}
	r = httptest.NewRequest(http.MethodPost, "/docker/cleanup", strings.NewReader(`{"volumes":["../x"]}`))
	w = httptest.NewRecorder()
	n.postCleanup(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("bad name: got %d", w.Code)
	}
}
