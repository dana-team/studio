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
	"github.com/dana-team/studio/internal/instance"
	"github.com/dana-team/studio/internal/jobs"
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
	defer func() { _ = store.Close() }()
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
	jobsToken, serviceCred, err := jobs.FromEnv(cfg, deps.Backend)
	if err != nil {
		return err
	}
	// This process now owns the Store; one that held it (a Knative revision
	// still draining, or a crash) gets time to stop its rounds.
	inst, err := instance.Claim(context.Background(), store)
	if err != nil {
		return fmt.Errorf("claiming the store: %w", err)
	}
	if g := inst.Grace(); g > 0 {
		log.Warn("another studio process held the store; holding back rounds", "for", g.String())
	}
	sessions := session.New(session.Deps{
		Config: cfg, Store: store, Git: git, Access: access, Template: tpl, Preview: preview, Model: model,
		Builder: builder, Runtime: runtime, Credentials: creds, Prereqs: prereqs, Log: log,
		RoundsFrom: time.Now().Add(inst.Grace()),
	})

	gin.SetMode(gin.ReleaseMode)
	srv := api.NewServer(api.Deps{Config: cfg, Backend: deps.Backend, Store: store, Log: log})
	api.RegisterPrereq(srv, prereqs)
	api.RegisterApps(srv, sessions)
	api.RegisterSessions(srv, sessions)
	api.RegisterPublish(srv, sessions)
	if lb, ok := appAuth.(ports.LoginBroker); ok {
		api.RegisterAppLogin(srv, sessions, lb)
	}
	if jobsToken != "" {
		// The service credential reaches only the job runner (spec D14).
		api.RegisterJobs(srv, jobsToken, &jobs.Runner{
			Sessions: sessions, Store: store, Access: access, Credential: serviceCred, IdleTimeout: cfg.Jobs.IdleTimeout,
		})
	} else {
		log.Info("background jobs off: STUDIO_JOBS_TOKEN is not set")
	}
	httpSrv := &http.Server{Addr: cfg.Listen, Handler: srv, ReadHeaderTimeout: 10 * time.Second}
	// Event streams close when shutdown starts, instead of holding it for its
	// whole timeout; other requests (a publish, a session start) finish.
	httpSrv.RegisterOnShutdown(srv.CloseStreams)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Apps pending deletion are forgotten once GitLab has removed their
	// repository; the process that holds the store checks.
	deletions, stopDeletions := context.WithCancel(ctx)
	defer stopDeletions()
	go sessions.RunDeletions(deletions, cfg.Jobs.RepoDeletionInterval)
	// Losing the store puts this process on standby until Knative stops it.
	// It does not exit: the container would restart and claim the store
	// back from the newer process, and the two would take turns.
	go inst.Watch(ctx, 5*time.Second, func() {
		log.Warn("a newer studio process claimed the store; on standby until stopped")
		stopDeletions()
		srv.Standby()
		sessions.Close()
	})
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
	err = httpSrv.Shutdown(shutdown)
	// Running rounds end as cancelled; their edits stay in the overlay.
	sessions.Close()
	if rerr := inst.Release(context.Background()); rerr != nil {
		log.Error("releasing the store", "error", rerr)
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
