package docker

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type countingTransport struct{ calls int }

func (t *countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	t.calls++
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}"))}, nil
}

func TestReadOnlyTransport(t *testing.T) {
	up := &countingTransport{}
	r := readOnlyTransport{next: up}
	for _, method := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		req, _ := http.NewRequest(method, base+"/containers/test", nil)
		if _, err := r.RoundTrip(req); err == nil {
			t.Errorf("allowed %s", method)
		}
	}
	if up.calls != 0 {
		t.Fatal("mutating requests reached Docker")
	}
	for _, method := range []string{"GET", "HEAD"} {
		req, _ := http.NewRequest(method, base+"/version", nil)
		resp, err := r.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	if up.calls != 2 {
		t.Fatal("read requests did not reach Docker")
	}
}

func TestReadOnlyClientBlocksAllMutationPaths(t *testing.T) {
	c := NewReadOnly("/no-docker-socket")
	ctx := context.Background()
	for _, err := range []error{
		c.Action(ctx, "test", "stop"),
		c.PullImage(ctx, "demo:latest"),
		c.PutArchive(ctx, "test", "/", strings.NewReader("")),
		c.ForceRemove(ctx, "test"),
	} {
		if err == nil || !strings.Contains(err.Error(), "monitor-only") {
			t.Fatalf("expected rejection before dialing socket: %v", err)
		}
	}
}
