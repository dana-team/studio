// Command studio is the RCS Studio API.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/dana-team/studio/internal/api"
	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/config"
	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/prereq"
	"github.com/dana-team/studio/internal/registry"
	"github.com/dana-team/studio/internal/session"
)

func main() {
	path := flag.String("config", "/etc/studio/studio.yaml", "path to the configuration file")
	flag.Parse()
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	if err := run(*path, log); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(path string, log *slog.Logger) error {
	cfg, err := config.Load(path, os.Getenv)
	if err != nil {
		return err
	}
	deps := registry.Deps{
		Config:  cfg,
		Backend: cappbackend.New(cfg.CappBackend.URL, &http.Client{Timeout: cfg.CappBackend.Timeout}),
		Log:     log,
	}
	store, err := registry.Build[ports.Store]("store", cfg.Store.Driver, deps, cfg.Store.Options)
	if err != nil {
		return err
	}
	defer store.Close()
	creds, err := registry.Build[ports.CredentialProvider]("credentials", cfg.Credentials.Driver, deps, cfg.Credentials.Options)
	if err != nil {
		return err
	}
	git, err := registry.Build[ports.GitProvider]("git", cfg.Git.Driver, deps, cfg.Git.Options)
	if err != nil {
		return err
	}
	deps.Git, deps.Credentials = git, creds
	access, err := registry.Build[ports.AccessSync]("accessSync", cfg.AccessSync.Driver, deps, cfg.AccessSync.Options)
	if err != nil {
		return err
	}
	tpl, err := registry.Build[ports.Template]("template", cfg.Template.Driver, deps, cfg.Template.Options)
	if err != nil {
		return err
	}
	model, err := registry.Build[ports.ModelProvider]("model", cfg.Model.Driver, deps, cfg.Model.Options)
	if err != nil {
		return err
	}
	preview, err := registry.Build[ports.PreviewProvider]("preview", cfg.Preview.Driver, deps, cfg.Preview.Options)
	if err != nil {
		return err
	}
	appAuth, err := registry.Build[ports.AppAuthProvider]("appAuth", cfg.AppAuth.Driver, deps, cfg.AppAuth.Options)
	if err != nil {
		return err
	}
	deps.AppAuth = appAuth
	builder, err := registry.Build[ports.Builder]("builder", cfg.Builder.Driver, deps, cfg.Builder.Options)
	if err != nil {
		return err
	}
	runtime, err := registry.Build[ports.Runtime]("runtime", cfg.Runtime.Driver, deps, cfg.Runtime.Options)
	if err != nil {
		return err
	}
	prereqs := prereq.New(deps.Backend, creds, cfg)
	sessions := session.New(session.Deps{
		Config: cfg, Store: store, Git: git, Access: access, Template: tpl, Preview: preview, Model: model,
		Builder: builder, Runtime: runtime, Credentials: creds, Prereqs: prereqs, Log: log,
	})

	gin.SetMode(gin.ReleaseMode)
	srv := api.NewServer(api.Deps{Config: cfg, Backend: deps.Backend, Store: store, Log: log})
	api.RegisterPrereq(srv, prereqs)
	api.RegisterApps(srv, sessions)
	api.RegisterSessions(srv, sessions)
	api.RegisterPublish(srv, sessions)
	// Request contexts end when shutdown starts, so event streams close
	// instead of holding the shutdown for its whole timeout.
	baseCtx, endRequests := context.WithCancel(context.Background())
	defer endRequests()
	httpSrv := &http.Server{Addr: cfg.Listen, Handler: srv, ReadHeaderTimeout: 10 * time.Second,
		BaseContext: func(net.Listener) context.Context { return baseCtx }}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errc := make(chan error, 1)
	go func() { errc <- httpSrv.ListenAndServe() }()
	log.Info("studio listening", "addr", cfg.Listen)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	shutdown, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	endRequests()
	err = httpSrv.Shutdown(shutdown)
	// Running rounds end as cancelled; their edits stay in the overlay.
	sessions.Close()
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
