package session

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/dana-team/studio/internal/ports"
)

// deleteTTL is the lease a delete holds on its app while it removes the
// app's objects, so no session starts meanwhile.
const deleteTTL = 10 * time.Minute

// DeleteApp deletes an app as the caller. It removes, through capp-backend
// as the caller, the app's workspace, functions, main Capp, runtime Secret
// and ImageBuild, then marks its repository for deletion on the git host.
// GitLab keeps a marked project for its deletion delay, so the app stays
// listed as pending deletion until the host has removed the repository;
// FinishDeletions then forgets it. removed reports that it is already gone
// (a host that deletes at once, or a repository that was already gone).
//
// A step that fails leaves the app deleting, with the error recorded;
// deleting it again resumes. Deleting an app pending deletion again checks
// its repository (checkPendingDelete). App data on the NFS export is not
// removed; a new app of the same name gets its own directory (App.DataID).
func (s *Service) DeleteApp(ctx context.Context, c ports.Caller, appID string) (app ports.App, removed bool, err error) {
	s.mu.Lock()
	switch {
	case s.closed:
		s.mu.Unlock()
		return ports.App{}, false, userErr(http.StatusServiceUnavailable, "SHUTTING_DOWN", "studio is restarting; delete the app again in a moment")
	case s.publishing[appID]:
		s.mu.Unlock()
		return ports.App{}, false, userErr(http.StatusConflict, "PUBLISH_RUNNING", "this app is being published; delete it once that publish has started")
	case s.deleting[appID]:
		s.mu.Unlock()
		return ports.App{}, false, userErr(http.StatusConflict, "DELETE_RUNNING", "this app is already being deleted")
	}
	s.deleting[appID] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.deleting, appID)
		s.mu.Unlock()
	}()

	app, err = s.d.Store.GetApp(ctx, appID)
	if err != nil {
		return ports.App{}, false, err
	}
	if app.Phase() == ports.AppPendingDeletion {
		return s.checkPendingDelete(ctx, app)
	}
	holder := "studio-delete-" + newID()
	if err := s.leaseForDelete(ctx, c, app, holder); err != nil {
		return ports.App{}, false, err
	}
	defer func() {
		if err := s.d.Store.ReleaseLock(context.WithoutCancel(ctx), appID, holder); err != nil {
			s.d.Log.Error("releasing a deleted app's lease", "app", appID, "error", err)
		}
	}()

	d := ports.AppDeletion{RequestedBy: c.Username, RequestedAt: s.d.Now().UTC()}
	if app.Deletion != nil { // a delete that stopped: resume it
		d = *app.Deletion
		d.Error = ""
	}
	// From now on no session starts and nothing publishes.
	if err := s.d.Store.SetAppDeletion(ctx, appID, d); err != nil {
		return ports.App{}, false, err
	}
	app.Deletion = &d
	if sess, err := s.d.Store.ActiveSessionFor(ctx, appID); err == nil {
		s.endForDelete(sess)
	}
	fail := func(err error) (ports.App, bool, error) {
		d.Error = err.Error()
		if serr := s.d.Store.SetAppDeletion(context.WithoutCancel(ctx), appID, d); serr != nil {
			s.d.Log.Error("recording a stopped delete", "app", appID, "error", serr)
		}
		return ports.App{}, false, err
	}
	if err := s.removeObjects(ctx, c, app); err != nil {
		return fail(err)
	}
	rd, err := s.d.Git.DeleteRepo(ctx, repoOf(app))
	if errors.Is(err, ports.ErrNotFound) {
		// Nothing left to wait for.
		return app, true, s.forget(ctx, appID)
	}
	if err != nil {
		return fail(fmt.Errorf("marking the repository %s for deletion: %w", app.WebURL, err))
	}
	rd.MarkedAt = s.d.Now().UTC()
	d.Repo = &rd
	// The repository is marked now: record it even if the caller has gone,
	// or the app would stay deleting with no error.
	if err := s.d.Store.SetAppDeletion(context.WithoutCancel(ctx), appID, d); err != nil {
		return ports.App{}, false, err
	}
	// A host without delayed deletion may already have removed it.
	if gone, err := s.d.Git.RepoGone(ctx, rd); err == nil && gone {
		return app, true, s.forget(ctx, appID)
	}
	return app, false, nil
}

// checkPendingDelete is a repeated delete of an app pending deletion. It
// looks at the repository on the git host: one that is gone ends the delete,
// and one that someone restored is marked for deletion again, so the app does
// not stay pending until someone deletes the project by hand.
func (s *Service) checkPendingDelete(ctx context.Context, app ports.App) (ports.App, bool, error) {
	again, err := s.d.Git.MarkRepoAgain(ctx, *app.Deletion.Repo)
	if errors.Is(err, ports.ErrNotFound) {
		return app, true, s.forget(ctx, app.ID)
	}
	if err != nil {
		return ports.App{}, false, fmt.Errorf("checking the repository %s: %w", app.WebURL, err)
	}
	if !again {
		return app, false, nil
	}
	d := *app.Deletion
	rd := *d.Repo
	rd.MarkedAt = s.d.Now().UTC()
	d.Repo = &rd
	if err := s.d.Store.SetAppDeletion(context.WithoutCancel(ctx), app.ID, d); err != nil {
		return ports.App{}, false, err
	}
	s.d.Log.Info("app's repository was restored; marked it for deletion again", "app", app.ID)
	app.Deletion = &d
	return app, false, nil
}

// leaseForDelete takes the app's lease for holder. The caller's own session
// is ended to free it; another user's live session refuses the delete.
func (s *Service) leaseForDelete(ctx context.Context, c ports.Caller, app ports.App, holder string) error {
	lock, held, err := s.d.Store.AcquireLock(ctx, app.ID, holder, c.Username, deleteTTL, s.d.Now())
	if err != nil || held {
		return err
	}
	sess, err := s.d.Store.GetSession(ctx, lock.SessionID)
	if err != nil || sess.Owner != c.Username || c.Username == "" {
		return &LockedError{Owner: lock.Owner, ExpiresAt: lock.ExpiresAt}
	}
	s.endForDelete(sess)
	lock, held, err = s.d.Store.AcquireLock(ctx, app.ID, holder, c.Username, deleteTTL, s.d.Now())
	if err != nil {
		return err
	}
	if !held {
		return &LockedError{Owner: lock.Owner, ExpiresAt: lock.ExpiresAt}
	}
	return nil
}

// endForDelete ends a session of an app being deleted and frees its lease.
// Its workspace goes with the app's other objects. A session still starting
// in this process is cancelled first, and the delete waits for that start to
// return: otherwise the start could create the workspace after the delete
// has removed it.
func (s *Service) endForDelete(sess ports.Session) {
	s.cancelStart(sess.ID)
	s.stopSession(sess.ID)
	if sess.Status == ports.SessionStarting || sess.Status == ports.SessionActive {
		sess.Status = ports.SessionEnded
		if err := s.d.Store.UpdateSession(context.Background(), sess); err != nil && !errors.Is(err, ports.ErrSessionEnded) {
			s.d.Log.Error("ending a deleted app's session", "session", sess.ID, "error", err)
		}
		s.emit(sess.ID, "session.ended", map[string]any{"reason": "app_deleted"}, true)
	}
	if err := s.d.Store.ReleaseLock(context.Background(), sess.AppID, sess.ID); err != nil {
		s.d.Log.Error("releasing a deleted app's session", "session", sess.ID, "error", err)
	}
}

// cancelStart cancels the session start id when this process runs it, marks
// it as cancelled by a delete, and waits for it to return.
func (s *Service) cancelStart(id string) {
	s.mu.Lock()
	st := s.starting[id]
	if st != nil {
		st.appDeleted = true
		st.cancel()
	}
	s.mu.Unlock()
	if st == nil {
		return
	}
	select {
	case <-st.done:
	case <-time.After(endWait):
		s.d.Log.Warn("session start did not stop in time for a delete", "session", id)
	}
}

// removeObjects deletes, as the caller, what studio made for the app in its
// namespace: the workspace, then what publishing deployed, then the build.
func (s *Service) removeObjects(ctx context.Context, c ports.Caller, app ports.App) error {
	ref, image := app.Ref(), s.Image(app.Ref())
	if err := s.d.Preview.Destroy(ctx, c, ref); err != nil {
		return fmt.Errorf("deleting the workspace: %w", err)
	}
	if err := s.d.Runtime.Remove(ctx, c, ports.Deploy{Ref: ref, Repo: repoOf(app), Image: image, PreviousFunctions: app.Functions}); err != nil {
		return err
	}
	refs := s.d.Credentials.Refs()
	if err := s.d.Builder.Remove(ctx, c, ports.BuildSpec{Ref: ref, GitURL: app.CloneURL, OutputImage: image, CloneSecret: refs.Git, PushSecret: refs.Registry}); err != nil {
		return fmt.Errorf("deleting the image build: %w", err)
	}
	return nil
}

// forget removes the app from the store, with its sessions and publishes.
func (s *Service) forget(ctx context.Context, appID string) error {
	err := s.d.Store.DeleteApp(context.WithoutCancel(ctx), appID)
	if errors.Is(err, ports.ErrNotFound) {
		err = nil
	}
	s.accessMu.Lock()
	delete(s.access, appID)
	s.accessMu.Unlock()
	return err
}

// FinishDeletions forgets each app pending deletion whose repository the
// git host has removed, and returns how many it forgot. It needs no user:
// it only asks the git host, with studio's own token.
func (s *Service) FinishDeletions(ctx context.Context) (int, error) {
	apps, err := s.d.Store.AllApps(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, a := range apps {
		if a.Phase() != ports.AppPendingDeletion {
			continue
		}
		gone, err := s.d.Git.RepoGone(ctx, *a.Deletion.Repo)
		if err != nil {
			errs = append(errs, fmt.Errorf("app %s: %w", a.ID, err))
			continue
		}
		if !gone {
			continue
		}
		if err := s.forget(ctx, a.ID); err != nil {
			errs = append(errs, fmt.Errorf("app %s: %w", a.ID, err))
			continue
		}
		s.d.Log.Info("app deleted: its repository is gone", "app", a.ID)
		n++
	}
	return n, errors.Join(errs...)
}

// RunDeletions calls FinishDeletions every interval until ctx ends. It is
// the in-process job that ends apps' pending deletion.
func (s *Service) RunDeletions(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if _, err := s.FinishDeletions(ctx); err != nil && ctx.Err() == nil {
			s.d.Log.Warn("checking apps pending deletion", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// notDeleted refuses an app that is being deleted.
func notDeleted(app ports.App) error {
	if app.Phase() == ports.AppActive {
		return nil
	}
	return userErr(http.StatusConflict, "APP_DELETED", "the app %s is being deleted", app.Name)
}
