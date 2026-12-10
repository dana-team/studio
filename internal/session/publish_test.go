package session

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/ports/portstest"
	"github.com/dana-team/studio/internal/prereq"
)

// fakePrereqs reports every item ok unless missing names it.
type fakePrereqs struct{ missing []string }

func (f *fakePrereqs) Check(ctx context.Context, c ports.Caller, cluster, ns string) ([]prereq.Item, error) {
	var items []prereq.Item
	for _, id := range []string{"registry-secret", "git-secret", "cfunc-pool", "nfs"} {
		st := prereq.OK
		if slices.Contains(f.missing, id) {
			st = prereq.Missing
		}
		items = append(items, prereq.Item{ID: id, Status: st, Message: id + " " + st})
	}
	return items, nil
}

// committedRound runs one round that writes path and waits for its commit.
func (e *env) committedRound(t *testing.T, s ports.Session, n int, path, content string) {
	t.Helper()
	e.model.Add(portstest.Write(path, content), portstest.Finish("ok"))
	if _, err := e.svc.SendMessage(ctx, alice, s.ID, "change "+path); err != nil {
		t.Fatal(err)
	}
	if r := e.waitRound(t, s.ID, n); r.Status != ports.RoundCommitted {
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
	e.committedRound(t, s, 1, "rcs-app.yaml", portstest.Manifest("shop")+withFunction)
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
	if b.Revision != main.Head || b.GitURL != a.CloneURL || b.OutputImage != "registry.example.com/rcs-apps/c1/ns1/shop:latest" ||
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
	e.committedRound(t, s, 1, "web/x.ts", "x")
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
	e.committedRound(t, s, 1, "web/App.tsx", "mine")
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
	e.committedRound(t, s, 1, "rcs-app.yaml", portstest.Manifest("shop")+withFunction)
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
	e.svc.SendMessage(ctx, alice, s.ID, "go")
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
	e.builder.Statuses = []ports.BuildStatus{{Phase: ports.BuildFailed, Revision: p2.CommitSHA, Observed: true, Message: "npm ci failed"}}
	got, err := e.svc.PublishStatus(ctx, alice, a.ID, p2.ID)
	if err != nil || got.Phase != ports.PublishFailed || got.Message != "npm ci failed" {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := e.svc.PublishStatus(ctx, alice, "c1/ns1/other", p2.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("publish of another app: %v", err)
	}
}
