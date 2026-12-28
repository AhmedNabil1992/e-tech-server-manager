package deploy

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"servergate/internal/docker"
)

func dockerFrame(text string) []byte {
	hdr := make([]byte, 8+len(text))
	hdr[0] = 1 // stdout
	binary.BigEndian.PutUint32(hdr[4:8], uint32(len(text)))
	copy(hdr[8:], text)
	return hdr
}

// TestRunnerLogLinesCommitPastLine40 ensures the runner still captures the checked-out
// commit SHA when git fetch or submodule updates emit more than 40 lines before it,
// and ignores anything printed after the user's deploy command starts.
func TestRunnerLogLinesCommitPastLine40(t *testing.T) {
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
	var logs strings.Builder
	for i := 0; i < 60; i++ {
		logs.WriteString("Submodule 'mod' registered for path 'sub'\n")
	}
	logs.WriteString("==> Commit " + shaA + "\n")
	logs.WriteString("==> Running the deploy command\n")
	logs.WriteString("==> Commit " + shaB + "\n") // user command output must not override
	logs.WriteString("==> Deploy finished\n")

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/json"):
			_, _ = io.WriteString(w, `{"Id":"cid1","Name":"/mg-deploy-app-1","Config":{"Tty":false}}`)
		case strings.HasSuffix(r.URL.Path, "/logs"):
			_, _ = w.Write(dockerFrame(logs.String()))
		default:
			http.NotFound(w, r)
		}
	}))
	srv.Listener = ln
	srv.Start()
	t.Cleanup(srv.Close)

	r := NewRunner(docker.New(sock), "", nil)
	commit, tail := r.logLines(context.Background(), "cid1")
	if commit != shaA {
		t.Fatalf("commit = %q, want %q", commit, shaA)
	}
	if len(tail) == 0 || tail[len(tail)-1] != "==> Deploy finished" {
		t.Fatalf("tail = %q", tail)
	}
}

// TestPeaksPaused: peaks pause while a labelled deploy runs and for a short while
// after it, read from Docker's list of runners.
func TestPeaksPaused(t *testing.T) {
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
	var state string
	var finished time.Time
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			if !strings.Contains(r.URL.Query().Get("filters"), labelPause) && !strings.Contains(r.URL.Query().Get("filters"), docker.LabelDeploy) {
				t.Errorf("unfiltered list: %s", r.URL.RawQuery)
			}
			if state == "" {
				_, _ = io.WriteString(w, `[]`)
				return
			}
			fmt.Fprintf(w, `[{"Id":"cid1","State":%q,"Labels":{%q:"0123456789ab"}}]`, state, docker.LabelDeploy)
		case strings.HasSuffix(r.URL.Path, "/json"):
			fmt.Fprintf(w, `{"Id":"cid1","Name":"/mg-deploy-app-1","Config":{"Tty":false},"State":{"Status":"exited","FinishedAt":%q}}`,
				finished.Format(time.RFC3339Nano))
		case strings.HasSuffix(r.URL.Path, "/logs"):
		default:
			http.NotFound(w, r)
		}
	}))
	srv.Listener = ln
	srv.Start()
	t.Cleanup(srv.Close)

	for _, c := range []struct {
		name, state string
		ago         time.Duration
		want        bool
	}{
		{"no labelled deploy", "", 0, false},
		{"running", "running", 0, true},
		{"just finished", "exited", time.Second, true},
		{"finished long ago", "exited", time.Hour, false},
	} {
		state, finished = c.state, time.Now().Add(-c.ago)
		// A new runner each time: it caches finished runs.
		if got := NewRunner(docker.New(sock), "", nil).PeaksPaused(context.Background()); got != c.want {
			t.Errorf("%s: paused = %v", c.name, got)
		}
	}
}
