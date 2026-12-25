package fleet

// The core watches every agent. Each agent finds its own problems (CPU, memory,
// disk, containers, certificates) using the core's thresholds, which the core pushes
// to it without any webhook or email so the agent never sends anything itself. The
// core reads what is firing from the overview it polls anyway and sends it through
// its own channels, along with "this server stopped answering", which an agent
// cannot report about itself.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"

	"servergate/internal/alerts"
	"servergate/internal/store"
)

const downKey = "server.down"

type remote struct {
	firing    map[string]alerts.Firing
	notified  map[string]time.Time
	downSince time.Time
}

type relay struct {
	mu      sync.Mutex
	servers map[string]*remote
	pushed  map[string]string // server id -> thresholds last pushed to it
	notify  func(ctx context.Context, a store.AlertSettings, host string, e alerts.Event) error
	now     func() time.Time
}

func newRelay() *relay {
	return &relay{servers: map[string]*remote{}, pushed: map[string]string{}, notify: alerts.NotifyAs, now: time.Now}
}

func (r *relay) repush(id string) {
	r.mu.Lock()
	delete(r.pushed, id)
	r.mu.Unlock()
}

// pushAlerts gives an agent the core's thresholds when it does not have them yet.
func (m *Manager) pushAlerts(ctx context.Context, a store.Agent) {
	want, _ := json.Marshal(alerts.Thresholds(m.st.Snapshot().Alerts))
	m.relay.mu.Lock()
	have := m.relay.pushed[a.ID]
	m.relay.mu.Unlock()
	if have == string(want) {
		return
	}
	if _, err := m.do(ctx, a, "PUT", "/node/alerts/settings", want); err != nil {
		log.Printf("fleet: alert settings for %s: %v", a.Name, err)
		return
	}
	m.relay.mu.Lock()
	m.relay.pushed[a.ID] = string(want)
	m.relay.mu.Unlock()
}

// watch compares what each agent reports with the last poll and sends what changed.
func (m *Manager) watch(servers []store.Agent) {
	settings := m.st.Snapshot().Alerts
	window := time.Duration(max(settings.ForMinutes, 1)) * time.Minute
	cooldown := time.Duration(settings.CooldownMin) * time.Minute
	r := m.relay
	now := r.now()
	var send []struct {
		host string
		e    alerts.Event
	}

	r.mu.Lock()
	keep := map[string]bool{}
	for _, a := range servers {
		st := m.Status(a.ID)
		if !st.Paired {
			continue // never linked: the Servers page already says what is wrong
		}
		keep[a.ID] = true
		s := r.servers[a.ID]
		if s == nil {
			s = &remote{firing: map[string]alerts.Firing{}, notified: map[string]time.Time{}}
			r.servers[a.ID] = s
		}
		cond := map[string]string{}
		if st.Online {
			s.downSince = time.Time{}
			var ov struct {
				Alerts []alerts.Firing `json:"alerts"`
			}
			_ = json.Unmarshal(st.Overview, &ov)
			for _, f := range ov.Alerts {
				cond[f.Key] = f.Message
			}
		} else {
			// What the agent found before it went quiet is unknown now: keep it.
			for k, f := range s.firing {
				if k != downKey {
					cond[k] = f.Message
				}
			}
			if s.downSince.IsZero() {
				s.downSince = now
			}
			if d := now.Sub(s.downSince); d >= window {
				cond[downKey] = fmt.Sprintf("%s has not answered for %s: %s", a.Name, d.Round(time.Minute), st.Error)
			}
		}

		for k, msg := range cond {
			if _, ok := s.firing[k]; ok {
				continue
			}
			s.firing[k] = alerts.Firing{Key: k, Since: now, Message: msg}
			if now.Sub(s.notified[k]) >= cooldown {
				s.notified[k] = now
				send = append(send, struct {
					host string
					e    alerts.Event
				}{a.Name, alerts.Event{T: now, Key: a.ID + "/" + k, State: "firing", Message: msg}})
			}
		}
		for k, f := range s.firing {
			if _, still := cond[k]; still {
				continue
			}
			delete(s.firing, k)
			msg := "Resolved: " + f.Message
			if k == downKey {
				msg = a.Name + " is answering again"
			}
			send = append(send, struct {
				host string
				e    alerts.Event
			}{a.Name, alerts.Event{T: now, Key: a.ID + "/" + k, State: "resolved", Message: msg}})
		}
	}
	for id := range r.servers {
		if !keep[id] {
			delete(r.servers, id)
		}
	}
	r.mu.Unlock()

	for _, x := range send {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if err := r.notify(ctx, settings, x.host, x.e); err != nil {
				log.Printf("alerts: notify %s: %v", x.e.Key, err)
			}
		}()
	}
}
