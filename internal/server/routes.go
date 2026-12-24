package server

import "net/http"

func (s *Server) routes(m *http.ServeMux) {
	// sign-in
	m.HandleFunc("GET /api/session", s.getSession)
	m.HandleFunc("POST /api/login", s.postLogin)
	m.HandleFunc("POST /api/logout", s.postLogout)

	// servers: the core's own ("local") and its agents
	m.HandleFunc("GET /api/servers", s.authed(s.getServers))
	m.HandleFunc("POST /api/servers", s.authed(s.postServer))
	m.HandleFunc("PUT /api/servers/{id}", s.authed(s.putServer))
	m.HandleFunc("GET /api/servers/{id}/token", s.authed(s.getServerToken))
	m.HandleFunc("POST /api/servers/{id}/token", s.authed(s.postServerToken))
	m.HandleFunc("DELETE /api/servers/{id}", s.authed(s.deleteServer))

	// everything about one server: /api/s/{id}/overview, /api/s/{id}/containers, ...
	for _, method := range []string{"GET", "POST", "PUT", "DELETE"} {
		m.HandleFunc(method+" /api/s/{sid}/{rest...}", s.authed(s.nodeAPI))
	}

	// the gate itself
	m.HandleFunc("GET /api/security", s.authed(s.getSecurity))
	m.HandleFunc("PUT /api/security/allowlist", s.authed(s.putAllowlist))
}
