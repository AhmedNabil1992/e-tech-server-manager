package server

import (
	"context"
	"net/http"
	"net/netip"
	"runtime"
	"strings"
	"time"

	"servergate/internal/alerts"
	"servergate/internal/config"
	"servergate/internal/metrics"
	"servergate/internal/store"
)

func (s *Server) getOverview(w http.ResponseWriter, r *http.Request, _ store.User) {
	list, _, listErr := s.col.Containers()
	var running, stopped, unhealthy int
	for _, c := range list {
		switch {
		case c.State == "running" && strings.Contains(c.Status, "(unhealthy)"):
			unhealthy++
			running++
		case c.State == "running":
			running++
		default:
			stopped++
		}
	}
	snap := s.st.Snapshot()
	var enabled, https, certIssues int
	for _, d := range snap.Domains {
		if d.Enabled {
			enabled++
		}
		if d.HTTPS {
			https++
			if d.Enabled && (d.Cert.State == "error" ||
				(!d.Cert.NotAfter.IsZero() && time.Until(d.Cert.NotAfter) < 14*24*time.Hour)) {
				certIssues++
			}
		}
	}
	ctrErr := ""
	if listErr != nil {
		ctrErr = listErr.Error()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"host": s.col.Latest(),
		"gate": map[string]any{"version": s.Version, "rss": metrics.SelfRSS(), "uptime": time.Since(s.started).Seconds(),
			"goroutines": runtime.NumGoroutine(), "nginx": s.cfg.NginxContainer},
		"containers": map[string]any{"total": len(list), "running": running, "stopped": stopped, "unhealthy": unhealthy, "error": ctrErr},
		"domains":    map[string]any{"total": len(snap.Domains), "enabled": enabled, "https": https, "certIssues": certIssues},
		"alerts":     s.al.Firing(),
	})
}

func (s *Server) getHostMetrics(w http.ResponseWriter, r *http.Request, _ store.User) {
	d := parseRange(r, time.Hour, 7*24*time.Hour)
	writeJSON(w, http.StatusOK, map[string]any{"fields": metrics.HostFields, "points": nonNil(s.col.HostHistory(d))})
}

// ---- nginx ------------------------------------------------------------------

func (s *Server) getNginxStatus(w http.ResponseWriter, r *http.Request, _ store.User) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	writeJSON(w, http.StatusOK, s.ng.Status(ctx))
}

func (s *Server) postNginxTest(w http.ResponseWriter, r *http.Request, _ store.User) {
	ok, out, err := s.ng.Test(r.Context())
	if err != nil {
		writeFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": ok, "output": out})
}

func (s *Server) postNginxReload(w http.ResponseWriter, r *http.Request, _ store.User) {
	// Re-rendering first also repairs gate files someone edited or deleted by hand.
	if err := s.applyNginx(r.Context()); err != nil {
		writeFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) getNginxConfig(w http.ResponseWriter, r *http.Request, _ store.User) {
	out, err := s.ng.Dump(r.Context())
	if err != nil && out == "" {
		writeFail(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(out))
}

func (s *Server) getNginxLogs(w http.ResponseWriter, r *http.Request, _ store.User) {
	s.streamLogs(w, r, s.cfg.NginxContainer)
}

// ---- alerts -----------------------------------------------------------------

type alertView struct {
	store.AlertSettings
	SMTPPass    string `json:"smtpPass"`
	SMTPHasPass bool   `json:"smtpHasPass"`
}

func (s *Server) getAlerts(w http.ResponseWriter, r *http.Request, _ store.User) {
	a := s.st.Snapshot().Alerts
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": alertView{AlertSettings: a, SMTPHasPass: a.SMTPPass != ""}, // the password never leaves the server
		"firing":   s.al.Firing(),
		"events":   s.al.Events(),
	})
}

func (s *Server) putAlertSettings(w http.ResponseWriter, r *http.Request, _ store.User) {
	var in store.AlertSettings
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	for _, v := range []float64{in.CPUPct, in.MemPct, in.DiskPct} {
		if v < 0 || v > 100 {
			writeErr(w, http.StatusBadRequest, "thresholds are percentages (0 turns one off)")
			return
		}
	}
	in.ForMinutes = clamp(in.ForMinutes, 1, 60)
	in.CooldownMin = clamp(in.CooldownMin, 0, 24*60)
	in.CertDays = clamp(in.CertDays, 0, 60)
	if in.WebhookURL != "" && !strings.HasPrefix(in.WebhookURL, "https://") && !strings.HasPrefix(in.WebhookURL, "http://") {
		writeErr(w, http.StatusBadRequest, "webhook URL must start with https://")
		return
	}
	err := s.st.Update(func(st *store.State) error {
		if in.SMTPPass == "" { // empty means keep the stored password
			in.SMTPPass = st.Alerts.SMTPPass
		}
		if in.SMTPHost == "" {
			in.SMTPPass = ""
		}
		st.Alerts = in
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func clamp(v, lo, hi int) int { return max(lo, min(hi, v)) }

func (s *Server) postAlertTest(w http.ResponseWriter, r *http.Request, u store.User) {
	a := s.st.Snapshot().Alerts
	if a.WebhookURL == "" && (a.SMTPHost == "" || a.SMTPTo == "") {
		writeErr(w, http.StatusBadRequest, "save a webhook URL or email settings first")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	err := alerts.Notify(ctx, a, alerts.Event{T: time.Now(), Key: "test", State: "firing",
		Message: "Test alert sent by " + u.Name + " from the server gate."})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---- security ---------------------------------------------------------------

func (s *Server) getSecurity(w http.ResponseWriter, r *http.Request, _ store.User) {
	env := make([]string, 0, len(s.cfg.AllowedIPs))
	for _, p := range s.cfg.AllowedIPs {
		env = append(env, p.String())
	}
	list := s.st.Snapshot().AllowedIPs
	if list == nil {
		list = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"yourIP": s.clientIP(r).String(), "envAllowlist": env, "allowlist": list})
}

func (s *Server) putAllowlist(w http.ResponseWriter, r *http.Request, _ store.User) {
	var in struct{ Allowlist []string }
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	clean := []string{}
	all := append([]netip.Prefix(nil), s.cfg.AllowedIPs...)
	for _, v := range in.Allowlist {
		if v = strings.TrimSpace(v); v == "" {
			continue
		}
		p, err := config.ParsePrefix(v)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		clean = append(clean, p.String())
		all = append(all, p)
	}
	if ip := s.clientIP(r); len(all) > 0 && !contains(all, ip) {
		writeErr(w, http.StatusBadRequest, "this list would lock you out: add your own IP ("+ip.String()+") first")
		return
	}
	if err := s.st.Update(func(st *store.State) error { st.AllowedIPs = clean; return nil }); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.reloadAllowlist()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "allowlist": clean})
}
