package node

import (
	"testing"

	"servergate/internal/store"
)

func TestRestoredDomains(t *testing.T) {
	ok := store.Domain{ID: "d1", Names: []string{"A.Example.com."}, TargetKind: "host", TargetPort: 80, Enabled: true}
	got, err := restoredDomains([]store.Domain{ok, {ID: "-bad id", Names: []string{"b.example.com"}, TargetKind: "address", TargetHost: "10.0.0.2", TargetPort: 8080}})
	if err != nil {
		t.Fatal(err)
	}
	if got[0].ID != "d1" || got[0].Names[0] != "a.example.com" || !got[0].Enabled {
		t.Fatalf("first: %+v", got[0])
	}
	if got[1].ID == "-bad id" || got[1].ID == "" || got[1].Enabled {
		t.Fatalf("second: %+v", got[1])
	}

	for name, in := range map[string][]store.Domain{
		"injection": {{Names: []string{"a.example.com; return 200"}, TargetKind: "host", TargetPort: 80}},
		"duplicate": {ok, {ID: "d2", Names: []string{"a.example.com"}, TargetKind: "host", TargetPort: 81}},
		"bad port":  {{Names: []string{"c.example.com"}, TargetKind: "host", TargetPort: 0}},
	} {
		if _, err := restoredDomains(in); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
