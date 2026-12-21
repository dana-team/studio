package session

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/ports/portstest"
	"github.com/dana-team/studio/internal/prereq"
)

// fakePrereqs reports every item ok unless missing names it.
type fakePrereqs struct{ missing []string }

func (f *fakePrereqs) Check(ctx context.Context, c ports.Caller, cluster, ns string) ([]prereq.Item, error) {
	items := make([]prereq.Item, 0, 4)
	for _, id := range []string{"registry-secret", "git-secret", "cfunc-pool", "nfs"} {
		st := prereq.OK
		if slices.Contains(f.missing, id) {
			st = prereq.Missing
		}
		items = append(items, prereq.Item{ID: id, Status: st, Message: id + " " + st})
	}
	return items, nil
}

// committedFirstRound runs the session's first round, which writes path.
func (e *env) committedFirstRound(t *testing.T, s ports.Session, path, content string) {
	t.Helper()
	e.model.Add(portstest.Write(path, content), portstest.Finish("ok"))
	if _, err := e.svc.SendMessage(ctx, alice, s.ID, "change "+path); err != nil {
		t.Fatal(err)
	}
	if r := e.waitRound(t, s.ID, 1); r.Status != ports.RoundCommitted {
		t.Fatalf("round %+v", r)
	}
}

const withFunction = `  functions:
    - name: report
      triggers:
        - type: cron
          schedule: "0 * * * *"
`

func TestPublish_MergesAndBuildsAtMainHead(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	e.committedFirstRound(t, s, "rcs-app.yaml", portstest.Manifest("shop")+withFunction)
	p, err := e.svc.Publish(ctx, alice, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	main := e.git.Branch(ref("shop"), ports.BranchMain)
	if !strings.Contains(string(main.Tree["rcs-app.yaml"]), "name: report") {
		t.Fatal("draft not merged into main")
	}
	if p.Phase != ports.PublishBuilding || p.CommitSHA != main.Head || p.Kind != "publish" || p.StartedBy != "alice" {
		t.Fatalf("publish %+v", p)
	}
	b := e.builder.Specs[0]
	if b.Revision != main.Head || b.GitURL != a.CloneURL || b.OutputImage != "registry.example.com/rcs-apps/c1/ns1/shop" ||
		b.CloneSecret != "studio-git" || b.PushSecret != "studio-registry" {
		t.Fatalf("build %+v", b)
	}
	d := e.runtime.Deploys[0]
	if d.Revision != main.Head || d.Image != b.OutputImage || len(d.Manifest.Spec.Functions) != 1 || len(d.PreviousFunctions) != 0 {
		t.Fatalf("deploy %+v", d)
	}
	if got, _ := e.store.GetApp(ctx, a.ID); !slices.Equal(got.Functions, []string{"report"}) {
		t.Fatalf("functions %v", got.Functions)
	}
	// Publishing again passes the deployed functions as previous.
	if _, err := e.svc.Publish(ctx, alice, a.ID); err != nil {
		t.Fatal(err)
	}
	if prev := e.runtime.Deploys[1].PreviousFunctions; !slices.Equal(prev, []string{"report"}) {
		t.Fatalf("previous %v", prev)
	}
	if ps, _ := e.svc.Publishes(ctx, alice, a.ID); len(ps) != 2 {
		t.Fatalf("publishes %v", ps)
	}
}

func TestSync_DeploysMainWithoutMerging(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	e.committedFirstRound(t, s, "web/x.ts", "x")
	before := e.git.Branch(ref("shop"), ports.BranchMain)
	p, err := e.svc.Sync(ctx, alice, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	after := e.git.Branch(ref("shop"), ports.BranchMain)
	if after.Head != before.Head || p.Kind != "sync" || p.CommitSHA != before.Head || e.builder.Specs[0].Revision != before.Head {
		t.Fatalf("sync %+v main %s → %s", p, before.Head, after.Head)
	}
}

func TestPublish_MainConflict409NothingPushed(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	e.committedFirstRound(t, s, "web/App.tsx", "mine")
	before := e.git.Branch(ref("shop"), ports.BranchMain)
	e.git.Conflicts = []string{"web/App.tsx"}
	_, err := e.svc.Publish(ctx, alice, a.ID)
	var se *Error
	if !errors.As(err, &se) || se.Status != 409 || !strings.Contains(se.Message, "main changed outside studio") {
		t.Fatalf("err %v", err)
	}
	if after := e.git.Branch(ref("shop"), ports.BranchMain); after.Head != before.Head {
		t.Fatal("main moved")
	}
	if len(e.builder.Specs) != 0 || len(e.runtime.Deploys) != 0 {
		t.Fatal("built or deployed")
	}
}

// main moved between the merge's read and its push (another publish, or a
// push outside studio): the user publishes again, so it is a 409, not a 500.
func TestPublish_MainMoved409(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	e.committedFirstRound(t, s, "web/App.tsx", "mine")
	e.git.MergeErr = fmt.Errorf("main: %w", ports.ErrBaseMoved)
	_, err := e.svc.Publish(ctx, alice, a.ID)
	var se *Error
	if !errors.As(err, &se) || se.Status != 409 || se.Code != "MAIN_MOVED" {
		t.Fatalf("err %v", err)
	}
	if len(e.builder.Specs) != 0 || len(e.runtime.Deploys) != 0 {
		t.Fatal("built or deployed")
	}
}

// One publish of an app at a time: a second one while the first runs would
// race it to create the same ImageBuild, Capp and functions.
func TestPublish_OneAtATime(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	e.committedFirstRound(t, s, "web/App.tsx", "mine")
	var second error
	e.git.BeforeMerge = func() {
		e.git.BeforeMerge = nil
		_, second = e.svc.Sync(ctx, bob, a.ID)
	}
	if _, err := e.svc.Publish(ctx, alice, a.ID); err != nil {
		t.Fatal(err)
	}
	var se *Error
	if !errors.As(second, &se) || se.Status != 409 || se.Code != "PUBLISH_RUNNING" {
		t.Fatalf("second publish: %v", second)
	}
	if _, err := e.svc.Sync(ctx, alice, a.ID); err != nil {
		t.Fatalf("after the first: %v", err)
	}
}

func TestPublish_MissingPrereqs412(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	e.prereqs.missing = []string{"git-secret"}
	_, err := e.svc.Publish(ctx, alice, a.ID)
	var se *Error
	if !errors.As(err, &se) || se.Status != 412 || !strings.Contains(se.Message, "git-secret") {
		t.Fatalf("err %v", err)
	}
	// The cfunc pool matters only for an app with functions.
	e.prereqs.missing = []string{"cfunc-pool"}
	if _, err := e.svc.Publish(ctx, alice, a.ID); err != nil {
		t.Fatalf("app without functions: %v", err)
	}
	s := e.session(t, alice, a.ID)
	e.committedFirstRound(t, s, "rcs-app.yaml", portstest.Manifest("shop")+withFunction)
	if _, err := e.svc.Publish(ctx, alice, a.ID); !errors.As(err, &se) || se.Status != 412 || !strings.Contains(se.Message, "cfunc-pool") {
		t.Fatalf("app with functions: %v", err)
	}
}

func TestPublish_DuringRound409(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	release := make(chan struct{})
	e.model.Add(portstest.Reply{Wait: release, Msg: portstest.ToolCalls(portstest.Call("finish", map[string]string{"summary": "ok"}))})
	if _, err := e.svc.SendMessage(ctx, alice, s.ID, "go"); err != nil {
		t.Fatal(err)
	}
	_, err := e.svc.Publish(ctx, alice, a.ID)
	close(release)
	if !errors.Is(err, ports.ErrRoundRunning) {
		t.Fatalf("err %v", err)
	}
	e.waitRound(t, s.ID, 1)
}

func TestPublish_InvalidAppIs422(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	e.runtime.Err = errors.Join(ports.ErrInvalidApp, errors.New("spec.service.env sets PORT"))
	_, err := e.svc.Publish(ctx, alice, a.ID)
	var se *Error
	if !errors.As(err, &se) || se.Status != 422 || !strings.Contains(se.Message, "PORT") {
		t.Fatalf("err %v", err)
	}
}

// An ImageBuild or Capp deleted under a publish fails it, instead of an
// error on every status read (and every publish-tracking run) forever. Just
// after the publish, a missing object may not be visible yet: no verdict.
func TestPublishStatus_DeletedObjectFailsThePublish(t *testing.T) {
	for _, gone := range []string{"build", "capp"} {
		e := newEnv(t)
		a := e.app(t, "shop")
		p, err := e.svc.Publish(ctx, alice, a.ID)
		if err != nil {
			t.Fatal(err)
		}
		e.builder.Statuses, e.runtime.Statuses = nil, nil
		if gone == "capp" {
			e.builder.Statuses = []ports.BuildStatus{{Phase: ports.BuildSucceeded, Revision: p.CommitSHA, Observed: true, LatestImage: "x@sha256:a"}}
		}
		if _, err := e.svc.PublishStatus(ctx, alice, a.ID, p.ID); err == nil {
			t.Fatalf("%s: a fresh publish failed at once", gone)
		}
		e.advance(3 * time.Minute)
		got, err := e.svc.PublishStatus(ctx, alice, a.ID, p.ID)
		if err != nil || got.Phase != ports.PublishFailed || !strings.Contains(got.Message, "deleted") {
			t.Fatalf("%s: %+v %v", gone, got, err)
		}
	}
}

func TestPublishStatus_Phases(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	p, err := e.svc.Publish(ctx, alice, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	rev := p.CommitSHA
	img := "registry.example.com/rcs-apps/c1/ns1/shop@sha256:new"
	e.builder.Statuses = []ports.BuildStatus{
		{Phase: ports.BuildSucceeded, Revision: "older", Observed: true, LatestImage: "x@sha256:old"}, // the previous build
		{Phase: ports.BuildBuilding, Revision: rev, Observed: true, Message: "step 2/5"},
		{Phase: ports.BuildSucceeded, Revision: rev, Observed: true, LatestImage: img},
	}
	e.runtime.Statuses = []ports.RuntimeStatus{
		{Ready: true, ImageResolved: true, ResolvedDigest: "sha256:old"},
		{Ready: true, ImageResolved: true, ResolvedDigest: "sha256:new"},
	}
	want := []string{ports.PublishBuilding, ports.PublishBuilding, ports.PublishDeploying, ports.PublishLive, ports.PublishLive}
	for i, w := range want {
		got, err := e.svc.PublishStatus(ctx, alice, a.ID, p.ID)
		if err != nil || got.Phase != w {
			t.Fatalf("call %d: %+v %v, want %s", i, got, err, w)
		}
		if stored, _ := e.store.GetPublish(ctx, p.ID); stored.Phase != w {
			t.Fatalf("call %d: stored %s", i, stored.Phase)
		}
	}

	p2, _ := e.svc.Publish(ctx, alice, a.ID)
	// A failure from before the publish started is an earlier build's.
	e.builder.Statuses = []ports.BuildStatus{{Phase: ports.BuildFailed, Revision: p2.CommitSHA, Observed: true, Message: "old failure",
		Since: p2.StartedAt.Add(-time.Minute)}}
	if got, err := e.svc.PublishStatus(ctx, alice, a.ID, p2.ID); err != nil || got.Phase != ports.PublishBuilding {
		t.Fatalf("earlier failure: %+v %v", got, err)
	}
	e.builder.Statuses = []ports.BuildStatus{{Phase: ports.BuildFailed, Revision: p2.CommitSHA, Observed: true, Message: "npm ci failed",
		Since: p2.StartedAt.Add(time.Second)}}
	got, err := e.svc.PublishStatus(ctx, alice, a.ID, p2.ID)
	if err != nil || got.Phase != ports.PublishFailed || got.Message != "npm ci failed" {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := e.svc.PublishStatus(ctx, alice, "c1/ns1/other", p2.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("publish of another app: %v", err)
	}
}

// A manifest the runtime refuses is found before anything is pushed: main
// does not move and no build starts, so the new code never goes live.
func TestPublish_InvalidAppRefusedBeforeMerge(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	e.committedFirstRound(t, s, "web/App.tsx", "v2")
	before := e.git.Branch(ref("shop"), ports.BranchMain)
	e.runtime.CheckErr = errors.Join(ports.ErrInvalidApp, errors.New("spec.service.env sets RCS_FOO"))
	_, err := e.svc.Publish(ctx, alice, a.ID)
	var se *Error
	if !errors.As(err, &se) || se.Status != 422 || se.Code != "INVALID_APP" {
		t.Fatalf("err %v", err)
	}
	if after := e.git.Branch(ref("shop"), ports.BranchMain); after.Head != before.Head {
		t.Fatal("main moved")
	}
	if len(e.builder.Specs) != 0 || len(e.runtime.Deploys) != 0 {
		t.Fatal("built or deployed")
	}
	// The first check is CreateApp's, without a manifest.
	if d := e.runtime.Checked; len(d) != 2 || d[1].Manifest == nil || d[1].Ref != ref("shop") {
		t.Fatalf("checked %+v", d)
	}
}

// A draft that still has conflict markers is not published.
func TestPublish_UnresolvedConflicts409(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	e.committedFirstRound(t, s, "README.md", "<<<<<<< studio/draft\nmine\n=======\ntheirs\n>>>>>>> main\n")
	before := e.git.Branch(ref("shop"), ports.BranchMain)
	_, err := e.svc.Publish(ctx, alice, a.ID)
	var se *Error
	if !errors.As(err, &se) || se.Status != 409 || se.Code != "UNRESOLVED_CONFLICTS" || !strings.Contains(se.Message, "README.md") {
		t.Fatalf("err %v", err)
	}
	if after := e.git.Branch(ref("shop"), ports.BranchMain); after.Head != before.Head || len(e.builder.Specs) != 0 {
		t.Fatal("published")
	}
}

// A workload of the same name that studio did not create is never replaced.
func TestPublish_NameTaken409(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	before := e.git.Branch(ref("shop"), ports.BranchMain)
	e.runtime.CheckErr = errors.Join(ports.ErrNameTaken, errors.New("Capp shop exists and does not track this app's image"))
	_, err := e.svc.Publish(ctx, alice, a.ID)
	var se *Error
	if !errors.As(err, &se) || se.Status != 409 || se.Code != "NAME_TAKEN" || !strings.Contains(se.Message, "Capp shop") {
		t.Fatalf("err %v", err)
	}
	if after := e.git.Branch(ref("shop"), ports.BranchMain); after.Head != before.Head || len(e.builder.Specs) != 0 {
		t.Fatal("published")
	}
	e.runtime.CheckErr = nil
	e.builder.CheckErr = errors.Join(ports.ErrNameTaken, errors.New("ImageBuild shop pushes another image"))
	if _, err := e.svc.Publish(ctx, alice, a.ID); !errors.As(err, &se) || se.Code != "NAME_TAKEN" {
		t.Fatalf("image build: %v", err)
	}
}

// Creating an app whose name a foreign Capp or ImageBuild holds is refused
// before the repository is created.
func TestCreateApp_NameTaken409(t *testing.T) {
	e := newEnv(t)
	e.runtime.CheckErr = errors.Join(ports.ErrNameTaken, errors.New("Capp shop exists"))
	_, _, err := e.svc.CreateApp(ctx, alice, "c1", "ns1", "shop")
	var se *Error
	if !errors.As(err, &se) || se.Status != 409 || se.Code != "NAME_TAKEN" {
		t.Fatalf("err %v", err)
	}
	if e.git.Branch(ref("shop"), ports.BranchMain) != nil {
		t.Fatal("repository created")
	}
	if d := e.runtime.Checked; len(d) != 1 || d[0].Image != "registry.example.com/rcs-apps/c1/ns1/shop" || d[0].Manifest != nil {
		t.Fatalf("checked %+v", d)
	}
}

// A deploy that fails after the build started is recorded as a failed
// publish, and functions it created are remembered so a later publish can
// delete them.
func TestPublish_ApplyFailureRecorded(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	e.committedFirstRound(t, s, "rcs-app.yaml", portstest.Manifest("shop")+withFunction)
	e.runtime.Err = errors.New("function report: quota exceeded")
	e.runtime.Partial = []string{"report"}
	if _, err := e.svc.Publish(ctx, alice, a.ID); err == nil {
		t.Fatal("no error")
	}
	ps, _ := e.store.ListPublishes(ctx, a.ID)
	if len(ps) != 1 || ps[0].Phase != ports.PublishFailed || !strings.Contains(ps[0].Message, "quota exceeded") {
		t.Fatalf("publishes %+v", ps)
	}
	if got, _ := e.store.GetApp(ctx, a.ID); !slices.Equal(got.Functions, []string{"report"}) {
		t.Fatalf("functions %v", got.Functions)
	}
}

// An older publish that a newer one replaced does not stay "building".
func TestPublishStatus_Superseded(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	p1, err := e.svc.Publish(ctx, alice, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.advance(time.Second)
	p2, err := e.svc.Publish(ctx, alice, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.builder.Statuses = []ports.BuildStatus{{Phase: ports.BuildBuilding, Revision: p2.CommitSHA, Observed: true}}
	got, err := e.svc.PublishStatus(ctx, alice, a.ID, p1.ID)
	if err != nil || got.Phase != ports.PublishSuperseded {
		t.Fatalf("%+v %v", got, err)
	}
	if got, _ := e.svc.PublishStatus(ctx, alice, a.ID, p2.ID); got.Phase != ports.PublishBuilding {
		t.Fatalf("newest %+v", got)
	}
}
