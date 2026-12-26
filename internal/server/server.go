// Package server is the gate's HTTP API and embedded web UI.
package server

import (
	"context"
	"io"
	"io/fs"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"servergate/internal/auth"
	"servergate/internal/config"
	"servergate/internal/deploy"
	"servergate/internal/fleet"
	"servergate/internal/httpx"
	"servergate/internal/store"
)

type Server struct {
	cfg      *config.Config
	st       *store.Store
	node     http.Handler // the core's own server
	fleet    *fleet.Manager
	apps     *deploy.Manager
	acme     http.HandlerFunc
	static   fs.FS
	sessions *auth.Sessions
	limiter  *auth.Limiter
	allow    atomic.Pointer[[]netip.Prefix]
	Version  string
}

type Deps struct {
	Config  *config.Config
	Store   *store.Store
	Node    http.Handler // node API of the core's own server
	Fleet   *fleet.Manager
	ACME    http.HandlerFunc // answers Let's Encrypt HTTP-01 challenges
	Static  fs.FS
	Version string
}

func New(ctx context.Context, d Deps) *Server {
	s := &Server{
		cfg: d.Config, st: d.Store, node: d.Node, fleet: d.Fleet, acme: d.ACME,
		static: d.Static, Version: d.Version,
		sessions: auth.NewSessions(12 * time.Hour),
		limiter:  auth.NewLimiter(8, 15*time.Minute),
	}
	s.reloadAllowlist()
	s.apps = deploy.NewManager(ctx, d.Store, nodeCaller{s}, s.notifyDeploy)
	s.apps.Resume()
	go s.apps.Run(ctx)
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
	mux.HandleFunc("GET /.well-known/acme-challenge/{token}", s.acme)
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
		// Webhooks come from the git host, signed with the app's secret.
		public := p == "/healthz" || strings.HasPrefix(p, "/.well-known/acme-challenge/") || strings.HasPrefix(p, "/hooks/")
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

var (
	writeJSON = httpx.WriteJSON
	writeErr  = httpx.WriteErr
	readJSON  = httpx.ReadJSON
)
