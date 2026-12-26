package cloudflare

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuiltin(t *testing.T) {
	b := Builtin()
	if len(b) != len(builtin) {
		t.Fatal("builtin list did not parse")
	}
	for _, p := range b {
		if _, err := Parse(p.String(), map[bool]int{true: 4, false: 6}[p.Addr().Is4()]); err != nil {
			t.Fatalf("builtin %s refused by Parse: %v", p, err)
		}
	}
}

func TestParse(t *testing.T) {
	good := []struct {
		body string
		v, n int
	}{
		{"173.245.48.0/20\n103.21.244.0/22\n", 4, 2},
		{"  2400:cb00::/32\r\n\r\n2a06:98c0::/29", 6, 2},
	}
	for _, c := range good {
		got, err := Parse(c.body, c.v)
		if err != nil || len(got) != c.n {
			t.Errorf("%q: %v %v", c.body, got, err)
		}
	}
	bad := []struct {
		body string
		v    int
	}{
		{"", 4},
		{"<html>error</html>", 4},
		{"0.0.0.0/0", 4},      // everything
		{"10.0.0.0/8", 4},     // too wide
		{"2400:cb00::/32", 4}, // wrong family
		{"173.245.48.0/20", 6},
		{"::/0", 6},
		{"::ffff:1.2.3.0/120", 6},
		{"1.2.3.4", 4}, // not a range
		{strings.Repeat("1.2.3.0/24\n", maxRanges+1), 4},
	}
	for _, c := range bad {
		if got, err := Parse(c.body, c.v); err == nil {
			t.Errorf("%q accepted: %v", c.body, got)
		}
	}
}

func TestFetch(t *testing.T) {
	v6 := "2400:cb00::/32\n"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ips-v4":
			w.Write([]byte("173.245.48.0/20\n"))
		case "/ips-v6":
			w.Write([]byte(v6))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	old := Source
	Source = srv.URL
	defer func() { Source = old }()

	got, err := Fetch(context.Background(), srv.Client())
	if err != nil || len(got) != 2 || got[0].String() != "173.245.48.0/20" || got[1].String() != "2400:cb00::/32" {
		t.Fatalf("fetch: %v %v", got, err)
	}
	// One bad list fails the whole fetch, so the caller keeps its list.
	v6 = "::/0\n"
	if got, err := Fetch(context.Background(), srv.Client()); err == nil {
		t.Fatalf("bad v6 accepted: %v", got)
	}
	v6 = strings.Repeat("a", maxBody+10)
	if _, err := Fetch(context.Background(), srv.Client()); err == nil {
		t.Fatal("oversized answer accepted")
	}
}
