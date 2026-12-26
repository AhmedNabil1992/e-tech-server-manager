package fleet

import (
	"net/http"
	"testing"
)

// TestCleanAgentResponse: a compromised agent's answer is served from the core's
// origin, so it must not be able to run there or touch the core's cookies.
func TestCleanAgentResponse(t *testing.T) {
	for _, c := range []struct {
		ct, want string
		download bool
	}{
		{"application/json", "application/json", false},
		{"text/plain; charset=utf-8", "text/plain; charset=utf-8", false},
		{"text/html", "application/octet-stream", true},
		{"application/javascript", "application/octet-stream", true},
		{"image/svg+xml", "application/octet-stream", true},
		{"", "application/octet-stream", true},
	} {
		resp := &http.Response{Header: http.Header{}}
		if c.ct != "" {
			resp.Header.Set("Content-Type", c.ct)
		}
		resp.Header.Set("Set-Cookie", "gate_session=evil; Path=/")
		resp.Header.Set("Access-Control-Allow-Origin", "https://evil.example")
		resp.Header.Set("Access-Control-Allow-Credentials", "true")
		resp.Header.Set("Content-Security-Policy", "script-src *")
		resp.Header.Set("Refresh", "0; url=https://evil.example")
		resp.Header.Set("X-Accel-Buffering", "no")
		if err := cleanAgentResponse(resp); err != nil {
			t.Fatal(err)
		}
		h := resp.Header
		if got := h.Get("Content-Type"); got != c.want {
			t.Errorf("%q: content type %q", c.ct, got)
		}
		if (h.Get("Content-Disposition") == "attachment") != c.download {
			t.Errorf("%q: disposition %q", c.ct, h.Get("Content-Disposition"))
		}
		for _, k := range []string{"Set-Cookie", "Access-Control-Allow-Origin", "Access-Control-Allow-Credentials",
			"Content-Security-Policy", "Refresh"} {
			if h.Get(k) != "" {
				t.Errorf("%q: %s passed through", c.ct, k)
			}
		}
		if h.Get("X-Accel-Buffering") != "no" || h.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%q: headers %v", c.ct, h)
		}
	}
}

func TestCheckAddressZone(t *testing.T) {
	if _, err := CheckAddress("fe80::1%eth0", 7443); err == nil {
		t.Fatal("an address with a zone was accepted")
	}
	if a, err := CheckAddress("[2001:db8::1]", 7443); err != nil || a != "2001:db8::1" {
		t.Fatalf("%q %v", a, err)
	}
}
