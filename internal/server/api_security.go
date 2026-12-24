package server

import (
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
