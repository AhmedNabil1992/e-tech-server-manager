package selfupdate

import (
	"encoding/json"
	"reflect"
	"testing"
)

func decode(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestBuildConfig(t *testing.T) {
	const oldID = "3f2a9c1b7d4e5f60718293a4b5c6d7e8f9a0b1c2d3e4f5a6b7c8d9e0f1a2b3c4"
	cur := decode(t, `{
		"Hostname": "3f2a9c1b7d4e",
		"Image": "ghcr.io/x/mg-server-gate:latest",
		"Env": ["GATE_ADMIN_USER=admin", "PATH=/usr/bin", "GOMEMLIMIT=48MiB"],
		"Entrypoint": ["/mg-gate"],
		"Cmd": null,
		"Healthcheck": {"Test": ["CMD", "/mg-gate", "healthcheck"]},
		"ExposedPorts": {"7070/tcp": {}},
		"Labels": {"com.docker.compose.service": "gate", "org.opencontainers.image.version": "sha-1111111"}
	}`)
	oldImage := decode(t, `{
		"Env": ["PATH=/usr/bin", "GOMEMLIMIT=48MiB"],
		"Entrypoint": ["/mg-gate"],
		"Healthcheck": {"Test": ["CMD", "/mg-gate", "healthcheck"]},
		"ExposedPorts": {"7070/tcp": {}},
		"Labels": {"org.opencontainers.image.version": "sha-1111111"}
	}`)
	got := BuildConfig(cur, oldImage, "ghcr.io/x/mg-server-gate:latest", oldID)

	if _, ok := got["Hostname"]; ok {
		t.Error("the old container's ID hostname was kept")
	}
	for _, k := range []string{"Entrypoint", "Cmd", "Healthcheck", "ExposedPorts"} {
		if _, ok := got[k]; ok {
			t.Errorf("%s came from the old image and should be left to the new one", k)
		}
	}
	if want := []any{"GATE_ADMIN_USER=admin"}; !reflect.DeepEqual(got["Env"], want) {
		t.Errorf("Env = %v, want %v", got["Env"], want)
	}
	if want := map[string]any{"com.docker.compose.service": "gate"}; !reflect.DeepEqual(got["Labels"], want) {
		t.Errorf("Labels = %v, want %v", got["Labels"], want)
	}
	if cur["Hostname"] != "3f2a9c1b7d4e" {
		t.Error("BuildConfig changed its input")
	}
}

func TestBuildConfigKeepsOverrides(t *testing.T) {
	cur := decode(t, `{"Hostname": "web", "Cmd": ["serve", "--fast"], "Env": ["GOMEMLIMIT=96MiB"]}`)
	oldImage := decode(t, `{"Cmd": null, "Env": ["GOMEMLIMIT=48MiB"]}`)
	got := BuildConfig(cur, oldImage, "img:2", "abcdef")
	if got["Hostname"] != "web" {
		t.Error("a hostname set on purpose was dropped")
	}
	if !reflect.DeepEqual(got["Cmd"], []any{"serve", "--fast"}) {
		t.Errorf("Cmd override lost: %v", got["Cmd"])
	}
	if !reflect.DeepEqual(got["Env"], []any{"GOMEMLIMIT=96MiB"}) {
		t.Errorf("Env override lost: %v", got["Env"])
	}
	if got["Image"] != "img:2" {
		t.Errorf("Image = %v", got["Image"])
	}
}

func TestBuildConfigWithoutOldImage(t *testing.T) {
	cur := decode(t, `{"Entrypoint": ["/mg-agent"], "Env": ["A=1"],
		"Labels": {"com.docker.compose.service": "agent", "org.opencontainers.image.version": "sha-0000000"}}`)
	got := BuildConfig(cur, nil, "img", "abc")
	if _, ok := got["Entrypoint"]; ok {
		t.Error("without the old image, the entrypoint must be left to the new image")
	}
	if !reflect.DeepEqual(got["Env"], []any{"A=1"}) {
		t.Errorf("the environment was dropped: %v", got["Env"])
	}
	if want := map[string]any{"com.docker.compose.service": "agent"}; !reflect.DeepEqual(got["Labels"], want) {
		t.Errorf("Labels = %v, want %v: a stale image label would hide the new version", got["Labels"], want)
	}
}

func TestEndpointConfig(t *testing.T) {
	ep := endpoint{Aliases: []string{"mg-server-gate", "gate", "3f2a9c1b7d4e"}}
	got := endpointConfig("mg-server-gate", ep, "3f2a9c1b7d4e5f60")
	if want := []string{"mg-server-gate", "gate"}; !reflect.DeepEqual(got["Aliases"], want) {
		t.Errorf("Aliases = %v, want %v", got["Aliases"], want)
	}
	if got := endpointConfig("bridge", ep, "x"); len(got) != 0 {
		t.Errorf("the default bridge got settings: %v", got)
	}
}

func TestStripLogTime(t *testing.T) {
	if got := stripLogTime("2026/12/25 10:00:01 updated mg-server-gate to x:latest"); got != "updated mg-server-gate to x:latest" {
		t.Errorf("got %q", got)
	}
	if got := stripLogTime("plain line"); got != "plain line" {
		t.Errorf("got %q", got)
	}
}
