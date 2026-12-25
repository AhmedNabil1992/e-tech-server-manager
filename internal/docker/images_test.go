package docker

import "testing"

func TestHasTag(t *testing.T) {
	for ref, want := range map[string]bool{
		"ghcr.io/magdyelsayyad/mg-server-gate:latest":     true,
		"ghcr.io/magdyelsayyad/mg-server-gate":            false,
		"localhost:5000/mg-server-gate":                   false,
		"localhost:5000/mg-server-gate:sha-1a2b3c4":       true,
		"mg-server-gate:local":                            true,
		"nginx":                                           false,
		"ghcr.io/x/y@sha256:0123456789abcdef0123456789ab": true,
	} {
		if got := HasTag(ref); got != want {
			t.Errorf("HasTag(%q) = %v, want %v", ref, got, want)
		}
	}
}

func TestRepo(t *testing.T) {
	for ref, want := range map[string]string{
		"ghcr.io/x/mg-server-gate:latest":      "ghcr.io/x/mg-server-gate",
		"localhost:5000/mg-server-gate":        "localhost:5000/mg-server-gate",
		"localhost:5000/mg-server-gate:sha-1a": "localhost:5000/mg-server-gate",
		"ghcr.io/x/y@sha256:0123":              "ghcr.io/x/y",
		"nginx":                                "nginx",
	} {
		if got := Repo(ref); got != want {
			t.Errorf("Repo(%q) = %q, want %q", ref, got, want)
		}
	}
}

func TestRefPath(t *testing.T) {
	if got := refPath("ghcr.io/x/mg-server-gate:latest"); got != "ghcr.io/x/mg-server-gate:latest" {
		t.Errorf("got %q", got)
	}
}
