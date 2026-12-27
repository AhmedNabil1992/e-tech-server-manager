package metrics

import (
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
