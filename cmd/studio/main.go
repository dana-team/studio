// Command studio is the RCS Studio API.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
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

	gin.SetMode(gin.ReleaseMode)
	srv := api.NewServer(api.Deps{Config: cfg, Backend: deps.Backend, Store: store, Log: log})
	api.RegisterPrereq(srv, prereq.New(deps.Backend, creds, cfg))
	httpSrv := &http.Server{Addr: cfg.Listen, Handler: srv, ReadHeaderTimeout: 10 * time.Second}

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
	if err := httpSrv.Shutdown(shutdown); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
