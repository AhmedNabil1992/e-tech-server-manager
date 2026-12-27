package deploy

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
