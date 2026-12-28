package metrics

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCollectorIntervalClamp(t *testing.T) {
	for _, iv := range []time.Duration{0, 10 * time.Minute, 2 * time.Hour} {
		c := NewCollector(NewHostReader("", ""), nil, iv, "")
		if c.hostRecent.Cap < 1 {
			t.Fatalf("interval %s: cap %d", iv, c.hostRecent.Cap)
		}
		c.hostRecent.Add(Point{T: time.Now().Unix(), V: []float64{10}})
		if _, ok := c.HostAvg(5, time.Minute); ok {
			t.Errorf("interval %s: out-of-range field returned ok", iv)
		}
	}
	var zero Series
	zero.Add(Point{T: 1, V: []float64{1}}) // must not panic when Cap == 0
}

// TestPeaksPaused: a paused collector keeps its history but records no peak.
func TestPeaksPaused(t *testing.T) {
	proc := t.TempDir()
	if err := os.WriteFile(filepath.Join(proc, "meminfo"), []byte("MemTotal: 1000 kB\nMemAvailable: 400 kB\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := NewCollector(NewHostReader(proc, proc), nil, time.Second, "")
	paused := true
	c.PeaksPaused = func(context.Context) bool { return paused }
	c.sampleHost(context.Background(), time.Now())
	if n := len(c.PeakList(time.Hour, 5)["mem"]); n != 0 {
		t.Fatalf("paused: %d peaks", n)
	}
	if len(c.HostHistory(time.Hour)) != 1 {
		t.Fatal("paused: the sample is missing from the history")
	}
	paused = false
	c.sampleHost(context.Background(), time.Now())
	if n := len(c.PeakList(time.Hour, 5)["mem"]); n != 1 {
		t.Fatalf("resumed: %d peaks", n)
	}
}
