package server

import "net/http"

func (s *Server) routes(m *http.ServeMux) {
	// sign-in
	m.HandleFunc("GET /api/session", s.getSession)
	m.HandleFunc("POST /api/login", s.postLogin)
	m.HandleFunc("POST /api/logout", s.postLogout)

	// monitoring
	m.HandleFunc("GET /api/overview", s.authed(s.getOverview))
	m.HandleFunc("GET /api/metrics/host", s.authed(s.getHostMetrics))
	m.HandleFunc("GET /api/metrics/container/{name}", s.authed(s.getContainerMetrics))

	// docker
	m.HandleFunc("GET /api/containers", s.authed(s.getContainers))
	m.HandleFunc("GET /api/containers/{id}", s.authed(s.getContainer))
	m.HandleFunc("POST /api/containers/{id}/{action}", s.authed(s.postContainerAction))
	m.HandleFunc("DELETE /api/containers/{id}", s.authed(s.deleteContainer))
	m.HandleFunc("GET /api/containers/{id}/logs", s.authed(s.getLogs))
	m.HandleFunc("GET /api/docker/df", s.authed(s.getDiskUsage))
	m.HandleFunc("POST /api/docker/prune", s.authed(s.postPrune))
	m.HandleFunc("GET /api/targets", s.authed(s.getTargets))

	// domains
	m.HandleFunc("GET /api/domains", s.authed(s.getDomains))
	m.HandleFunc("POST /api/domains", s.authed(s.postDomain))
	m.HandleFunc("PUT /api/domains/{id}", s.authed(s.putDomain))
	m.HandleFunc("DELETE /api/domains/{id}", s.authed(s.deleteDomain))
	m.HandleFunc("POST /api/domains/{id}/cert", s.authed(s.postCert))
	m.HandleFunc("POST /api/domains/{id}/probe", s.authed(s.postProbe))
	m.HandleFunc("POST /api/domains/conflicts", s.authed(s.postConflicts))

	// nginx
	m.HandleFunc("GET /api/nginx/status", s.authed(s.getNginxStatus))
	m.HandleFunc("POST /api/nginx/test", s.authed(s.postNginxTest))
	m.HandleFunc("POST /api/nginx/reload", s.authed(s.postNginxReload))
	m.HandleFunc("GET /api/nginx/config", s.authed(s.getNginxConfig))
	m.HandleFunc("GET /api/nginx/logs", s.authed(s.getNginxLogs))

	// alerts and security
	m.HandleFunc("GET /api/alerts", s.authed(s.getAlerts))
	m.HandleFunc("PUT /api/alerts/settings", s.authed(s.putAlertSettings))
	m.HandleFunc("POST /api/alerts/test", s.authed(s.postAlertTest))
	m.HandleFunc("GET /api/security", s.authed(s.getSecurity))
	m.HandleFunc("PUT /api/security/allowlist", s.authed(s.putAllowlist))
}
