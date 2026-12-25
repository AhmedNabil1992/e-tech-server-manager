package metrics

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestParseStat(t *testing.T) {
	// A name with a space and a ')' must not shift the fields.
	b := []byte("1234 (my (odd) proc) S 1 1234 1234 0 -1 4194560 100 0 0 0 250 50 0 0 20 0 1 0 98765 1000000 512 18446744073709551615")
	name, ticks, start, rss, ok := parseStat(b)
	if !ok || name != "my (odd) proc" || ticks != 300 || start != 98765 || rss != 512 {
		t.Fatalf("got %q %d %d %d %v", name, ticks, start, rss, ok)
	}
}

func TestContainerID(t *testing.T) {
	id := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	for _, line := range []string{
		"0::/system.slice/docker-" + id + ".scope",
		"12:memory:/docker/" + id,
		"0::/../" + id, // seen from inside another container's cgroup namespace
		"0::/kubepods/besteffort/pod1/cri-containerd-" + id + ".scope",
	} {
		if got := containerID([]byte(line + "\n")); got != id {
			t.Errorf("%s: got %q", line, got)
		}
	}
	if got := containerID([]byte("0::/user.slice/user-1000.slice\n")); got != "" {
		t.Errorf("host process: got %q", got)
	}
}

func TestProcReaderCPU(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stat := func(pid, ticks int) string {
		return strconv.Itoa(pid) + " (worker) S 1 1 1 0 -1 0 0 0 0 0 " + strconv.Itoa(ticks) + " 0 0 0 20 0 1 0 500 0 10 0"
	}
	write("stat", "cpu 1000 0 0 1000 0 0 0 0 0 0\n")
	write("42/stat", stat(42, 100))
	r := NewProcReader(dir)
	if p := r.Sample(); len(p) != 1 || p[0].CPU != 0 {
		t.Fatalf("first sample should have no CPU yet: %+v", p)
	}
	// 1000 more machine ticks, 250 of them this process: 25% of the machine.
	write("stat", "cpu 1500 0 0 1500 0 0 0 0 0 0\n")
	write("42/stat", stat(42, 350))
	write("42/cmdline", "worker\x00--fast\x00")
	all := r.Sample()
	top := r.Top(all, 5, func(p ProcUse) float64 { return p.CPU }, nil)
	if len(top) != 1 || top[0].CPU != 25 || top[0].Cmd != "worker --fast" {
		t.Fatalf("got %+v", top)
	}
	// A process born since the last read counts all its time in this interval.
	write("stat", "cpu 2000 0 0 2000 0 0 0 0 0 0\n")
	write("42/stat", stat(42, 350))
	write("43/stat", stat(43, 100))
	for _, p := range r.Sample() {
		if p.PID == 43 && p.CPU != 10 {
			t.Fatalf("new process: got %v%%, want 10%%", p.CPU)
		}
	}
}

func TestPeaksTop(t *testing.T) {
	p := newPeaks()
	now := time.Now().Unix()
	base := now - now%300 - 3*300 // start of a bucket three buckets ago
	add := func(t0 int64, v float64) {
		if len(p.beats(t0, map[string]float64{"cpu": v})) > 0 {
			p.record("cpu", Peak{T: t0, V: v})
		}
	}
	add(base+10, 40)
	add(base+20, 90)      // beats 40 in the same bucket
	add(base+30, 60)      // lower: ignored
	add(base+300+200, 70) // next bucket: its own peak
	add(base+600+5, 20)
	add(base+900-3, 30) // a burst straddling a bucket edge tops the old bucket (beating the 20)...
	add(base+900+2, 85) // ...and the new one seconds later
	if got := p.Top(24*time.Hour, 5)["cpu"]; len(got) != 3 || got[1].V != 85 {
		t.Fatalf("want 90, 85, 70 (the 30 merged into the 85), got %+v", got)
	}
	got := p.Top(24*time.Hour, 2)["cpu"]
	if len(got) != 2 || got[0].V != 90 || got[0].T != base+20 || got[1].V != 85 {
		t.Fatalf("got %+v", got)
	}
	if h := p.Top(7*24*time.Hour, 5)["cpu"]; len(h) == 0 || h[0].V != 90 {
		t.Fatalf("hourly: %+v", h)
	}
	if m := p.Top(time.Hour, 5)["mem"]; m == nil || len(m) != 0 {
		t.Fatalf("mem should be an empty list: %#v", m)
	}
}
