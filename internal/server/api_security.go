package server

import (
	"log"
	"net/http"
	"net/netip"
	"strings"

	"servergate/internal/config"
	"servergate/internal/store"
)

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
	writeJSON(w, http.StatusOK, map[string]any{"yourIP": s.clientIP(r).String(), "envAllowlist": env, "allowlist": list,
		"cloudflare": s.CloudflareOn(), "envCloudflare": s.cfg.Cloudflare})
}

// putCloudflare turns the Settings switch, unless that would change the address the
// gate sees for the caller to one the allowlist refuses.
func (s *Server) putCloudflare(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct{ Enabled bool }
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.cfg.Cloudflare {
		writeErr(w, http.StatusBadRequest, "GATE_CLOUDFLARE=on is set on the server: change it there")
		return
	}
	if ip := s.clientIPWith(r, in.Enabled); !s.ipAllowed(ip) {
		writeErr(w, http.StatusBadRequest, "this would lock you out: add "+ip.String()+" to the allowlist first")
		return
	}
	if err := s.st.Update(func(st *store.State) error { st.TrustCloudflare = in.Enabled; return nil }); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.cfSwitch.Store(in.Enabled)
	log.Printf("security: %s turned Cloudflare trust %s", u.Name, map[bool]string{true: "on", false: "off"}[in.Enabled])
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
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
