package session

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/dana-team/studio/internal/adapters/store/sqlite"
	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/config"
	"github.com/dana-team/studio/internal/manifest"
	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/ports/portstest"
)

var (
	alice     = ports.Caller{Token: "t-alice", Username: "alice"}
	bob       = ports.Caller{Token: "t-bob", Username: "bob"}
	svcCaller = ports.Caller{Token: "t-svc", Username: "studio-jobs"}
)

type env struct {
	svc     *Service
	store   ports.Store
	git     *portstest.Git
	access  *portstest.AccessSync
	preview *portstest.Preview
	model   *portstest.Model
	builder *portstest.Builder
	runtime *portstest.Runtime
	prereqs *fakePrereqs
	mu      sync.Mutex
	now     time.Time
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
	e := &env{store: st, git: portstest.NewGit(), access: &portstest.AccessSync{}, preview: portstest.NewPreview(), model: &portstest.Model{},
		builder: &portstest.Builder{}, runtime: &portstest.Runtime{}, prereqs: &fakePrereqs{},
		now: time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)}
	e.svc = New(Deps{Config: cfg, Store: st, Git: e.git, Access: e.access, Template: portstest.Template{}, Preview: e.preview, Model: e.model,
		Builder: e.builder, Runtime: e.runtime, Credentials: portstest.Credentials{}, Prereqs: e.prereqs,
		Now: func() time.Time { e.mu.Lock(); defer e.mu.Unlock(); return e.now }})
	t.Cleanup(e.svc.Close)
	return e
}

func (e *env) advance(d time.Duration) { e.mu.Lock(); e.now = e.now.Add(d); e.mu.Unlock() }

var ctx = context.Background()

func ref(app string) ports.RepoRef { return ports.RepoRef{Cluster: "c1", Namespace: "ns1", App: app} }

func (e *env) app(t *testing.T, name string) ports.App {
	t.Helper()
	a, _, err := e.svc.CreateApp(ctx, alice, "c1", "ns1", name)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func (e *env) session(t *testing.T, c ports.Caller, appID string) ports.Session {
	t.Helper()
	s, _, err := e.svc.StartSession(ctx, c, appID)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// waitRound waits until round n of the session has ended.
func (e *env) waitRound(t *testing.T, sessionID string, n int) ports.Round {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rs, err := e.store.ListRounds(ctx, sessionID)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rs {
			if r.N == n && r.Status != ports.RoundRunning {
				e.svc.waitIdle(sessionID)
				return r
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("round %d of %s did not end", n, sessionID)
	return ports.Round{}
}

func (e *env) events(t *testing.T, sessionID string) []ports.Event {
	t.Helper()
	evs, err := e.store.EventsAfter(ctx, sessionID, 0)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func eventOf(evs []ports.Event, typ string) (ports.Event, bool) {
	for _, ev := range evs {
		if ev.Type == typ {
			return ev, true
		}
	}
	return ports.Event{}, false
}

func TestCreateApp_SkeletonOnMainAndDraft(t *testing.T) {
	e := newEnv(t)
	a, warnings, err := e.svc.CreateApp(ctx, alice, "c1", "ns1", "shop")
	if err != nil || len(warnings) != 0 {
		t.Fatal(err, warnings)
	}
	if a.ID != "c1/ns1/shop" || a.CloneURL == "" || a.Template != "ts-react-hono" || a.CreatedBy != "alice" {
		t.Fatalf("app %+v", a)
	}
	main, draft := e.git.Branch(ref("shop"), ports.BranchMain), e.git.Branch(ref("shop"), ports.BranchDraft)
	if main == nil || draft == nil || main.Head != draft.Head || !strings.Contains(string(main.Tree["rcs-app.yaml"]), "name: shop") {
		t.Fatalf("main %+v draft %+v", main, draft)
	}
	if c := e.git.Commits[0]; c.Author.Username != "alice" || c.Author.Name != "User alice" || c.Branch != ports.BranchMain {
		t.Fatalf("commit %+v", c)
	}
	if got, err := e.store.GetApp(ctx, "c1/ns1/shop"); err != nil || got.Name != "shop" {
		t.Fatalf("store: %+v %v", got, err)
	}
	if len(e.access.Calls) != 1 {
		t.Fatal("access not synced")
	}
	if _, _, err := e.svc.CreateApp(ctx, alice, "c1", "ns1", "shop"); !errors.Is(err, ports.ErrExists) {
		t.Fatalf("second create: %v", err)
	}
}

func TestCreateApp_AdoptsExistingRepo(t *testing.T) {
	e := newEnv(t)
	tree := ports.FileTree{"rcs-app.yaml": []byte(portstest.Manifest("legacy") + "  functions:\n    - name: report\n      triggers:\n        - type: cron\n          schedule: \"0 * * * *\"\n"), "web/x.ts": []byte("x")}
	head := e.git.SetBranch(ref("shop"), ports.BranchMain, tree)
	a, _, err := e.svc.CreateApp(ctx, alice, "c1", "ns1", "shop")
	if err != nil {
		t.Fatal(err)
	}
	if len(e.git.Commits) != 0 {
		t.Fatalf("committed to an adopted repo: %+v", e.git.Commits)
	}
	if d := e.git.Branch(ref("shop"), ports.BranchDraft); d == nil || d.Head != head {
		t.Fatalf("draft %+v", d)
	}
	if !slices.Equal(a.Functions, []string{"report"}) {
		t.Fatalf("functions %v", a.Functions)
	}

	// A main branch that is not a studio app is refused.
	e.git.SetBranch(ref("other"), ports.BranchMain, ports.FileTree{"README.md": []byte("hi")})
	var se *Error
	if _, _, err := e.svc.CreateApp(ctx, alice, "c1", "ns1", "other"); !errors.As(err, &se) || se.Status != 409 {
		t.Fatalf("non-app repo: %v", err)
	}
}

func TestCreateApp_NameRules(t *testing.T) {
	e := newEnv(t)
	for _, name := range []string{"studio-x", "Bad", "", "a_b", "-a", strings.Repeat("a", 41)} {
		var se *Error
		if _, _, err := e.svc.CreateApp(ctx, alice, "c1", "ns1", name); !errors.As(err, &se) || se.Status != 400 {
			t.Errorf("%q: %v", name, err)
		}
	}
	// A valid name whose workspace hostname label would pass 63 characters.
	var hl *Error
	if _, _, err := e.svc.CreateApp(ctx, alice, "c1", strings.Repeat("n", 30), strings.Repeat("a", 30)); !errors.As(err, &hl) || hl.Status != 400 || !strings.Contains(hl.Message, "63") {
		t.Errorf("long hostname label: %v", err)
	}
	if len(e.git.Repos) != 0 {
		t.Fatal("repo created for a bad name")
	}
	var se *Error
	if _, _, err := e.svc.CreateApp(ctx, alice, "nope", "ns1", "shop"); !errors.As(err, &se) || se.Status != 404 {
		t.Fatalf("unknown cluster: %v", err)
	}
}

func TestCreateApp_AccessSyncFailureIsWarning(t *testing.T) {
	e := newEnv(t)
	e.access.Err = errors.New("gitlab down")
	_, warnings, err := e.svc.CreateApp(ctx, alice, "c1", "ns1", "shop")
	if err != nil || len(warnings) != 1 || !strings.Contains(warnings[0], "gitlab down") {
		t.Fatalf("err %v warnings %v", err, warnings)
	}
	e.access.Err, e.access.Report = nil, ports.SyncReport{Warnings: []string{"group g skipped"}}
	if _, warnings, _ := e.svc.CreateApp(ctx, alice, "c1", "ns1", "shop2"); !slices.Equal(warnings, []string{"group g skipped"}) {
		t.Fatalf("warnings %v", warnings)
	}
}

func TestStartSession_LockedByOther409(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	e.session(t, alice, a.ID)
	_, _, err := e.svc.StartSession(ctx, bob, a.ID)
	var le *LockedError
	if !errors.As(err, &le) || le.Owner != "alice" {
		t.Fatalf("err %v", err)
	}
}

func TestStartSession_ReattachSameUser(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s1 := e.session(t, alice, a.ID)
	if s1.Status != ports.SessionActive || s1.DraftHead == "" || s1.WorkspaceURL == "" {
		t.Fatalf("session %+v", s1)
	}
	if ag := e.preview.AgentFor(a.Ref()); ag == nil || ag.PutTrees != 1 || ag.Snapshot()["rcs-app.yaml"] == nil {
		t.Fatal("tree not uploaded")
	}
	s2, reattached, err := e.svc.StartSession(ctx, alice, a.ID)
	if err != nil || !reattached || s2.ID != s1.ID {
		t.Fatalf("reattach: %+v %v %v", s2, reattached, err)
	}
}

func TestStartSession_TakeoverAfterExpiry(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s1 := e.session(t, alice, a.ID)
	e.advance(3 * time.Minute)
	s2, reattached, err := e.svc.StartSession(ctx, bob, a.ID)
	if err != nil || reattached || s2.Owner != "bob" {
		t.Fatalf("takeover: %+v %v", s2, err)
	}
	old, _ := e.store.GetSession(ctx, s1.ID)
	if old.Status != ports.SessionEnded {
		t.Fatalf("old session %s", old.Status)
	}
	if _, err := e.svc.SendMessage(ctx, alice, s1.ID, "hi"); err == nil {
		t.Fatal("message to a taken-over session accepted")
	}
}

func TestStartSession_ConflictStartsResolveRound(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	e.git.Conflicts = []string{"web/App.tsx"}
	s := e.session(t, alice, a.ID)
	ev, ok := eventOf(e.events(t, s.ID), "session.conflict")
	if !ok || !strings.Contains(string(ev.Data), "web/App.tsx") {
		t.Fatalf("conflict event %v", ev)
	}
	r := e.waitRound(t, s.ID, 1)
	if !strings.HasPrefix(r.Request, "Resolve the git merge conflict markers in: web/App.tsx") {
		t.Fatalf("round %+v", r)
	}
}

func TestRound_CommitsAsCallerAndClearsOverlay(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	e.model.Add(portstest.Write("web/Page.tsx", "export const P = 1\n"), portstest.Finish("Added a page."))
	n, err := e.svc.SendMessage(ctx, alice, s.ID, "Add a page\nwith details")
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	r := e.waitRound(t, s.ID, 1)
	if r.Status != ports.RoundCommitted || r.CommitSHA == "" || r.Summary != "Added a page." {
		t.Fatalf("round %+v", r)
	}
	c := e.git.Commits[len(e.git.Commits)-1]
	if c.Branch != ports.BranchDraft || c.Author.Username != "alice" || string(c.Changes.Write["web/Page.tsx"]) != "export const P = 1\n" ||
		!strings.HasPrefix(c.Message, "studio: Add a page\n\nAdd a page\nwith details") || !strings.Contains(c.Message, "Added a page.") {
		t.Fatalf("commit %+v", c)
	}
	if ov, _ := e.store.Overlay(ctx, s.ID); len(ov.Write) != 0 {
		t.Fatalf("overlay not cleared: %v", ov)
	}
	got, _ := e.store.GetSession(ctx, s.ID)
	if got.DraftHead != r.CommitSHA {
		t.Fatalf("draft head %s, commit %s", got.DraftHead, r.CommitSHA)
	}
	if ev, ok := eventOf(e.events(t, s.ID), "round.committed"); !ok || !strings.Contains(string(ev.Data), r.CommitSHA) {
		t.Fatalf("committed event %v", ev)
	}
	if b, err := e.svc.File(ctx, alice, s.ID, "web/Page.tsx"); err != nil || string(b) != "export const P = 1\n" {
		t.Fatalf("File: %q %v", b, err)
	}

	// The next round sees the first as history.
	e.model.Add(portstest.Finish("Nothing to do."))
	if _, err := e.svc.SendMessage(ctx, alice, s.ID, "again"); err != nil {
		t.Fatal(err)
	}
	e.waitRound(t, s.ID, 2)
	req := e.model.Requests[len(e.model.Requests)-1]
	if req.Messages[1].Content != "Add a page\nwith details" || req.Messages[2].Content != "Added a page." {
		t.Fatalf("history %+v", req.Messages[1:3])
	}
}

func TestRound_FailureKeepsOverlay(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	commits := len(e.git.Commits)
	e.model.Add(portstest.Write("web/A.tsx", "a"), portstest.Reply{Err: ports.ErrStreamInterrupted})
	if _, err := e.svc.SendMessage(ctx, alice, s.ID, "go"); err != nil {
		t.Fatal(err)
	}
	r := e.waitRound(t, s.ID, 1)
	if r.Status != ports.RoundFailed || r.Reason != "model_error" {
		t.Fatalf("round %+v", r)
	}
	if len(e.git.Commits) != commits {
		t.Fatal("failed round committed")
	}
	if ov, _ := e.store.Overlay(ctx, s.ID); string(ov.Write["web/A.tsx"]) != "a" {
		t.Fatalf("overlay %v", ov)
	}
	if ev, ok := eventOf(e.events(t, s.ID), "round.failed"); !ok || !strings.Contains(string(ev.Data), "model_error") {
		t.Fatalf("failed event %v", ev)
	}
	// Still usable: the next round commits the kept edit too.
	if _, err := e.svc.SendMessage(ctx, alice, s.ID, "again"); err != nil {
		t.Fatal(err)
	}
	if r := e.waitRound(t, s.ID, 2); r.Status != ports.RoundCommitted {
		t.Fatalf("round 2 %+v", r)
	}
	if string(e.git.Branch(ref("shop"), ports.BranchDraft).Tree["web/A.tsx"]) != "a" {
		t.Fatal("kept edit not committed")
	}
}

func TestRound_StepLimitAndChecks(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	e.model.Add(portstest.Reply{Msg: ports.Message{Content: "hmm"}}, portstest.Reply{Msg: ports.Message{Content: "hmm"}})
	if _, err := e.svc.SendMessage(ctx, alice, s.ID, "go"); err != nil {
		t.Fatal(err)
	}
	if r := e.waitRound(t, s.ID, 1); r.Reason != "step_limit" {
		t.Fatalf("round %+v", r)
	}
	e.preview.AgentFor(a.Ref()).Results["test"] = []ports.ExecResult{{ExitCode: 1, Output: "fail"}}
	if _, err := e.svc.SendMessage(ctx, alice, s.ID, "go"); err != nil {
		t.Fatal(err)
	}
	if r := e.waitRound(t, s.ID, 2); r.Reason != "checks_failed" {
		t.Fatalf("round %+v", r)
	}
}

func TestRound_AuthExpired(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	e.preview.EnsureErr = func(n int, c ports.Caller) error {
		return &cappbackend.Error{Status: 401, Code: "UNAUTHORIZED", Message: "token expired"}
	}
	if _, err := e.svc.SendMessage(ctx, alice, s.ID, "go"); err != nil {
		t.Fatal(err)
	}
	if r := e.waitRound(t, s.ID, 1); r.Status != ports.RoundFailed || r.Reason != "auth_expired" {
		t.Fatalf("round %+v", r)
	}
}

func TestRound_DraftMoved(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	e.git.BeforeCommit = func(repo, branch string) {
		e.git.BeforeCommit = nil
		d := e.git.Branch(ref("shop"), ports.BranchDraft)
		d.Tree["web/hand.ts"] = []byte("by hand")
		e.git.SetBranch(ref("shop"), ports.BranchDraft, d.Tree)
	}
	e.model.Add(portstest.Write("web/A.tsx", "a"), portstest.Finish("ok"))
	if _, err := e.svc.SendMessage(ctx, alice, s.ID, "go"); err != nil {
		t.Fatal(err)
	}
	if r := e.waitRound(t, s.ID, 1); r.Reason != "draft_moved" {
		t.Fatalf("round %+v", r)
	}
	// The next round commits the kept edit on top of the moved branch.
	if _, err := e.svc.SendMessage(ctx, alice, s.ID, "again"); err != nil {
		t.Fatal(err)
	}
	if r := e.waitRound(t, s.ID, 2); r.Status != ports.RoundCommitted {
		t.Fatalf("round 2 %+v", r)
	}
	d := e.git.Branch(ref("shop"), ports.BranchDraft)
	if string(d.Tree["web/A.tsx"]) != "a" || string(d.Tree["web/hand.ts"]) != "by hand" {
		t.Fatalf("draft %v", d.Tree)
	}
}

func TestRound_RebuildsCrashedWorkspace(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	e.model.Add(portstest.Write("web/A.tsx", "a"), portstest.Reply{Err: ports.ErrStreamInterrupted})
	if _, err := e.svc.SendMessage(ctx, alice, s.ID, "go"); err != nil {
		t.Fatal(err)
	}
	e.waitRound(t, s.ID, 1)
	ag := e.preview.AgentFor(a.Ref())
	if err := ag.PutTree(ctx, ports.FileTree{}); err != nil { // the pod restarted with an empty disk
		t.Fatal(err)
	}
	before := ag.PutTrees
	if _, err := e.svc.SendMessage(ctx, alice, s.ID, "again"); err != nil {
		t.Fatal(err)
	}
	e.waitRound(t, s.ID, 2)
	if ag.PutTrees != before+1 {
		t.Fatalf("tree not re-uploaded: %d → %d", before, ag.PutTrees)
	}
	if snap := ag.Snapshot(); string(snap["web/A.tsx"]) != "a" || snap["rcs-app.yaml"] == nil {
		t.Fatalf("workspace files %v", slices.Collect(func(yield func(string) bool) {
			for k := range snap {
				if !yield(k) {
					return
				}
			}
		}))
	}
}

func TestSendMessage_ConcurrentOneWins(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	release := make(chan struct{})
	e.model.Add(portstest.Reply{Wait: release, Msg: portstest.ToolCalls(portstest.Call("finish", map[string]string{"summary": "ok"}))})
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); _, errs[i] = e.svc.SendMessage(ctx, alice, s.ID, "go") }()
	}
	wg.Wait()
	close(release)
	ok, running := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ports.ErrRoundRunning):
			running++
		}
	}
	if ok != 1 || running != 1 {
		t.Fatalf("errs %v", errs)
	}
	e.waitRound(t, s.ID, 1)
}

func TestCancel_EndsRoundCancelled(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	e.model.Add(portstest.Reply{Wait: make(chan struct{})})
	if _, err := e.svc.SendMessage(ctx, alice, s.ID, "go"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Cancel(ctx, alice, s.ID); err != nil {
		t.Fatal(err)
	}
	if r := e.waitRound(t, s.ID, 1); r.Status != ports.RoundCancelled || r.Reason != "cancelled" {
		t.Fatalf("round %+v", r)
	}
}

func TestOtherUser_NotFound(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	checks := map[string]error{}
	_, checks["get"] = e.svc.GetSession(ctx, bob, s.ID)
	_, checks["send"] = e.svc.SendMessage(ctx, bob, s.ID, "x")
	checks["cancel"] = e.svc.Cancel(ctx, bob, s.ID)
	_, checks["heartbeat"] = e.svc.Heartbeat(ctx, bob, s.ID)
	checks["end"] = e.svc.EndSession(ctx, bob, s.ID)
	_, checks["link"] = e.svc.PreviewLink(ctx, bob, s.ID)
	_, checks["files"] = e.svc.Files(ctx, bob, s.ID)
	_, checks["file"] = e.svc.File(ctx, bob, s.ID, "rcs-app.yaml")
	_, _, checks["subscribe"] = e.svc.Subscribe(ctx, bob, s.ID, 0)
	for name, err := range checks {
		if !errors.Is(err, ports.ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestEndSession_DestroysAndReleases(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	if err := e.svc.EndSession(ctx, alice, s.ID); err != nil {
		t.Fatal(err)
	}
	if len(e.preview.Destroyed) != 1 {
		t.Fatal("workspace not destroyed")
	}
	if got, _ := e.store.GetSession(ctx, s.ID); got.Status != ports.SessionEnded {
		t.Fatalf("status %s", got.Status)
	}
	// The lock is free: bob can start at once.
	if _, _, err := e.svc.StartSession(ctx, bob, a.ID); err != nil {
		t.Fatal(err)
	}
}

func TestHeartbeatAndPreviewLink(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	e.advance(time.Minute)
	l, err := e.svc.Heartbeat(ctx, alice, s.ID)
	if err != nil || !l.ExpiresAt.Equal(e.now.Add(LockTTL)) {
		t.Fatalf("heartbeat %+v %v", l, err)
	}
	u1, err1 := e.svc.PreviewLink(ctx, alice, s.ID)
	u2, err2 := e.svc.PreviewLink(ctx, alice, s.ID)
	if err1 != nil || err2 != nil || u1 == u2 {
		t.Fatalf("links %q %q %v %v", u1, u2, err1, err2)
	}
}

func TestSubscribe_ReplayThenLive(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	e.svc.emit(s.ID, "a", map[string]int{"n": 1}, true)
	e.svc.emit(s.ID, "b", map[string]int{"n": 2}, true)
	past := e.events(t, s.ID)
	ch, stop, err := e.svc.Subscribe(ctx, alice, s.ID, past[0].Seq)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	e.svc.emit(s.ID, "t", map[string]int{"n": 3}, false)
	e.svc.emit(s.ID, "c", map[string]int{"n": 4}, true)
	want := make([]string, 0, len(past)+1)
	for _, ev := range past[1:] {
		want = append(want, ev.Type)
	}
	want = append(want, "t", "c")
	var got []string
	for len(got) < len(want) {
		select {
		case ev := <-ch:
			if ev.Type != "preview.log" {
				got = append(got, ev.Type)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// After a round that failed on the workspace, the next round uploads the
// whole tree again: the kept edits may never have reached the workspace,
// and checks must run on the tree that is committed.
func TestRound_AfterWorkspaceErrorTreeReuploaded(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	ag := e.preview.AgentFor(ref("shop"))
	ag.PutFileErr = errors.New("connection reset")
	e.model.Add(portstest.Write("web/X.tsx", "x"))
	if _, err := e.svc.SendMessage(ctx, alice, s.ID, "add X"); err != nil {
		t.Fatal(err)
	}
	if r := e.waitRound(t, s.ID, 1); r.Status != ports.RoundFailed || r.Reason != "workspace_error" {
		t.Fatalf("round 1 %+v", r)
	}
	ag.PutFileErr = nil
	before := ag.PutTrees
	e.model.Add(portstest.Finish("Added X."))
	if _, err := e.svc.SendMessage(ctx, alice, s.ID, "finish it"); err != nil {
		t.Fatal(err)
	}
	if r := e.waitRound(t, s.ID, 2); r.Status != ports.RoundCommitted {
		t.Fatalf("round 2 %+v", r)
	}
	if ag.PutTrees != before+1 || string(ag.Files["web/X.tsx"]) != "x" {
		t.Fatalf("tree not re-uploaded: puts %d → %d, files %v", before, ag.PutTrees, slices.Sorted(maps.Keys(ag.Files)))
	}
}

// A start that waits for its workspace longer than the heartbeat lease
// keeps the app: another user cannot take it while it starts.
func TestStartSession_SlowStartKeepsApp(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	entered, release := make(chan struct{}), make(chan struct{})
	e.preview.EnsureErr = func(n int, c ports.Caller) error {
		if n == 1 {
			close(entered)
			<-release
		}
		return nil
	}
	done := make(chan error, 1)
	go func() { _, _, err := e.svc.StartSession(ctx, alice, a.ID); done <- err }()
	<-entered
	e.advance(3 * time.Minute)
	_, _, err := e.svc.StartSession(ctx, bob, a.ID)
	var le *LockedError
	if !errors.As(err, &le) || le.Owner != "alice" {
		t.Fatalf("bob during alice's slow start: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// A start whose lease another user took while it waited ends taken over
// and does not come back as a second active session.
func TestStartSession_TakenOverWhileStartingStaysEnded(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	entered, release := make(chan struct{}), make(chan struct{})
	e.preview.EnsureErr = func(n int, c ports.Caller) error {
		if n == 1 {
			close(entered)
			<-release
		}
		return nil
	}
	done := make(chan error, 1)
	go func() { _, _, err := e.svc.StartSession(ctx, alice, a.ID); done <- err }()
	<-entered
	e.advance(time.Hour)
	bobs := e.session(t, bob, a.ID)
	close(release)
	err := <-done
	var se *Error
	if !errors.As(err, &se) || se.Status != 409 {
		t.Fatalf("alice's start: %v", err)
	}
	if got, _ := e.store.ActiveSessionFor(ctx, a.ID); got.ID != bobs.ID {
		t.Fatalf("active session %+v, want bob's", got)
	}
}

// blockStart makes workspaces wait until their start is cancelled. The
// channel gets a value when a start has reached its workspace.
func (e *env) blockStart() <-chan struct{} {
	entered := make(chan struct{}, 1)
	e.preview.EnsureWait = func(ctx context.Context) error {
		entered <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	}
	return entered
}

// checkFree checks that no session is live on the app and that another user
// can start one at once.
func (e *env) checkFree(t *testing.T, appID string) {
	t.Helper()
	if x, err := e.store.ActiveSessionFor(ctx, appID); !errors.Is(err, ports.ErrNotFound) {
		t.Errorf("a session is still live: %+v, %v", x, err)
	}
	e.preview.EnsureWait = nil
	if _, _, err := e.svc.StartSession(ctx, bob, appID); err != nil {
		t.Errorf("starting after the cancelled start: %v", err)
	}
}

func TestStartSession_CancelledFreesApp(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	entered := e.blockStart()
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, _, err := e.svc.StartSession(cctx, alice, a.ID); done <- err }()
	<-entered
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled start: %v", err)
	}
	e.checkFree(t, a.ID)
}

// Studio stops while a workspace is still starting: the start is cancelled
// and cleaned up before Close returns, because the Store closes next.
func TestClose_CancelsStartAndFreesApp(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	entered := e.blockStart()
	done := make(chan error, 1)
	go func() { _, _, err := e.svc.StartSession(ctx, alice, a.ID); done <- err }()
	<-entered
	e.svc.Close()
	if x, err := e.store.ActiveSessionFor(ctx, a.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Errorf("a session is still live after Close: %+v, %v", x, err)
	}
	if _, held, err := e.store.AcquireLock(ctx, a.ID, "next", "bob", LockTTL, e.now); err != nil || !held {
		t.Errorf("the app is still locked after Close: %v", err)
	}
	var se *Error
	select {
	case err := <-done:
		if !errors.As(err, &se) || se.Status != 503 {
			t.Errorf("the start Close cancelled: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not cancel the start")
	}
	if _, _, err := e.svc.StartSession(ctx, alice, a.ID); !errors.As(err, &se) || se.Status != 503 {
		t.Errorf("a start after Close: %v", err)
	}
}

// A studio process that was killed leaves its start behind. The next one
// frees the app, but only once the earlier process has surely stopped.
func TestStartSession_FreesStartOfKilledStudio(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	old := ports.Session{ID: "old", AppID: a.ID, Owner: "alice", Status: ports.SessionStarting, CreatedAt: e.now, LastSeen: e.now}
	if err := e.store.CreateSession(ctx, old); err != nil {
		t.Fatal(err)
	}
	if _, held, err := e.store.AcquireLock(ctx, a.ID, old.ID, "alice", startTTL, e.now); err != nil || !held {
		t.Fatal(held, err)
	}
	e.svc.d.RoundsFrom = e.now.Add(time.Minute)
	var le *LockedError
	if _, _, err := e.svc.StartSession(ctx, alice, a.ID); !errors.As(err, &le) {
		t.Fatalf("while the earlier process may still run: %v", err)
	}
	e.advance(time.Minute)
	s := e.session(t, alice, a.ID)
	if got, err := e.store.GetSession(ctx, old.ID); err != nil || got.Status != ports.SessionFailed {
		t.Fatalf("the killed start: %+v %v", got, err)
	}
	if got, err := e.store.ActiveSessionFor(ctx, a.ID); err != nil || got.ID != s.ID {
		t.Fatalf("active session %+v %v", got, err)
	}
}

// A message is refused when another session holds the app's lease.
func TestSendMessage_LeaseHeldElsewhere(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	e.advance(3 * time.Minute)
	if _, held, _ := e.store.AcquireLock(ctx, a.ID, "other-session", "bob", LockTTL, e.now); !held {
		t.Fatal("setup: lease not taken")
	}
	_, err := e.svc.SendMessage(ctx, alice, s.ID, "hi")
	var le *LockedError
	if !errors.As(err, &le) || le.Owner != "bob" {
		t.Fatalf("message without the lease: %v", err)
	}
}

// Right after taking over from another studio process, rounds wait until
// that process has stopped its own.
func TestSendMessage_DuringTakeoverGrace503(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	e.svc.d.RoundsFrom = e.now.Add(time.Minute)
	_, err := e.svc.SendMessage(ctx, alice, s.ID, "hi")
	var se *Error
	if !errors.As(err, &se) || se.Status != 503 {
		t.Fatalf("during grace: %v", err)
	}
	e.advance(2 * time.Minute)
	e.model.Add(portstest.Finish("ok"))
	if _, err := e.svc.SendMessage(ctx, alice, s.ID, "hi"); err != nil {
		t.Fatalf("after grace: %v", err)
	}
	e.waitRound(t, s.ID, 1)
}

func TestAppAccess_ReadsMainsAuth(t *testing.T) {
	e := newEnv(t)
	if _, _, err := e.svc.CreateApp(ctx, alice, "c1", "ns1", "shop"); err != nil {
		t.Fatal(err)
	}
	app, auth, err := e.svc.AppAccess(ctx, "c1/ns1/shop")
	if err != nil || app.Name != "shop" || len(auth.AllowedUsers) != 0 {
		t.Fatalf("%+v %+v %v", app, auth, err)
	}
	main := e.git.Branch(ref("shop"), ports.BranchMain)
	m, err := manifest.Parse(main.Tree["rcs-app.yaml"])
	if err != nil {
		t.Fatal(err)
	}
	m.Spec.Auth.AllowedUsers = []string{"bob"}
	b, _ := yaml.Marshal(m)
	tree := ports.FileTree{}
	for k, v := range main.Tree {
		tree[k] = v
	}
	tree["rcs-app.yaml"] = b
	e.git.SetBranch(ref("shop"), ports.BranchMain, tree)
	e.advance(appAccessTTL + time.Second) // the rules are cached that long
	if _, auth, err := e.svc.AppAccess(ctx, "c1/ns1/shop"); err != nil || len(auth.AllowedUsers) != 1 || auth.AllowedUsers[0] != "bob" {
		t.Fatalf("%+v %v", auth, err)
	}
	if _, _, err := e.svc.AppAccess(ctx, "c1/ns1/none"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("unknown app: %v", err)
	}
}

// treeCached reports whether the service still holds the session's tree.
func (e *env) treeCached(id string) bool {
	e.svc.mu.Lock()
	defer e.svc.mu.Unlock()
	_, ok := e.svc.trees[id]
	return ok
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestEndedSession_ReleasesResources(t *testing.T) {
	e := newEnv(t)
	for _, how := range []string{"end", "expire"} {
		a := e.app(t, "shop-"+how)
		s := e.session(t, alice, a.ID)
		ag := e.preview.AgentFor(a.Ref())
		waitFor(t, "the log stream", func() bool { return ag.LogStreams.Load() == 1 })
		if _, err := e.svc.File(ctx, alice, s.ID, "rcs-app.yaml"); err != nil {
			t.Fatal(err)
		}
		if !e.treeCached(s.ID) {
			t.Fatal("tree not cached while the session is active")
		}
		switch how {
		case "end":
			if err := e.svc.EndSession(ctx, alice, s.ID); err != nil {
				t.Fatal(err)
			}
		case "expire":
			e.advance(time.Hour)
			if ended, err := e.svc.ExpireSession(ctx, svcCaller, s, e.now); err != nil || !ended {
				t.Fatalf("expire: %v %v", ended, err)
			}
		}
		waitFor(t, how+": the log stream to stop", func() bool { return ag.LogStreams.Load() == 0 })
		if e.treeCached(s.ID) {
			t.Fatalf("%s: tree still cached", how)
		}
	}
}

// A round that leaves the tree as it was makes no commit.
func TestRound_UnchangedTreeCommitsNothing(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	b, err := e.svc.File(ctx, alice, s.ID, "rcs-app.yaml")
	if err != nil {
		t.Fatal(err)
	}
	before := len(e.git.Commits)
	// Changed, then changed back: the overlay holds the file, equal to the base.
	e.model.Add(portstest.Write("rcs-app.yaml", string(b)+"# x\n"), portstest.Write("rcs-app.yaml", string(b)), portstest.Finish("Nothing changed."))
	if _, err := e.svc.SendMessage(ctx, alice, s.ID, "touch it"); err != nil {
		t.Fatal(err)
	}
	r := e.waitRound(t, s.ID, 1)
	if r.Status != ports.RoundCommitted || r.CommitSHA != "" || len(e.git.Commits) != before {
		t.Fatalf("round %+v, %d new commits", r, len(e.git.Commits)-before)
	}
	if ov, _ := e.store.Overlay(ctx, s.ID); len(ov.Write) != 0 {
		t.Fatalf("overlay not cleared: %v", ov)
	}
}

// App logins far outnumber editors: their rules are read from git at most
// once per app per appAccessTTL, not on every login (final review, I1).
func TestAppAccess_CachesRulesPerApp(t *testing.T) {
	e := newEnv(t)
	e.app(t, "shop")
	reads := e.git.Reads
	before := reads()
	for range 5 {
		if _, _, err := e.svc.AppAccess(ctx, "c1/ns1/shop"); err != nil {
			t.Fatal(err)
		}
	}
	if n := reads() - before; n != 1 {
		t.Fatalf("%d git reads for 5 logins, want 1", n)
	}
	e.advance(appAccessTTL + time.Second)
	if _, _, err := e.svc.AppAccess(ctx, "c1/ns1/shop"); err != nil || reads()-before != 2 {
		t.Fatalf("after the TTL: %d reads, %v", reads()-before, err)
	}
}
