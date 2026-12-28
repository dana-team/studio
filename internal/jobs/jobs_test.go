package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/dana-team/studio/internal/adapters/store/sqlite"
	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/config"
	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/ports/portstest"
	"github.com/dana-team/studio/internal/session"
)

var (
	ctx   = context.Background()
	alice = ports.Caller{Token: "t-alice", Username: "alice"}
	bob   = ports.Caller{Token: "t-bob", Username: "bob"}
	svc   = ports.Caller{Token: "t-service", Username: "system:serviceaccount:rcs-studio:studio-jobs"}
)

type staticCred struct{}

func (staticCred) Caller(context.Context) (ports.Caller, error) { return svc, nil }

type env struct {
	sessions *session.Service
	store    ports.Store
	access   *portstest.AccessSync
	preview  *portstest.Preview
	builder  *portstest.Builder
	runtime  *portstest.Runtime
	runner   *Runner
	mu       sync.Mutex
	now      time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := sqlite.Open(sqlite.Options{Path: filepath.Join(t.TempDir(), "studio.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	cfg := &config.Config{Clusters: []config.Cluster{{
		Name: "c1", AppHostname: "{app}-{namespace}.apps.example.com", WorkspaceHostname: "studio-ws-{app}-{namespace}.apps.example.com",
	}}}
	cfg.Registry.Host, cfg.Registry.Project = "registry.example.com", "rcs-apps"
	e := &env{store: st, access: &portstest.AccessSync{}, preview: portstest.NewPreview(), builder: &portstest.Builder{}, runtime: &portstest.Runtime{},
		now: time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)}
	clock := func() time.Time { e.mu.Lock(); defer e.mu.Unlock(); return e.now }
	e.sessions = session.New(session.Deps{Config: cfg, Store: st, Git: portstest.NewGit(), Access: e.access, Template: portstest.Template{},
		Preview: e.preview, Model: &portstest.Model{}, Builder: e.builder, Runtime: e.runtime, Credentials: portstest.Credentials{}, Now: clock})
	t.Cleanup(e.sessions.Close)
	e.runner = &Runner{Sessions: e.sessions, Store: st, Access: e.access, Credential: staticCred{}, IdleTimeout: 15 * time.Minute, Now: clock}
	return e
}

func (e *env) advance(d time.Duration) { e.mu.Lock(); e.now = e.now.Add(d); e.mu.Unlock() }

func (e *env) app(t *testing.T, name string) ports.App {
	t.Helper()
	a, _, err := e.sessions.CreateApp(ctx, alice, "c1", "ns1", name)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// activeSession starts a session and waits until its workspace is up.
func (e *env) activeSession(t *testing.T, appID string) ports.Session {
	t.Helper()
	s, _, err := e.sessions.StartSession(ctx, alice, appID)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got, _ := e.store.GetSession(ctx, s.ID); got.Status == ports.SessionActive {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("session %s did not become active", s.ID)
	return ports.Session{}
}

func (e *env) status(t *testing.T, id string) string {
	t.Helper()
	s, err := e.store.GetSession(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return s.Status
}

func TestWorkspaceCleanup_ExpiresOnlyStale(t *testing.T) {
	e := newEnv(t)
	stale, held, fresh := e.app(t, "stale"), e.app(t, "held"), e.app(t, "fresh")
	sStale, sHeld, sFresh := e.activeSession(t, stale.ID), e.activeSession(t, held.ID), e.activeSession(t, fresh.ID)

	e.advance(19 * time.Minute)
	// held: its lease was renewed (a heartbeat whose LastSeen write was lost).
	if _, ok, err := e.store.AcquireLock(ctx, held.ID, sHeld.ID, "alice", session.LockTTL, e.now); !ok || err != nil {
		t.Fatalf("renew: %v %v", ok, err)
	}
	if _, err := e.sessions.Heartbeat(ctx, alice, sFresh.ID); err != nil {
		t.Fatal(err)
	}
	e.advance(time.Minute)

	rep, err := e.runner.Run(ctx, WorkspaceCleanup)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Job != WorkspaceCleanup || rep.Done != 1 || rep.Skipped != 1 || rep.Failed != 0 {
		t.Fatalf("report %+v", rep)
	}
	if !slices.Equal(e.preview.Destroyed, []ports.RepoRef{stale.Ref()}) || len(e.preview.DestroyedBy) != 1 || !isSvc(e.preview.DestroyedBy[0]) {
		t.Fatalf("destroyed %v by %v", e.preview.Destroyed, e.preview.DestroyedBy)
	}
	if got := e.status(t, sStale.ID); got != ports.SessionEnded {
		t.Fatalf("stale session %s", got)
	}
	evs, _ := e.store.EventsAfter(ctx, sStale.ID, 0)
	last := evs[len(evs)-1]
	var data struct{ Reason string }
	_ = json.Unmarshal(last.Data, &data)
	if last.Type != "session.ended" || data.Reason != "expired" {
		t.Fatalf("last event %s %s", last.Type, last.Data)
	}
	if e.status(t, sHeld.ID) != ports.SessionActive || e.status(t, sFresh.ID) != ports.SessionActive {
		t.Fatal("a session with a live lease or a recent heartbeat was touched")
	}
	// The app is free: bob starts at once.
	if _, _, err := e.sessions.StartSession(ctx, bob, stale.ID); err != nil {
		t.Fatalf("app still locked: %v", err)
	}
}

func TestWorkspaceCleanup_SessionThatLostItsAppKeepsTheWorkspace(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	old := e.activeSession(t, a.ID)
	e.advance(20 * time.Minute)
	// Bob took the app over; the workspace (one per app) is his session's now.
	if _, ok, err := e.store.AcquireLock(ctx, a.ID, "bobs-session", "bob", session.LockTTL, e.now); !ok || err != nil {
		t.Fatalf("takeover: %v %v", ok, err)
	}
	rep, err := e.runner.Run(ctx, WorkspaceCleanup)
	if err != nil || rep.Done != 1 {
		t.Fatalf("report %+v %v", rep, err)
	}
	if len(e.preview.Destroyed) != 0 {
		t.Fatal("deleted the workspace another session uses")
	}
	if e.status(t, old.ID) != ports.SessionEnded {
		t.Fatal("the stale session was not ended")
	}
	if l, ok, _ := e.store.AcquireLock(ctx, a.ID, "probe", "x", time.Minute, e.now); ok || l.SessionID != "bobs-session" {
		t.Fatalf("bob's lock was touched: %+v", l)
	}
}

func TestAccessSync_EveryAppAsService(t *testing.T) {
	e := newEnv(t)
	a, b := e.app(t, "a"), e.app(t, "b")
	before := len(e.access.Calls)
	rep, err := e.runner.Run(ctx, AccessSync)
	if err != nil || rep.Done != 2 || rep.Failed != 0 {
		t.Fatalf("report %+v %v", rep, err)
	}
	refs, callers := e.access.Calls[before:], e.access.Callers[before:]
	slices.SortFunc(refs, func(x, y ports.RepoRef) int { return cmpStr(x.App, y.App) })
	if !slices.Equal(refs, []ports.RepoRef{a.Ref(), b.Ref()}) {
		t.Fatalf("synced %v", refs)
	}
	for _, c := range callers {
		if !isSvc(c) {
			t.Fatalf("synced as %+v, want the service caller", c)
		}
	}
}

func TestAccessSync_FailureIsCountedAndReported(t *testing.T) {
	e := newEnv(t)
	e.app(t, "a")
	e.access.Err = errors.New("gitlab is down")
	rep, err := e.runner.Run(ctx, AccessSync)
	if err != nil || rep.Failed != 1 || len(rep.Errors) != 1 {
		t.Fatalf("report %+v %v", rep, err)
	}
}

func isSvc(c ports.Caller) bool { return c.Token == svc.Token && c.Username == svc.Username }

func cmpStr(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func TestPublishTracking_AdvancesUnfinished(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	p := ports.Publish{ID: "p1", AppID: a.ID, Kind: "publish", CommitSHA: "abc123", Phase: ports.PublishBuilding, StartedBy: "alice", StartedAt: e.now, UpdatedAt: e.now}
	done := ports.Publish{ID: "p0", AppID: "c1/ns1/other", Kind: "publish", CommitSHA: "old", Phase: ports.PublishLive, StartedAt: e.now, UpdatedAt: e.now}
	for _, x := range []ports.Publish{done, p} {
		if err := e.store.CreatePublish(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	e.builder.Statuses = []ports.BuildStatus{{Observed: true, Revision: "abc123", Phase: ports.BuildSucceeded, LatestImage: "registry.example.com/rcs-apps/c1/ns1/shop:abc123"}}
	e.runtime.Statuses = []ports.RuntimeStatus{{Ready: true, ImageResolved: true}}
	rep, err := e.runner.Run(ctx, PublishTracking)
	if err != nil || rep.Done != 1 || rep.Failed != 0 {
		t.Fatalf("report %+v %v", rep, err)
	}
	got, _ := e.store.GetPublish(ctx, "p1")
	if got.Phase != ports.PublishLive {
		t.Fatalf("phase %s (%s)", got.Phase, got.Message)
	}
}

func TestRun_UnknownJob(t *testing.T) {
	e := newEnv(t)
	if _, err := e.runner.Run(ctx, "nope"); !errors.Is(err, ErrUnknownJob) {
		t.Fatalf("err %v", err)
	}
}

func TestRun_CredentialFailureFailsTheRun(t *testing.T) {
	e := newEnv(t)
	e.runner.Credential = failingCred{}
	if _, err := e.runner.Run(ctx, AccessSync); err == nil {
		t.Fatal("want an error")
	}
}

type failingCred struct{}

func (failingCred) Caller(context.Context) (ports.Caller, error) {
	return ports.Caller{}, errors.New("login refused")
}

// ── credentials ──

type fakeBackend struct {
	mu      sync.Mutex
	logins  int
	whoamis int
	now     func() time.Time
}

func (f *fakeBackend) PasswordLogin(ctx context.Context, user, password string) (cappbackend.TokenPair, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if user != "studio-svc" || password != "pw" {
		return cappbackend.TokenPair{}, errors.New("invalid credentials")
	}
	f.logins++
	return cappbackend.TokenPair{AccessToken: "tok-" + string(rune('0'+f.logins)), ExpiresAt: f.now().Add(10 * time.Minute)}, nil
}

func (f *fakeBackend) WhoAmI(ctx context.Context, token string) (cappbackend.WhoAmIResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.whoamis++
	if token == "" {
		return cappbackend.WhoAmIResponse{}, errors.New("no token")
	}
	return cappbackend.WhoAmIResponse{Username: "studio-svc", Groups: []string{"studio"}}, nil
}

func TestPasswordLogin_RelogsBeforeExpiry(t *testing.T) {
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	b := &fakeBackend{now: func() time.Time { return now }}
	cred := PasswordLogin("studio-svc", "pw", b)
	cred.Now = func() time.Time { return now }

	c, err := cred.Caller(ctx)
	if err != nil || c.Token != "tok-1" || c.Username != "studio-svc" || !slices.Equal(c.Groups, []string{"studio"}) {
		t.Fatalf("first %+v %v", c, err)
	}
	now = now.Add(8 * time.Minute)
	if c, _ := cred.Caller(ctx); c.Token != "tok-1" || b.logins != 1 {
		t.Fatalf("relogged too early: %+v, %d logins", c, b.logins)
	}
	now = now.Add(time.Minute + time.Second) // 59 s before expiry
	if c, _ := cred.Caller(ctx); c.Token != "tok-2" || b.logins != 2 {
		t.Fatalf("did not relog within the last minute: %+v, %d logins", c, b.logins)
	}
}

func TestPasswordLogin_WrongPasswordIsAnError(t *testing.T) {
	b := &fakeBackend{now: time.Now}
	if _, err := PasswordLogin("studio-svc", "bad", b).Caller(ctx); err == nil {
		t.Fatal("want an error")
	}
}

func TestStaticToken_ResolvesIdentityOnce(t *testing.T) {
	b := &fakeBackend{now: time.Now}
	cred := StaticToken("sa-token", b)
	for range 3 {
		c, err := cred.Caller(ctx)
		if err != nil || c.Token != "sa-token" || c.Username != "studio-svc" {
			t.Fatalf("%+v %v", c, err)
		}
	}
	if b.whoamis != 1 {
		t.Fatalf("whoami called %d times", b.whoamis)
	}
}

func TestFromEnv(t *testing.T) {
	b := &fakeBackend{now: time.Now}
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	cfg := &config.Config{}

	cfg.Env = env(map[string]string{})
	if tok, cred, err := FromEnv(cfg, b); tok != "" || cred != nil || err != nil {
		t.Fatalf("no jobs token: %q %v %v", tok, cred, err)
	}
	cfg.Env = env(map[string]string{"STUDIO_JOBS_TOKEN": "jt"})
	if _, _, err := FromEnv(cfg, b); err == nil {
		t.Fatal("a jobs token without a service credential must fail")
	}
	cfg.Env = env(map[string]string{"STUDIO_JOBS_TOKEN": "jt", "STUDIO_SERVICE_TOKEN": "st"})
	if tok, cred, err := FromEnv(cfg, b); tok != "jt" || err != nil {
		t.Fatalf("service token: %q %v", tok, err)
	} else if _, ok := cred.(*staticToken); !ok {
		t.Fatalf("credential %T", cred)
	}
	cfg.Jobs.ServiceUser = "studio-svc"
	cfg.Env = env(map[string]string{"STUDIO_JOBS_TOKEN": "jt", "STUDIO_SERVICE_PASSWORD": "pw"})
	if _, cred, err := FromEnv(cfg, b); err != nil {
		t.Fatal(err)
	} else if _, ok := cred.(*PasswordCredential); !ok {
		t.Fatalf("credential %T", cred)
	}
}

// An app being deleted is not synced: its repository is going away.
func TestAccessSync_SkipsAppsBeingDeleted(t *testing.T) {
	e := newEnv(t)
	a, b := e.app(t, "a"), e.app(t, "b")
	if err := e.store.SetAppDeletion(ctx, b.ID, ports.AppDeletion{RequestedBy: "alice", RequestedAt: e.now}); err != nil {
		t.Fatal(err)
	}
	before := len(e.access.Calls)
	rep, err := e.runner.Run(ctx, AccessSync)
	if err != nil || rep.Done != 1 || rep.Skipped != 1 {
		t.Fatalf("report %+v %v", rep, err)
	}
	if got := e.access.Calls[before:]; !slices.Equal(got, []ports.RepoRef{a.Ref()}) {
		t.Fatalf("synced %v", got)
	}
}
