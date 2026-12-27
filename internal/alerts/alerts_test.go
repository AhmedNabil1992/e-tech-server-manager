package alerts

import (
	"context"
	"net"
	"testing"
	"time"

	"servergate/internal/store"
)

// TestMailSTARTTLSTimeout verifies that non-465 SMTP respects timeouts/context
// instead of hanging indefinitely on an unresponsive server.
func TestMailSTARTTLSTimeout(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		time.Sleep(5 * time.Second)
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	var port int
	for _, c := range portStr {
		port = port*10 + int(c-'0')
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = mail(ctx, store.AlertSettings{
		SMTPHost: host,
		SMTPPort: port,
		SMTPFrom: "alerts@example.com",
		SMTPTo:   "ops@example.com",
	}, "test", "body")
	if err == nil {
		t.Fatal("expected timeout error from silent SMTP server")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("mail took too long to time out: %s", time.Since(start))
	}
}
