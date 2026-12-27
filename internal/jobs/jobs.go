// Package jobs runs studio's background jobs (spec D10, D14): work that
// needs no user present. A scheduler outside studio (a cron cfunc function)
// triggers them through POST /internal/jobs/:name; each runs with studio's
// own service credential.
package jobs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dana-team/studio/internal/ports"
)

// The jobs.
const (
	// WorkspaceCleanup ends sessions abandoned for IdleTimeout whose lease
	// has expired, and deletes their workspaces.
	WorkspaceCleanup = "workspace-cleanup"
	// AccessSync syncs every app's repository access with its namespace (D10).
	AccessSync = "access-sync"
	// PublishTracking advances publishes still building or deploying, so a
	// publish no one watches still reaches live or failed.
	PublishTracking = "publish-tracking"
)

// ErrUnknownJob: no job has that name.
var ErrUnknownJob = errors.New("unknown job")

// Known reports whether name is a job.
func Known(name string) bool {
	return name == WorkspaceCleanup || name == AccessSync || name == PublishTracking
}

// Sessions is what the jobs need from the session service.
type Sessions interface {
	ExpireSession(ctx context.Context, svc ports.Caller, s ports.Session, now time.Time) (bool, error)
	PublishStatus(ctx context.Context, c ports.Caller, appID, id string) (ports.Publish, error)
}

// Store is what the jobs read from the store.
type Store interface {
	StaleSessions(ctx context.Context, lastSeenBefore time.Time) ([]ports.Session, error)
	AllApps(ctx context.Context) ([]ports.App, error)
	UnfinishedPublishes(ctx context.Context) ([]ports.Publish, error)
}

// Report is one run's outcome.
type Report struct {
	Job     string   `json:"job"`
	Done    int      `json:"done"`
	Skipped int      `json:"skipped"`
	Failed  int      `json:"failed"`
	Errors  []string `json:"errors"`
}

func (r *Report) fail(what string, err error) {
	r.Failed++
	r.Errors = append(r.Errors, fmt.Sprintf("%s: %v", what, err))
}

// Runner runs the jobs.
type Runner struct {
	Sessions    Sessions
	Store       Store
	Access      ports.AccessSync
	Credential  Credential
	IdleTimeout time.Duration
	Now         func() time.Time
}

// Run runs one job. An error means the job could not run at all; failures
// on single items are counted in the report.
func (r *Runner) Run(ctx context.Context, name string) (Report, error) {
	if !Known(name) {
		return Report{}, ErrUnknownJob
	}
	rep := Report{Job: name, Errors: []string{}}
	svc, err := r.Credential.Caller(ctx)
	if err != nil {
		return rep, fmt.Errorf("studio's service credential: %w", err)
	}
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	switch name {
	case WorkspaceCleanup:
		t := now()
		stale, err := r.Store.StaleSessions(ctx, t.Add(-r.IdleTimeout))
		if err != nil {
			return rep, err
		}
		for _, s := range stale {
			ended, err := r.Sessions.ExpireSession(ctx, svc, s, t)
			switch {
			case err != nil:
				rep.fail("session "+s.ID, err)
			case ended:
				rep.Done++
			default:
				rep.Skipped++
			}
		}
	case AccessSync:
		apps, err := r.Store.AllApps(ctx)
		if err != nil {
			return rep, err
		}
		for _, a := range apps {
			if a.Phase() != ports.AppActive {
				rep.Skipped++ // being deleted
				continue
			}
			if _, err := r.Access.Sync(ctx, svc, a.Ref()); err != nil {
				rep.fail("app "+a.ID, err)
				continue
			}
			rep.Done++
		}
	case PublishTracking:
		ps, err := r.Store.UnfinishedPublishes(ctx)
		if err != nil {
			return rep, err
		}
		for _, p := range ps {
			if _, err := r.Sessions.PublishStatus(ctx, svc, p.AppID, p.ID); err != nil {
				rep.fail("publish "+p.ID, err)
				continue
			}
			rep.Done++
		}
	}
	return rep, nil
}
