// Package session runs studio's apps and editing sessions: creating an app's
// repository, the one-session-per-app lease, rounds of the coding agent
// committed to the draft branch, and each session's event stream.
package session

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dana-team/studio/internal/config"
	"github.com/dana-team/studio/internal/manifest"
	"github.com/dana-team/studio/internal/ports"
)

// LockTTL is how long a session holds its app without a heartbeat.
const LockTTL = 2 * time.Minute

// startTTL is the lease of a session that is still starting: long enough to
// wait for its workspace (pulling the image, the preview's readyTimeout),
// so no one takes the app over mid-start. Activation shortens it to LockTTL.
const startTTL = 15 * time.Minute

// endWait bounds how long ending a session waits for its round to stop.
const endWait = 30 * time.Second

// Error is a refusal meant for the user, with its HTTP status.
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

func userErr(status int, code, format string, a ...any) *Error {
	return &Error{Status: status, Code: code, Message: fmt.Sprintf(format, a...)}
}

// LockedError: another user's session holds the app.
type LockedError struct {
	Owner     string
	ExpiresAt time.Time
}

func (e *LockedError) Error() string {
	return fmt.Sprintf("%s is editing this app (until %s unless they keep working)", e.Owner, e.ExpiresAt.UTC().Format(time.RFC3339))
}

// Deps are the ports the service uses.
type Deps struct {
	Config   *config.Config
	Store    ports.Store
	Git      ports.GitProvider
	Access   ports.AccessSync
	Template ports.Template
	Preview  ports.PreviewProvider
	Model    ports.ModelProvider
	// Publishing.
	Builder     ports.Builder
	Runtime     ports.Runtime
	Credentials ports.CredentialProvider
	Prereqs     Prereqs
	Log         *slog.Logger
	Now         func() time.Time
	// RoundsFrom holds back rounds until then: another studio process may
	// still be stopping its own (internal/instance).
	RoundsFrom time.Time
}

// Service implements apps and sessions.
type Service struct {
	d      Deps
	bus    *bus
	emitMu sync.Mutex

	mu      sync.Mutex
	running map[string]*runningRound // by session id
	logs    map[string]context.CancelFunc
	trees   map[string]cachedTree
	closed  bool
	// starting holds this process's session starts, by session id; starts
	// counts them, for Close.
	starting map[string]*start
	starts   sync.WaitGroup
	// publishing holds the apps with a publish or sync in progress;
	// deleting those with a delete in progress.
	publishing map[string]bool
	deleting   map[string]bool

	// access caches each app's login rules (AppAccess), by app id.
	accessMu sync.Mutex
	access   map[string]cachedAccess
}

type cachedAccess struct {
	auth    manifest.Auth
	expires time.Time
}

// start is one session start in progress in this process.
type start struct {
	cancel context.CancelFunc
	// done is closed once the start has returned and cleaned up after itself.
	done chan struct{}
	// appDeleted is set when a delete of the app cancelled the start.
	appDeleted bool
}

type runningRound struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// New builds the service.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Service{d: d, bus: newBus(), running: map[string]*runningRound{}, starting: map[string]*start{}, logs: map[string]context.CancelFunc{}, trees: map[string]cachedTree{},
		access: map[string]cachedAccess{}, publishing: map[string]bool{}, deleting: map[string]bool{}}
}

// Close cancels session starts, running rounds and log forwarding, and waits
// for the starts and rounds to clean up.
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	waits := make([]chan struct{}, 0, len(s.running))
	for _, r := range s.running {
		r.cancel()
		waits = append(waits, r.done)
	}
	for _, st := range s.starting {
		st.cancel()
	}
	for id, stop := range s.logs {
		stop()
		delete(s.logs, id)
	}
	s.mu.Unlock()
	for _, w := range waits {
		<-w
	}
	s.starts.Wait()
}

func repoOf(a ports.App) ports.Repo {
	return ports.Repo{Ref: a.Ref(), CloneURL: a.CloneURL, WebURL: a.WebURL}
}

// authorLookup is implemented by git providers that know their users.
type authorLookup interface {
	AuthorFor(ctx context.Context, username string) (ports.Author, error)
}

func (s *Service) author(ctx context.Context, c ports.Caller) ports.Author {
	if l, ok := s.d.Git.(authorLookup); ok {
		a, err := l.AuthorFor(ctx, c.Username)
		if err == nil {
			return a
		}
		s.d.Log.Warn("looking up commit author", "user", c.Username, "error", err)
		if a.Email != "" {
			return a
		}
	}
	return ports.Author{Username: c.Username, Name: c.Username, Email: c.Username + "@users.noreply.studio"}
}

func newID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// dataID names a new app's data directory: the repository's id on the git
// host, so an app adopted from its repository finds its data again while a
// new repository of a deleted app's name gets a new directory; a random id
// when the host gave none.
func dataID(repo ports.Repo) string {
	if repoIDChars.MatchString(repo.ID) {
		return repo.ID
	}
	return newID()
}

var repoIDChars = regexp.MustCompile(`^[a-zA-Z0-9]{1,64}$`)

// ── apps ──

var appName = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,38}[a-z0-9])?$`)

func (s *Service) checkName(cluster, ns, name string) (config.Cluster, error) {
	cl, ok := s.d.Config.Cluster(cluster)
	if !ok {
		return cl, userErr(http.StatusNotFound, "NOT_FOUND", "unknown cluster %q", cluster)
	}
	if !appName.MatchString(name) {
		return cl, userErr(http.StatusBadRequest, "INVALID_NAME", "an app name is 1 to 40 lowercase letters, digits and dashes, starting with a letter and not ending with a dash")
	}
	if strings.HasPrefix(name, "studio-") {
		return cl, userErr(http.StatusBadRequest, "INVALID_NAME", "app names starting with studio- are reserved for studio's own resources")
	}
	for _, host := range []string{cl.AppHost(name, ns), cl.WorkspaceHost(name, ns)} {
		for _, label := range strings.Split(host, ".") {
			if len(label) > 63 {
				return cl, userErr(http.StatusBadRequest, "INVALID_NAME", "the app's hostname %s would have a part longer than 63 characters; choose a shorter name", host)
			}
		}
	}
	return cl, nil
}

// CreateApp creates the app's repository (or adopts an existing studio app),
// its draft branch, syncs repository access, and records the app. Access
// sync problems are returned as warnings.
func (s *Service) CreateApp(ctx context.Context, c ports.Caller, cluster, ns, name string) (ports.App, []string, error) {
	if _, err := s.checkName(cluster, ns, name); err != nil {
		return ports.App{}, nil, err
	}
	ref := ports.RepoRef{Cluster: cluster, Namespace: ns, App: name}
	if existing, err := s.d.Store.GetApp(ctx, ref.ID()); err == nil {
		if existing.Phase() != ports.AppActive {
			// Its repository still exists until the git host removes it.
			return ports.App{}, nil, userErr(http.StatusConflict, "APP_PENDING_DELETION",
				"the app %s is being deleted; its name is free again once its repository is gone (GitLab keeps it for its deletion delay)", name)
		}
		return ports.App{}, nil, fmt.Errorf("app %s: %w", ref.ID(), ports.ErrExists)
	} else if !errors.Is(err, ports.ErrNotFound) {
		return ports.App{}, nil, err
	}
	// A Capp or ImageBuild of this name that is not this app's is never
	// taken over; refuse before the repository is created.
	refs, image := s.d.Credentials.Refs(), s.Image(ref)
	if err := s.d.Builder.Check(ctx, c, ports.BuildSpec{Ref: ref, OutputImage: image, CloneSecret: refs.Git, PushSecret: refs.Registry}); err != nil {
		return ports.App{}, nil, deployErr(err)
	}
	if err := s.d.Runtime.Check(ctx, c, ports.Deploy{Ref: ref, Image: image}); err != nil {
		return ports.App{}, nil, deployErr(err)
	}
	repo, _, err := s.d.Git.EnsureRepo(ctx, ref)
	if errors.Is(err, ports.ErrRepoPendingDeletion) {
		return ports.App{}, nil, userErr(http.StatusConflict, "REPO_PENDING_DELETION",
			"the repository for %s is marked for deletion in GitLab; choose another name, or restore the project in GitLab first", name)
	}
	if err != nil {
		return ports.App{}, nil, err
	}
	tree, _, err := s.d.Git.ReadTree(ctx, repo, ports.BranchMain)
	switch {
	case errors.Is(err, ports.ErrBranchNotFound):
		tree, err = s.d.Template.Skeleton(name)
		if err != nil {
			return ports.App{}, nil, err
		}
		if _, err := s.d.Git.Commit(ctx, repo, ports.BranchMain, "", ports.Changes{Write: tree}, s.author(ctx, c),
			"studio: create "+name+" from template "+s.d.Template.ID()+" "+s.d.Template.Version()); err != nil {
			return ports.App{}, nil, err
		}
	case err != nil:
		return ports.App{}, nil, err
	}
	m, err := manifest.Parse(tree["rcs-app.yaml"])
	if tree["rcs-app.yaml"] == nil {
		return ports.App{}, nil, userErr(http.StatusConflict, "NOT_AN_APP", "the repository %s already has a main branch without rcs-app.yaml; it is not a studio app", repo.WebURL)
	}
	if err != nil {
		return ports.App{}, nil, userErr(http.StatusConflict, "NOT_AN_APP", "the repository %s has an invalid rcs-app.yaml: %v", repo.WebURL, err)
	}
	if err := s.d.Git.CreateBranch(ctx, repo, ports.BranchDraft, ports.BranchMain); err != nil {
		return ports.App{}, nil, err
	}
	var warnings []string
	if rep, err := s.d.Access.Sync(ctx, c, ref); err != nil {
		warnings = append(warnings, "repository access was not synced: "+err.Error())
	} else {
		warnings = append(warnings, rep.Warnings...)
	}
	app := ports.App{
		ID: ref.ID(), Cluster: cluster, Namespace: ns, Name: name, CloneURL: repo.CloneURL, WebURL: repo.WebURL,
		Template: m.Spec.Template.Name, TemplateVersion: m.Spec.Template.Version, CreatedBy: c.Username, CreatedAt: s.d.Now().UTC(),
		DataID: dataID(repo),
	}
	for _, f := range m.Spec.Functions {
		app.Functions = append(app.Functions, f.Name)
	}
	if err := s.d.Store.CreateApp(ctx, app); err != nil {
		return ports.App{}, nil, err
	}
	return app, warnings, nil
}

// ListApps lists the namespace's apps; the API has checked namespace access.
func (s *Service) ListApps(ctx context.Context, c ports.Caller, cluster, ns string) ([]ports.App, error) {
	return s.d.Store.ListApps(ctx, cluster, ns)
}

// GetApp returns one app; the API has checked namespace access.
func (s *Service) GetApp(ctx context.Context, c ports.Caller, id string) (ports.App, error) {
	return s.d.Store.GetApp(ctx, id)
}

// ── sessions ──

// owned returns the session when the caller owns it, else ErrNotFound.
func (s *Service) owned(ctx context.Context, c ports.Caller, id string) (ports.Session, error) {
	sess, err := s.d.Store.GetSession(ctx, id)
	if err != nil {
		return ports.Session{}, err
	}
	if sess.Owner != c.Username || c.Username == "" {
		return ports.Session{}, ports.ErrNotFound
	}
	return sess, nil
}

func (s *Service) active(ctx context.Context, c ports.Caller, id string) (ports.Session, ports.App, error) {
	sess, err := s.owned(ctx, c, id)
	if err != nil {
		return sess, ports.App{}, err
	}
	if sess.Status != ports.SessionActive {
		return sess, ports.App{}, userErr(http.StatusConflict, "SESSION_NOT_ACTIVE", "this session is %s; start a new one", sess.Status)
	}
	app, err := s.d.Store.GetApp(ctx, sess.AppID)
	return sess, app, err
}

// GetSession returns the caller's session.
func (s *Service) GetSession(ctx context.Context, c ports.Caller, id string) (ports.Session, error) {
	return s.owned(ctx, c, id)
}

// Rounds lists the caller's session's rounds.
func (s *Service) Rounds(ctx context.Context, c ports.Caller, id string) ([]ports.Round, error) {
	if _, err := s.owned(ctx, c, id); err != nil {
		return nil, err
	}
	return s.d.Store.ListRounds(ctx, id)
}

// StartSession starts an editing session, or returns the caller's own
// active one (reattached). Another user's live session gives *LockedError.
// A start that is cancelled, by ctx or by Close, fails and frees the app.
func (s *Service) StartSession(ctx context.Context, c ports.Caller, appID string) (ports.Session, bool, error) {
	shuttingDown := userErr(http.StatusServiceUnavailable, "SHUTTING_DOWN", "studio is restarting; start the session again in a moment")
	id := newID()
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ports.Session{}, false, shuttingDown
	}
	st := &start{cancel: cancel, done: make(chan struct{})}
	s.starting[id] = st
	s.starts.Add(1)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.starting, id)
		s.mu.Unlock()
		close(st.done)
		s.starts.Done()
	}()
	sess, reattached, err := s.startSession(sctx, c, appID, id)
	s.mu.Lock()
	appDeleted := st.appDeleted
	s.mu.Unlock()
	switch {
	case appDeleted: // cancelled by a delete of the app (cancelStart)
		return ports.Session{}, false, userErr(http.StatusConflict, "APP_DELETED", "the app was deleted while your session was starting")
	case err != nil && sctx.Err() != nil && ctx.Err() == nil: // cancelled by Close
		err = shuttingDown
	}
	return sess, reattached, err
}

func (s *Service) startSession(ctx context.Context, c ports.Caller, appID, id string) (ports.Session, bool, error) {
	app, err := s.d.Store.GetApp(ctx, appID)
	if err != nil {
		return ports.Session{}, false, err
	}
	if err := notDeleted(app); err != nil {
		return ports.Session{}, false, err
	}
	now := s.d.Now()
	existing, err := s.d.Store.ActiveSessionFor(ctx, appID)
	switch {
	case err == nil && existing.Owner == c.Username && existing.Status == ports.SessionActive:
		if _, held, err := s.d.Store.AcquireLock(ctx, appID, existing.ID, c.Username, LockTTL, now); err != nil {
			return ports.Session{}, false, err
		} else if held {
			existing.LastSeen = now
			if err := s.d.Store.UpdateSession(ctx, existing); err != nil {
				return ports.Session{}, false, err
			}
			s.startLogs(existing, app)
			return existing, true, nil
		}
	case err == nil && s.orphanStart(ctx, existing):
		s.failStart(existing)
		existing = ports.Session{}
	case err != nil && !errors.Is(err, ports.ErrNotFound):
		return ports.Session{}, false, err
	}

	sess := ports.Session{ID: id, AppID: appID, Owner: c.Username, Status: ports.SessionStarting, CreatedAt: now, LastSeen: now}
	lock, held, err := s.d.Store.AcquireLock(ctx, appID, sess.ID, c.Username, startTTL, now)
	if err != nil {
		return ports.Session{}, false, err
	}
	if !held {
		return ports.Session{}, false, &LockedError{Owner: lock.Owner, ExpiresAt: lock.ExpiresAt}
	}
	if existing.ID != "" {
		s.endTakenOver(existing)
	}
	if err := s.d.Store.CreateSession(ctx, sess); err != nil {
		_ = s.d.Store.ReleaseLock(context.Background(), appID, sess.ID)
		return ports.Session{}, false, err
	}
	conflicts, err := s.prepare(ctx, c, &sess, app)
	if errors.Is(err, ports.ErrSessionEnded) {
		return ports.Session{}, false, userErr(http.StatusConflict, "TAKEN_OVER", "another user took this app over while your session was starting")
	}
	if err != nil {
		s.failStart(sess)
		return ports.Session{}, false, err
	}
	s.emit(sess.ID, "session.started", map[string]any{"appId": appID, "draftHead": sess.DraftHead}, true)
	s.startLogs(sess, app)
	if len(conflicts) > 0 {
		s.emit(sess.ID, "session.conflict", map[string]any{"files": conflicts}, true)
		req := "Resolve the git merge conflict markers in: " + strings.Join(conflicts, ", ") +
			". Keep the intent of both sides, remove every <<<<<<<, ======= and >>>>>>> line, and make the checks pass."
		if _, err := s.startRound(c, sess, req); err != nil {
			s.d.Log.Error("starting the conflict round", "session", sess.ID, "error", err)
		}
	}
	return sess, false, nil
}

// failStart marks a start as failed and frees its app. It does not use the
// start's context, which may be what ended it.
func (s *Service) failStart(sess ports.Session) {
	sess.Status = ports.SessionFailed
	if err := s.d.Store.UpdateSession(context.Background(), sess); err != nil {
		s.d.Log.Error("recording a failed session start", "session", sess.ID, "error", err)
	}
	if err := s.d.Store.ReleaseLock(context.Background(), sess.AppID, sess.ID); err != nil {
		s.d.Log.Error("releasing a failed session's app", "session", sess.ID, "error", err)
	}
}

// orphanStart reports that sess is a start left behind by an earlier studio
// process that was killed: nothing will finish it. Until RoundsFrom that
// process may still be running it.
func (s *Service) orphanStart(ctx context.Context, sess ports.Session) bool {
	if sess.Status != ports.SessionStarting || s.d.Now().Before(s.d.RoundsFrom) {
		return false
	}
	s.mu.Lock()
	_, here := s.starting[sess.ID]
	s.mu.Unlock()
	if here {
		return false
	}
	// It may have been this process's, and have finished since sess was read.
	cur, err := s.d.Store.GetSession(ctx, sess.ID)
	return err == nil && cur.Status == ports.SessionStarting
}

// prepare merges main into the draft, starts the workspace and uploads the tree.
func (s *Service) prepare(ctx context.Context, c ports.Caller, sess *ports.Session, app ports.App) ([]string, error) {
	repo := repoOf(app)
	mr, err := s.d.Git.Merge(ctx, repo, ports.BranchMain, ports.BranchDraft, s.author(ctx, c), "studio: merge main into "+ports.BranchDraft, true)
	if err != nil {
		return nil, err
	}
	ws, err := s.d.Preview.Ensure(ctx, c, ports.WorkspaceSpec{Ref: app.Ref(), Owner: c})
	if err != nil {
		return nil, err
	}
	tree, head, err := s.d.Git.ReadTree(ctx, repo, ports.BranchDraft)
	if err != nil {
		return nil, err
	}
	s.cacheTree(sess.ID, head, tree)
	if err := s.d.Preview.Agent(ws).PutTree(ctx, tree); err != nil {
		return nil, fmt.Errorf("uploading the app to its workspace: %w", err)
	}
	sess.WorkspaceURL, sess.WorkspaceToken, sess.DraftHead = ws.URL, ws.Token, head
	sess.Status, sess.LastSeen = ports.SessionActive, s.d.Now()
	if err := s.d.Store.UpdateSession(ctx, *sess); err != nil {
		return nil, err
	}
	// From now on the heartbeat keeps the lease.
	if _, held, err := s.d.Store.AcquireLock(ctx, app.ID, sess.ID, sess.Owner, LockTTL, s.d.Now()); err != nil {
		return nil, err
	} else if !held {
		return nil, ports.ErrSessionEnded
	}
	return mr.Conflicts, nil
}

// endTakenOver ends a session whose lease another user took after it expired.
func (s *Service) endTakenOver(old ports.Session) {
	s.stopSession(old.ID)
	old.Status = ports.SessionEnded
	if err := s.d.Store.UpdateSession(context.Background(), old); err != nil {
		s.d.Log.Error("ending a taken-over session", "session", old.ID, "error", err)
	}
	s.emit(old.ID, "session.ended", map[string]any{"reason": "taken_over"}, true)
}

// stopSession cancels the session's round, waits for it and stops its logs.
func (s *Service) stopSession(id string) {
	s.mu.Lock()
	r := s.running[id]
	if stop := s.logs[id]; stop != nil {
		stop()
		delete(s.logs, id)
	}
	delete(s.trees, id)
	s.mu.Unlock()
	if r != nil {
		r.cancel()
		select {
		case <-r.done:
		case <-time.After(endWait):
			s.d.Log.Warn("round did not stop in time", "session", id)
		}
	}
}

// Heartbeat renews the session's lease. A session whose lease another user
// took is ended, and the caller gets *LockedError.
func (s *Service) Heartbeat(ctx context.Context, c ports.Caller, id string) (ports.Lock, error) {
	sess, _, err := s.active(ctx, c, id)
	if err != nil {
		return ports.Lock{}, err
	}
	now := s.d.Now()
	lock, held, err := s.d.Store.AcquireLock(ctx, sess.AppID, sess.ID, c.Username, LockTTL, now)
	if err != nil {
		return ports.Lock{}, err
	}
	if !held {
		s.endTakenOver(sess)
		return ports.Lock{}, &LockedError{Owner: lock.Owner, ExpiresAt: lock.ExpiresAt}
	}
	sess.LastSeen = now
	return lock, s.d.Store.UpdateSession(ctx, sess)
}

// EndSession stops the round, deletes the workspace and frees the app.
func (s *Service) EndSession(ctx context.Context, c ports.Caller, id string) error {
	sess, err := s.owned(ctx, c, id)
	if err != nil {
		return err
	}
	if sess.Status == ports.SessionEnded {
		return nil
	}
	s.stopSession(id)
	data := map[string]any{"reason": "ended"}
	if app, err := s.d.Store.GetApp(ctx, sess.AppID); err == nil {
		if err := s.d.Preview.Destroy(ctx, c, app.Ref()); err != nil {
			s.d.Log.Error("deleting a workspace", "session", id, "error", err)
			data["workspaceError"] = err.Error()
		}
	}
	sess.Status = ports.SessionEnded
	if err := s.d.Store.UpdateSession(ctx, sess); err != nil {
		return err
	}
	if err := s.d.Store.ReleaseLock(ctx, sess.AppID, id); err != nil {
		return err
	}
	s.emit(id, "session.ended", data, true)
	return nil
}

// ExpireSession ends a session abandoned without a heartbeat (the
// workspace-cleanup job), as the service caller svc. It reports whether it
// ended the session.
//
// Workspaces are one per app, so it first takes the app's lease under its
// own holder: a session whose lease is still live is left alone, and a
// session that lost the app to another session is ended without touching
// the workspace, which is the other session's now.
func (s *Service) ExpireSession(ctx context.Context, svc ports.Caller, x ports.Session, now time.Time) (bool, error) {
	sess, err := s.d.Store.GetSession(ctx, x.ID)
	if err != nil {
		return false, err
	}
	if sess.Status != ports.SessionStarting && sess.Status != ports.SessionActive {
		return false, nil
	}
	holder := "studio-expire-" + sess.ID
	lock, held, err := s.d.Store.AcquireLock(ctx, sess.AppID, holder, "studio", endWait+time.Minute, now)
	if err != nil {
		return false, err
	}
	if !held && lock.SessionID == sess.ID {
		return false, nil // its lease is live
	}
	data := map[string]any{"reason": "expired"}
	if held {
		defer func() {
			if err := s.d.Store.ReleaseLock(context.WithoutCancel(ctx), sess.AppID, holder); err != nil {
				s.d.Log.Error("releasing an expired session's app", "session", sess.ID, "error", err)
			}
		}()
		app, err := s.d.Store.GetApp(ctx, sess.AppID)
		if err != nil {
			return false, err
		}
		s.stopSession(sess.ID)
		if err := s.d.Preview.Destroy(ctx, svc, app.Ref()); err != nil {
			// Left as it is, so the next run tries again.
			return false, fmt.Errorf("deleting the workspace of %s: %w", app.ID, err)
		}
	} else {
		s.stopSession(sess.ID)
	}
	sess.Status = ports.SessionEnded
	if err := s.d.Store.UpdateSession(ctx, sess); err != nil {
		if errors.Is(err, ports.ErrSessionEnded) {
			return false, nil // ended meanwhile
		}
		return false, err
	}
	s.emit(sess.ID, "session.ended", data, true)
	return true, nil
}

func (s *Service) workspace(sess ports.Session, app ports.App) ports.Workspace {
	return ports.Workspace{Ref: app.Ref(), URL: sess.WorkspaceURL, Token: sess.WorkspaceToken}
}

// PreviewLink returns a fresh one-time login link to the session's preview.
func (s *Service) PreviewLink(ctx context.Context, c ports.Caller, id string) (string, error) {
	sess, app, err := s.active(ctx, c, id)
	if err != nil {
		return "", err
	}
	return s.d.Preview.Agent(s.workspace(sess, app)).PreviewLink(ctx)
}

// Files lists the session's files: the draft plus its uncommitted changes.
func (s *Service) Files(ctx context.Context, c ports.Caller, id string) ([]string, error) {
	tree, err := s.sessionTree(ctx, c, id)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(tree))
	for p := range tree {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	return paths, nil
}

// File returns one of the session's files.
func (s *Service) File(ctx context.Context, c ports.Caller, id, path string) ([]byte, error) {
	tree, err := s.sessionTree(ctx, c, id)
	if err != nil {
		return nil, err
	}
	b, ok := tree[path]
	if !ok {
		return nil, ports.ErrNotFound
	}
	return b, nil
}

// sessionTree is an active session's tree. An ended session is refused: it
// would read the live draft branch with studio's own credentials.
func (s *Service) sessionTree(ctx context.Context, c ports.Caller, id string) (ports.FileTree, error) {
	sess, app, err := s.active(ctx, c, id)
	if err != nil {
		return nil, err
	}
	return s.draftTree(ctx, sess, app)
}

// SessionApp returns the app of the caller's session, for the API's
// namespace access check.
func (s *Service) SessionApp(ctx context.Context, c ports.Caller, id string) (ports.App, error) {
	sess, err := s.owned(ctx, c, id)
	if err != nil {
		return ports.App{}, err
	}
	return s.d.Store.GetApp(ctx, sess.AppID)
}

// startLogs forwards the workspace's dev-server log lines as transient
// preview.log events until the session stops.
func (s *Service) startLogs(sess ports.Session, app ports.App) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.logs[sess.ID] != nil {
		return
	}
	ctx, stop := context.WithCancel(context.Background())
	s.logs[sess.ID] = stop
	ag := s.d.Preview.Agent(s.workspace(sess, app))
	go func() {
		for {
			err := ag.Logs(ctx, func(line string) {
				s.emit(sess.ID, "preview.log", map[string]string{"line": line}, false)
			})
			if ctx.Err() != nil {
				return
			}
			s.d.Log.Debug("workspace log stream ended", "session", sess.ID, "error", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
		}
	}()
}

// appAccessTTL: an app's login rules are read from main at most this often.
const appAccessTTL = time.Minute

// AppAccess is the app and its login rules (spec.auth of main's
// rcs-app.yaml, the published version) for the login broker.
func (s *Service) AppAccess(ctx context.Context, appID string) (ports.App, manifest.Auth, error) {
	app, err := s.d.Store.GetApp(ctx, appID)
	if err != nil {
		return ports.App{}, manifest.Auth{}, err
	}
	if app.Phase() != ports.AppActive {
		return ports.App{}, manifest.Auth{}, ports.ErrNotFound
	}
	// App users far outnumber editors, and a git read fetches the whole
	// repository under the git adapter's few slots: the rules are read at
	// most once per appAccessTTL, so a change to them applies within it.
	now := s.d.Now()
	s.accessMu.Lock()
	c, ok := s.access[appID]
	s.accessMu.Unlock()
	if ok && now.Before(c.expires) {
		return app, c.auth, nil
	}
	tree, _, err := s.d.Git.ReadTree(ctx, repoOf(app), ports.BranchMain)
	if err != nil {
		return ports.App{}, manifest.Auth{}, err
	}
	m, err := manifest.Parse(tree["rcs-app.yaml"])
	if err != nil {
		return ports.App{}, manifest.Auth{}, fmt.Errorf("app %s: main's rcs-app.yaml: %w", appID, err)
	}
	s.accessMu.Lock()
	for id, x := range s.access { // drop expired entries
		if !now.Before(x.expires) {
			delete(s.access, id)
		}
	}
	s.access[appID] = cachedAccess{auth: m.Spec.Auth, expires: now.Add(appAccessTTL)}
	s.accessMu.Unlock()
	return app, m.Spec.Auth, nil
}
