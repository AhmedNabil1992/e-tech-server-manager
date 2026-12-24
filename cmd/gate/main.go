// Command gate is a small server panel: host and container monitoring, Docker
// control, and nginx domains with automatic Let's Encrypt certificates.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"servergate/internal/alerts"
	"servergate/internal/auth"
	"servergate/internal/certs"
	"servergate/internal/config"
	"servergate/internal/docker"
	"servergate/internal/metrics"
	"servergate/internal/nginx"
	"servergate/internal/server"
	"servergate/internal/store"
	"servergate/web"
)

var version = "dev"

func main() {
	log.SetFlags(log.LstdFlags)
	if len(os.Args) > 1 {
		os.Exit(subcommand(os.Args[1], os.Args[2:]))
	}
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	st, err := store.Open(filepath.Join(cfg.DataDir, "state.json"))
	if err != nil {
		return err
	}
	if err := syncAdmin(st, cfg.AdminUser, cfg.AdminPassword); err != nil {
		return err
	}
	// A certificate request cut off by a restart would otherwise stay "pending".
	_ = st.Update(func(s *store.State) error {
		for i := range s.Domains {
			if s.Domains[i].Cert.State == "pending" {
				s.Domains[i].Cert.State, s.Domains[i].Cert.Error = "error", "interrupted by a restart; will retry"
			}
		}
		return nil
	})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	dc := docker.New(cfg.DockerSocket)
	ng := nginx.New(cfg, dc)
	col := metrics.NewCollector(metrics.NewHostReader(cfg.HostProc, cfg.HostRoot), dc, cfg.SampleInterval,
		filepath.Join(cfg.DataDir, "metrics.json.gz"))
	al := alerts.New(st, col)
	alerts.SetHostname(func() string { return col.Latest().Hostname })
	col.OnSample = al.Evaluate
	apply := func(ctx context.Context) error { return ng.Apply(ctx, st.Snapshot().Domains) }
	cm := certs.New(cfg, st, apply, ng.CertPaths)

	srv := server.New(ctx, server.Deps{Config: cfg, Store: st, Docker: dc, Nginx: ng, Metrics: col, Certs: cm,
		Alerts: al, Static: web.FS(), Version: version})

	if v, err := dc.Version(ctx); err != nil {
		log.Printf("docker: cannot reach %s: %v", cfg.DockerSocket, err)
	} else {
		log.Printf("docker: engine %s (API %s)", v.Version, v.APIVersion)
	}

	go col.Run(ctx)
	go cm.RenewLoop(ctx)
	go initNginx(ctx, ng, apply)

	hs := &http.Server{Addr: cfg.Listen, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout: 30 * time.Second, IdleTimeout: 120 * time.Second, MaxHeaderBytes: 64 << 10}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
	}()
	log.Printf("gate %s listening on %s (nginx container %q)", version, cfg.Listen, cfg.NginxContainer)
	if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	time.Sleep(200 * time.Millisecond) // let the collector save its history
	return nil
}

// initNginx waits for nginx, links it to the gate, and writes the current vhosts.
func initNginx(ctx context.Context, ng *nginx.Manager, apply func(context.Context) error) {
	for delay := 2 * time.Second; ; delay = min(delay*2, time.Minute) {
		err := ng.Init(ctx)
		if err == nil {
			if err = apply(ctx); err == nil {
				log.Printf("nginx: ready, gate reachable at %s", ng.GateUpstream())
				return
			}
		}
		log.Printf("nginx: %v (retrying in %s)", err, delay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func subcommand(cmd string, args []string) int {
	switch cmd {
	case "healthcheck":
		port := "7070"
		if v := os.Getenv("GATE_LISTEN"); v != "" && v[0] == ':' {
			port = v[1:]
		}
		c := &http.Client{Timeout: 3 * time.Second}
		resp, err := c.Get("http://127.0.0.1:" + port + "/healthz")
		if err != nil || resp.StatusCode != 200 {
			return 1
		}
		return 0
	case "setup":
		return setup(args)
	case "version":
		fmt.Println(version)
		return 0
	}
	fmt.Fprintf(os.Stderr, "unknown command %q (try: setup, healthcheck, version)\n", cmd)
	return 2
}

// syncAdmin makes the admin account match GATE_ADMIN_USER and GATE_ADMIN_PASSWORD
// from .env. To change the password, edit .env and restart the gate.
func syncAdmin(st *store.Store, name, pass string) error {
	snap := st.Snapshot()
	if u := snap.User(name); u != nil && len(snap.Users) == 1 && auth.CheckPassword(u.PassHash, pass) {
		return nil
	}
	hash, err := auth.HashPassword(pass)
	if err != nil {
		return err
	}
	err = st.Update(func(s *store.State) error {
		created := time.Now()
		if u := s.User(name); u != nil {
			created = u.Created
		}
		s.Users = []store.User{{Name: name, PassHash: hash, Created: created}}
		return nil
	})
	if err == nil {
		log.Printf("auth: admin %q set from .env", name)
	}
	return err
}
