package node

import (
	"strings"
	"testing"

	"servergate/internal/store"
)

// TestAddressZone: an IPv6 zone may hold any character, so it could carry nginx
// directives into the vhost.
func TestAddressZone(t *testing.T) {
	for _, host := range []string{
		"fe80::1%eth0",
		"fe80::1%x; } server { listen 8080; location / { alias /etc/nginx/gate-certs/; autoindex on; } #",
		"fe80::1%a\nb",
	} {
		in := domainInput{Names: []string{"app.example.com"}, TargetKind: "address", TargetHost: host, TargetPort: 80}
		if err := in.normalise(&store.Domain{}); err == nil {
			t.Errorf("%q: accepted", host)
		}
	}
	for _, host := range []string{"10.0.0.5", "fd00::5", "db", "db.internal.lan"} {
		in := domainInput{Names: []string{"app.example.com"}, TargetKind: "address", TargetHost: host, TargetPort: 80}
		if err := in.normalise(&store.Domain{}); err != nil {
			t.Errorf("%q: %v", host, err)
		}
	}
}

func TestCheckExtra(t *testing.T) {
	ok := []string{
		"",
		"proxy_read_timeout 300s;",
		"add_header X-Frame-Options DENY;\nproxy_buffering off;",
		"if ($request_method = POST) { return 405; }",
		"location /api { proxy_pass http://api:8080; }",
		`add_header X-Note "a } in quotes";`,
		`add_header X-Note 'single } quoted';`,
		`add_header X-Note "escaped \" quote }";`,
		"# a comment with a } in it\nproxy_buffering off;",
		`set $x "${host}-x";`,
		"set $y ${host};",
		`return 200 a}b;`, // inside a word "}" is ordinary
		"location ~ \"^/a{2}$\" { return 404; }",
	}
	for _, s := range ok {
		if err := checkExtra(s); err != nil {
			t.Errorf("%q: %v", s, err)
		}
	}
	bad := []string{
		"}",
		"} } server { listen 8081; location / { root /etc/nginx/gate-certs; autoindex on;",
		"return 200; }\n}\nserver { listen 8081; location / {",
		"location / {",
		`add_header X "open`,                      // would swallow the lines after it
		`add_header X 'open`,                      //
		"return 200 a#  }",                        // "#" inside a word is no comment
		"return 200 a\" } \"",                     // nor is a quote inside a word
		"proxy_buffering off; # ok\n}",            // a comment ends at the line
		`add_header X "a\\" } "`,                  // an escaped backslash ends the quote
		`add_header X "a"} server {`,              // nothing may follow a quote directly
		"if ($x) { return 403; } }",               //
		"location /a { location /b { } } } x {", //
	}
	for _, s := range bad {
		if err := checkExtra(s); err == nil {
			t.Errorf("%q: accepted", s)
		}
	}
	// Through the form as well as a restored backup.
	in := domainInput{Names: []string{"app.example.com"}, TargetKind: "host", TargetPort: 80, Extra: "}\nserver {"}
	if err := in.normalise(&store.Domain{}); err == nil || !strings.Contains(err.Error(), "extra") {
		t.Fatalf("form: %v", err)
	}
	if _, err := restoredDomains([]store.Domain{{ID: "d1", Names: []string{"app.example.com"}, TargetKind: "host",
		TargetPort: 80, Extra: "} } server { listen 8081; location / {"}}); err == nil {
		t.Fatal("a restored backup escaped its location")
	}
}
