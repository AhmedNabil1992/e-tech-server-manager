// Package server is the gate's HTTP API and embedded web UI.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"servergate/internal/alerts"
	"servergate/internal/auth"
	"servergate/internal/certs"
	"servergate/internal/config"
	"servergate/internal/docker"
	"servergate/internal/metrics"
	"servergate/internal/nginx"
	"servergate/internal/store"
)

type Server struct {
	cfg      *config.Config
	st       *store.Store
	dc       *docker.Client
	ng       *nginx.Manager
	col      *metrics.Collector
	certs    *certs.Manager
	al       *alerts.Manager
	static   fs.FS
	sessions *auth.Sessions
	limiter  *auth.Limiter
	allow    atomic.Pointer[[]netip.Prefix]
	bg       context.Context
	started  time.Time
	selfID   string
	Version  string
}

type Deps struct {
	Config  *config.Config
	Store   *store.Store
	Docker  *docker.Client
	Nginx   *nginx.Manager
	Metrics *metrics.Collector
	Certs   *certs.Manager
	Alerts  *alerts.Manager
	Static  fs.FS
	Version string
}

func New(ctx context.Context, d Deps) *Server {
	s := &Server{
		cfg: d.Config, st: d.Store, dc: d.Docker, ng: d.Nginx, col: d.Metrics, certs: d.Certs, al: d.Alerts,
		static: d.Static, Version: d.Version, bg: ctx, started: time.Now(),
		sessions: auth.NewSessions(12 * time.Hour),
		limiter:  auth.NewLimiter(8, 15*time.Minute),
	}
	s.selfID, _ = os.Hostname()
	s.reloadAllowlist()
	go func() {
		t := time.NewTicker(10 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.sessions.Sweep()
				s.limiter.Sweep()
			}
		}
	}()
	return s
}

// reloadAllowlist merges GATE_ALLOWED_IPS with the list edited in the UI.
func (s *Server) reloadAllowlist() {
	list := append([]netip.Prefix(nil), s.cfg.AllowedIPs...)
	for _, v := range s.st.Snapshot().AllowedIPs {
		if p, err := config.ParsePrefix(v); err == nil {
			list = append(list, p)
		}
	}
	s.allow.Store(&list)
}

func contains(list []netip.Prefix, a netip.Addr) bool {
	for _, p := range list {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func (s *Server) ipAllowed(a netip.Addr) bool {
	list := *s.allow.Load()
	return len(list) == 0 || contains(list, a)
}

// clientIP trusts X-Forwarded-For only when the connection comes from a trusted proxy
// (nginx on the Docker network), and then takes the right-most untrusted address.
func (s *Server) clientIP(r *http.Request) netip.Addr {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	remote := ap.Addr().Unmap()
	if !contains(s.cfg.TrustedProxies, remote) {
		return remote
	}
	var hops []netip.Addr
	for _, h := range r.Header.Values("X-Forwarded-For") {
		for _, part := range strings.Split(h, ",") {
			if a, err := netip.ParseAddr(strings.TrimSpace(part)); err == nil {
				hops = append(hops, a.Unmap())
			}
		}
	}
	for i := len(hops) - 1; i >= 0; i-- {
		if !contains(s.cfg.TrustedProxies, hops[i]) {
			return hops[i]
		}
	}
	if len(hops) > 0 {
		return hops[0] // every hop is private: a LAN client through nginx
	}
	if a, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("X-Real-IP"))); err == nil {
		return a.Unmap()
	}
	return remote
}

func (s *Server) isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	return err == nil && contains(s.cfg.TrustedProxies, ap.Addr().Unmap()) &&
		strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") })
	mux.HandleFunc("GET /.well-known/acme-challenge/{token}", s.certs.HandleChallenge)
	files := http.FileServerFS(s.static)
	mux.Handle("GET /", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	}))
	s.routes(mux)
	return s.wrap(mux)
}

func (s *Server) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		p := r.URL.Path
		public := p == "/healthz" || strings.HasPrefix(p, "/.well-known/acme-challenge/")
		if !public && !s.ipAllowed(s.clientIP(r)) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		if strings.HasPrefix(p, "/api/") {
			h.Set("Cache-Control", "no-store")
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				// CSRF: browsers cannot add this header cross-site without a preflight
				// the gate never approves; the Origin check backs it up.
				if r.Header.Get("X-Gate") != "1" || !sameOrigin(r) {
					writeErr(w, http.StatusForbidden, "cross-site request refused")
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	return err == nil && strings.EqualFold(u.Host, r.Host)
}

// ---- auth helpers -----------------------------------------------------------

const cookieName = "gate_session"

func (s *Server) session(r *http.Request) (auth.Session, string, bool) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return auth.Session{}, "", false
	}
	ss, ok := s.sessions.Get(c.Value)
	return ss, c.Value, ok
}

func (s *Server) setSession(w http.ResponseWriter, r *http.Request, user string) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: s.sessions.Create(user), Path: "/", HttpOnly: true,
		Secure: s.isHTTPS(r), SameSite: http.SameSiteStrictMode, MaxAge: int((12 * time.Hour).Seconds())})
}

type handler func(w http.ResponseWriter, r *http.Request, u store.User)

// authed requires a signed-in user.
func (s *Server) authed(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ss, _, ok := s.session(r)
		if !ok {
			writeErr(w, http.StatusUnauthorized, "sign in required")
			return
		}
		snap := s.st.Snapshot()
		u := snap.User(ss.User)
		if u == nil {
			writeErr(w, http.StatusUnauthorized, "sign in required")
			return
		}
		h(w, r, *u)
	}
}

// ---- JSON helpers -----------------------------------------------------------

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("write json: %v", err)
	}
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// writeFail maps an error to a response, passing nginx's own output through.
func writeFail(w http.ResponseWriter, err error) {
	var te *nginx.TestError
	if errors.As(err, &te) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "nginx rejected the configuration", "output": te.Output})
		return
	}
	var ae *docker.APIError
	if errors.As(err, &ae) && ae.Status >= 400 && ae.Status < 500 {
		writeErr(w, ae.Status, ae.Message)
		return
	}
	writeErr(w, http.StatusBadGateway, err.Error())
}

func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(v); err != nil {
		return errors.New("invalid JSON body")
	}
	return nil
}
