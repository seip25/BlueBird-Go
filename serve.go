package bluebird

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/crypto/acme/autocert"

	"github.com/seip25/bluebird-go/config"
	"github.com/seip25/bluebird-go/db"
)

// Addr returns HOST:PORT (defaults 127.0.0.1:8000; behind nginx the app
// should only listen on localhost).
func Addr() string {
	host := config.Get("HOST", "127.0.0.1")
	port := config.Get("PORT", config.Get("APP_PORT", "8000"))
	return net.JoinHostPort(host, port)
}

func (a *App) newServer() *http.Server {
	if a.Server != nil {
		if a.Server.Handler == nil {
			a.Server.Handler = a.Handler()
		}
		return a.Server
	}
	return &http.Server{
		Handler:           a.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       config.Duration("READ_TIMEOUT", 2*time.Minute),
		WriteTimeout:      config.Duration("WRITE_TIMEOUT", 2*time.Minute),
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 20,
	}
}

func (a *App) runStart(ctx context.Context) error {
	for _, fn := range a.startHooks {
		if err := fn(ctx); err != nil {
			return err
		}
	}
	if a.devReload != nil {
		a.Views.SetCache(true)
		go a.devReload.Start(ctx)
	}
	if config.Bool("AUTO_MIGRATE", false) || config.IsDesktop() {
		if names, err := a.Migrator().Up(ctx); err != nil {
			return fmt.Errorf("auto migrate: %w", err)
		} else if len(names) > 0 {
			a.Logger.Info("migrations applied", "count", len(names))
		}
	}
	a.startTasks(ctx) // after the migrations: tasks use the tables
	return nil
}

func (a *App) shutdown(srv ...*http.Server) {
	ctx, cancel := context.WithTimeout(context.Background(), config.Duration("SHUTDOWN_TIMEOUT", 15*time.Second))
	defer cancel()
	for _, s := range srv {
		if s != nil {
			_ = s.Shutdown(ctx)
		}
	}
	for i := len(a.stopHooks) - 1; i >= 0; i-- {
		if err := a.stopHooks[i](ctx); err != nil {
			a.Logger.Warn("shutdown hook", "error", err)
		}
	}
	if a.DB != nil {
		_ = a.DB.Close()
	}
	_ = db.CloseDefault()
}

// Serve listens on addr until ctx is cancelled (or SIGINT/SIGTERM when
// called through Run), then shuts down gracefully.
func (a *App) Serve(ctx context.Context, addr string) error {
	if config.Bool("TLS_AUTOCERT", false) {
		return a.serveAutocert(ctx)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return a.ServeListener(ctx, ln)
}

// ServeListener serves on an existing listener (desktop mode, tests).
func (a *App) ServeListener(ctx context.Context, ln net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := a.runStart(ctx); err != nil {
		ln.Close()
		return err
	}
	srv := a.newServer()
	errc := make(chan error, 1)
	cert, key := config.Get("TLS_CERT"), config.Get("TLS_KEY")
	go func() {
		if cert != "" && key != "" {
			errc <- srv.ServeTLS(ln, cert, key)
		} else {
			errc <- srv.Serve(ln)
		}
	}()
	scheme := "http"
	if cert != "" {
		scheme = "https"
	}
	a.Logger.Info("BlueBird listening", "url", fmt.Sprintf("%s://%s", scheme, displayAddr(ln.Addr().String())), "env", config.Env(), "debug", a.Debug)
	select {
	case <-ctx.Done():
		a.Logger.Info("shutting down…")
		a.shutdown(srv)
		return nil
	case err := <-errc:
		a.shutdown()
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func displayAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if host == "" || host == "::" || host == "0.0.0.0" {
		host = "localhost"
	}
	return net.JoinHostPort(host, port)
}

// serveAutocert serves HTTPS on :443 with Let's Encrypt certificates
// (TLS_DOMAINS=example.com,www.example.com) and redirects :80 → https.
func (a *App) serveAutocert(ctx context.Context) error {
	domains := config.List("TLS_DOMAINS")
	if len(domains) == 0 {
		return errors.New("TLS_AUTOCERT requires TLS_DOMAINS")
	}
	m := &autocert.Manager{
		Prompt:     autocert.AcceptTOS,
		HostPolicy: autocert.HostWhitelist(domains...),
		Cache:      autocert.DirCache(config.Path(config.Get("TLS_CACHE_DIR", "storage/certs"))),
		Email:      config.Get("TLS_EMAIL"),
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := a.runStart(ctx); err != nil {
		return err
	}
	srv := a.newServer()
	srv.Addr = ":443"
	srv.TLSConfig = &tls.Config{GetCertificate: m.GetCertificate, MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1", "acme-tls/1"}}
	redirect := &http.Server{Addr: ":80", Handler: m.HTTPHandler(nil), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 2)
	go func() { errc <- redirect.ListenAndServe() }()
	go func() { errc <- srv.ListenAndServeTLS("", "") }()
	a.Logger.Info("BlueBird listening with automatic HTTPS", "domains", strings.Join(domains, ","))
	select {
	case <-ctx.Done():
		a.shutdown(srv, redirect)
		return nil
	case err := <-errc:
		a.shutdown(srv, redirect)
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}
