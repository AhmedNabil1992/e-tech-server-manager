package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"servergate/internal/deploy"
	"servergate/internal/fleet"
	"servergate/internal/store"
)

func TestAppEnvSecrets(t *testing.T) {
	a := &store.App{Auth: "none", Env: []store.AppEnv{
		{Name: "PUBLIC", Value: "1"},
		{Name: "TOKEN", Value: "s3cret", Secret: true},
		{Name: "OLD", Value: "gone", Secret: true},
	}, Targets: []store.AppTarget{{Server: fleet.LocalID, Env: []store.AppEnv{
		{Name: "TOKEN", Value: "local-s3cret", Secret: true},
		{Name: "ONLY_HERE", Value: "x"},
	}}}}
	s := &Server{apps: deploy.NewManager(context.Background(), nil, nil, nil)}
	v := s.appView(&store.State{}, *a)
	for _, e := range v.Env {
		if e.Name == "TOKEN" && (e.Value != "" || !e.Set) {
			t.Errorf("the view shows a secret, or not that it is set: %+v", e)
		}
		if e.Name == "PUBLIC" && e.Value != "1" {
			t.Errorf("the view hides a plain value: %+v", e)
		}
	}
	b, _ := json.Marshal(v)
	if strings.Contains(string(b), "s3cret") {
		t.Errorf("a secret reaches the panel: %s", b)
	}
	if len(v.Targets) != 1 || len(v.Targets[0].Env) != 2 || !v.Targets[0].Env[0].Set {
		t.Errorf("server variables missing from the view: %+v", v.Targets)
	}

	in := appInput{Auth: "none", Env: []envInput{
		{Name: "PUBLIC", Value: "2"},
		{Name: "TOKEN", Value: "", Secret: true}, // unchanged in the panel
		{Name: "OLD", Value: "", Secret: false},  // no longer secret: not revealed, cleared
		{Name: "NEW", Value: "fresh", Secret: true},
	}}
	in.Targets = append(in.Targets, struct {
		Server string     `json:"server"`
		Auto   bool       `json:"auto"`
		Env    []envInput `json:"env"`
	}{Server: fleet.LocalID, Env: []envInput{{Name: "TOKEN", Secret: true}, {Name: "EXTRA", Value: "y"}}})
	if err := in.apply(a); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"PUBLIC": "2", "TOKEN": "s3cret", "OLD": "", "NEW": "fresh"}
	if len(a.Env) != len(want) {
		t.Fatalf("env: %+v", a.Env)
	}
	for _, e := range a.Env {
		if e.Value != want[e.Name] {
			t.Errorf("%s = %q, want %q", e.Name, e.Value, want[e.Name])
		}
	}
	// The server keeps its own secret, not the app's, and ONLY_HERE was removed.
	got := deploy.EnvFor(a, fleet.LocalID)
	if s := fmtEnv(got); s != "PUBLIC=2 TOKEN=local-s3cret OLD= NEW=fresh EXTRA=y" {
		t.Errorf("deploy env on the server: %s", s)
	}
}

func fmtEnv(l []deploy.EnvVar) string {
	var p []string
	for _, e := range l {
		p = append(p, e.Name+"="+e.Value)
	}
	return strings.Join(p, " ")
}

func TestAppCopy(t *testing.T) {
	src := &store.App{ID: "src", Repo: "https://github.com/o/r.git", Auth: "token", Token: "tok", KeyPriv: "priv",
		Env: []store.AppEnv{{Name: "KEY", Value: "s3cret", Secret: true}},
		Targets: []store.AppTarget{{Server: fleet.LocalID, Deployed: "abc", Env: []store.AppEnv{{Name: "HERE", Value: "x", Secret: true}}}}}
	in := appInput{Name: "copy", Repo: src.Repo, Auth: "token", Env: []envInput{{Name: "KEY", Secret: true}}}
	in.Targets = append(in.Targets, struct {
		Server string     `json:"server"`
		Auto   bool       `json:"auto"`
		Env    []envInput `json:"env"`
	}{Server: fleet.LocalID, Env: []envInput{{Name: "HERE", Secret: true}}})
	a := &store.App{}
	seedCopy(a, src, in.Repo)
	if err := in.apply(a); err != nil {
		t.Fatal(err)
	}
	if a.Token != "tok" || a.Env[0].Value != "s3cret" || a.KeyPriv != "priv" {
		t.Errorf("secrets not copied: %+v", a)
	}
	if tg := a.Targets[0]; tg.Deployed != "" || tg.Env[0].Value != "x" {
		t.Errorf("target: %+v", tg)
	}
	// Another host: neither the token nor the key goes there.
	b := &store.App{}
	seedCopy(b, src, "https://gitlab.com/o/r.git")
	if b.Token != "" || b.KeyPriv != "" {
		t.Errorf("secrets sent to another host: %+v", b)
	}
}
