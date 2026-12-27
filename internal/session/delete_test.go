package session

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/ports"
)

func codeOf(err error) string {
	var ue *Error
	if errors.As(err, &ue) {
		return ue.Code
	}
	return ""
}

func TestDeleteApp_RemovesObjectsThenWaitsForTheRepo(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	if err := e.store.SetAppFunctions(ctx, a.ID, []string{"report"}); err != nil {
		t.Fatal(err)
	}
	got, removed, err := e.svc.DeleteApp(ctx, bob, a.ID)
	if err != nil || removed {
		t.Fatalf("delete: %v removed %v", err, removed)
	}
	if got.Phase() != ports.AppPendingDeletion || got.Deletion.RequestedBy != "bob" || got.Deletion.Repo.ID != "id:"+a.ID {
		t.Fatalf("app %+v", got.Deletion)
	}
	// Everything went as the caller.
	if !slices.Equal(e.preview.Destroyed, []ports.RepoRef{ref("shop")}) || e.preview.DestroyedBy[0].Username != "bob" {
		t.Fatalf("workspace: %v %v", e.preview.Destroyed, e.preview.DestroyedBy)
	}
	if len(e.runtime.Removed) != 1 || !slices.Equal(e.runtime.Removed[0].PreviousFunctions, []string{"report"}) ||
		e.runtime.Removed[0].Image != "registry.example.com/rcs-apps/c1/ns1/shop" || e.runtime.Removed[0].Repo.CloneURL != a.CloneURL {
		t.Fatalf("runtime: %+v", e.runtime.Removed)
	}
	if len(e.builder.Removed) != 1 || e.builder.Removed[0].OutputImage != "registry.example.com/rcs-apps/c1/ns1/shop" {
		t.Fatalf("build: %+v", e.builder.Removed)
	}
	if !e.git.Marked[a.ID] {
		t.Fatal("repository not marked for deletion")
	}
	// Listed as pending deletion until the git host removes the repository.
	list, _ := e.svc.ListApps(ctx, alice, "c1", "ns1")
	if len(list) != 1 || list[0].Phase() != ports.AppPendingDeletion {
		t.Fatalf("list %+v", list)
	}
	if n, err := e.svc.FinishDeletions(ctx); n != 0 || err != nil {
		t.Fatalf("finish before removal: %d %v", n, err)
	}
	e.git.Remove(ref("shop"))
	if n, err := e.svc.FinishDeletions(ctx); n != 1 || err != nil {
		t.Fatalf("finish: %d %v", n, err)
	}
	if _, err := e.svc.GetApp(ctx, alice, a.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("app kept: %v", err)
	}
	// The name is free again.
	if _, _, err := e.svc.CreateApp(ctx, alice, "c1", "ns1", "shop"); err != nil {
		t.Fatalf("reuse: %v", err)
	}
}

func TestDeleteApp_PendingRefusesEverything(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	if _, _, err := e.svc.DeleteApp(ctx, alice, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.CreateApp(ctx, alice, "c1", "ns1", "shop"); codeOf(err) != "APP_PENDING_DELETION" {
		t.Fatalf("create: %v", err)
	}
	if _, _, err := e.svc.StartSession(ctx, alice, a.ID); codeOf(err) != "APP_DELETED" {
		t.Fatalf("session: %v", err)
	}
	if _, err := e.svc.Publish(ctx, alice, a.ID); codeOf(err) != "APP_DELETED" {
		t.Fatalf("publish: %v", err)
	}
	if _, _, err := e.svc.AppAccess(ctx, a.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("login: %v", err)
	}
	// Deleting again does nothing more.
	got, _, err := e.svc.DeleteApp(ctx, alice, a.ID)
	if err != nil || got.Phase() != ports.AppPendingDeletion || e.git.Deletes != 1 || len(e.runtime.Removed) != 1 {
		t.Fatalf("again: %v deletes %d removes %d", err, e.git.Deletes, len(e.runtime.Removed))
	}
}

// A step that fails leaves the app deleting with the reason; deleting again
// resumes, and keeps who asked first.
func TestDeleteApp_FailureIsRecordedAndResumes(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	e.runtime.RemoveErr = &cappbackend.Error{Status: 403, Code: "FORBIDDEN", Message: "cannot delete capps"}
	if _, _, err := e.svc.DeleteApp(ctx, bob, a.ID); err == nil {
		t.Fatal("delete went on past a failure")
	}
	got, _ := e.svc.GetApp(ctx, alice, a.ID)
	if got.Phase() != ports.AppDeleting || got.Deletion.Error == "" || got.Deletion.RequestedBy != "bob" || e.git.Deletes != 0 {
		t.Fatalf("after failure: %+v deletes %d", got.Deletion, e.git.Deletes)
	}
	// Deleting refuses sessions even before the repository is marked.
	if _, _, err := e.svc.StartSession(ctx, alice, a.ID); codeOf(err) != "APP_DELETED" {
		t.Fatalf("session: %v", err)
	}
	e.runtime.RemoveErr = nil
	e.advance(time.Hour)
	got, _, err := e.svc.DeleteApp(ctx, alice, a.ID)
	if err != nil || got.Phase() != ports.AppPendingDeletion || got.Deletion.Error != "" || got.Deletion.RequestedBy != "bob" {
		t.Fatalf("resume: %v %+v", err, got.Deletion)
	}
	if !got.Deletion.Repo.MarkedAt.Equal(e.now) {
		t.Fatalf("marked at %v", got.Deletion.Repo.MarkedAt)
	}
}

func TestDeleteApp_RepoMarkingFailureIsRecorded(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	e.git.DeleteErr = errors.New("gitlab: DELETE /projects/42: HTTP 403")
	if _, _, err := e.svc.DeleteApp(ctx, alice, a.ID); err == nil {
		t.Fatal("no error")
	}
	if got, _ := e.svc.GetApp(ctx, alice, a.ID); got.Phase() != ports.AppDeleting || got.Deletion.Error == "" {
		t.Fatalf("got %+v", got.Deletion)
	}
}

// A repository that is already gone ends the delete at once.
func TestDeleteApp_RepoAlreadyGone(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	e.git.Remove(ref("shop"))
	if _, removed, err := e.svc.DeleteApp(ctx, alice, a.ID); err != nil || !removed {
		t.Fatalf("got %v removed %v", err, removed)
	}
	if _, err := e.store.GetApp(ctx, a.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("app kept: %v", err)
	}
}

// Another user's live session refuses the delete; the caller's own session
// is ended by it.
func TestDeleteApp_Sessions(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	var le *LockedError
	if _, _, err := e.svc.DeleteApp(ctx, bob, a.ID); !errors.As(err, &le) || le.Owner != "alice" {
		t.Fatalf("bob: %v", err)
	}
	if got, _ := e.svc.GetApp(ctx, alice, a.ID); got.Phase() != ports.AppActive {
		t.Fatalf("refused delete changed the app: %+v", got.Deletion)
	}
	if _, _, err := e.svc.DeleteApp(ctx, alice, a.ID); err != nil {
		t.Fatalf("alice: %v", err)
	}
	if got, _ := e.store.GetSession(ctx, s.ID); got.Status != ports.SessionEnded {
		t.Fatalf("session %s", got.Status)
	}
	if ev, ok := eventOf(e.events(t, s.ID), "session.ended"); !ok || string(ev.Data) != `{"reason":"app_deleted"}` {
		t.Fatalf("ended event %+v", ev)
	}
}

// A session whose lease expired does not hold the app up.
func TestDeleteApp_AbandonedSessionEnded(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	s := e.session(t, alice, a.ID)
	e.advance(LockTTL + time.Minute)
	if _, _, err := e.svc.DeleteApp(ctx, bob, a.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.store.GetSession(ctx, s.ID); got.Status != ports.SessionEnded {
		t.Fatalf("session %s", got.Status)
	}
}

func TestDeleteApp_WhilePublishing409(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	e.svc.mu.Lock()
	e.svc.publishing[a.ID] = true
	e.svc.mu.Unlock()
	if _, _, err := e.svc.DeleteApp(ctx, alice, a.ID); codeOf(err) != "PUBLISH_RUNNING" {
		t.Fatalf("got %v", err)
	}
	if len(e.runtime.Removed) != 0 {
		t.Fatal("removed while publishing")
	}
}

// A project marked for deletion outside studio is not adopted by a new app.
func TestCreateApp_RepoPendingDeletion409(t *testing.T) {
	e := newEnv(t)
	e.git.Marked[ref("shop").ID()] = true
	if _, _, err := e.svc.CreateApp(ctx, alice, "c1", "ns1", "shop"); codeOf(err) != "REPO_PENDING_DELETION" {
		t.Fatalf("got %v", err)
	}
}

func TestFinishDeletions_ErrorsDoNotStopOthers(t *testing.T) {
	e := newEnv(t)
	for _, n := range []string{"one", "two"} {
		a := e.app(t, n)
		if _, _, err := e.svc.DeleteApp(ctx, alice, a.ID); err != nil {
			t.Fatal(err)
		}
	}
	e.git.GoneErr = errors.New("gitlab down")
	if n, err := e.svc.FinishDeletions(ctx); n != 0 || err == nil {
		t.Fatalf("got %d %v", n, err)
	}
	e.git.GoneErr = nil
	e.git.Remove(ref("two"))
	if n, err := e.svc.FinishDeletions(ctx); n != 1 || err != nil {
		t.Fatalf("got %d %v", n, err)
	}
	if got, err := e.svc.GetApp(ctx, alice, ref("one").ID()); err != nil || got.Phase() != ports.AppPendingDeletion {
		t.Fatalf("one: %+v %v", got, err)
	}
}

// Deleting an app while the caller's own session is still starting cancels
// the start and waits for it: the workspace it was creating is removed with
// the app's other objects, and the start says why it stopped.
func TestDeleteApp_CancelsOwnStartingSession(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	entered, release := make(chan struct{}, 1), make(chan struct{})
	// The workspace is created whether or not the start is cancelled, as
	// when the create had already reached the cluster.
	e.preview.EnsureWait = func(ctx context.Context) error {
		entered <- struct{}{}
		select {
		case <-ctx.Done():
		case <-release:
		}
		return nil
	}
	done := make(chan error, 1)
	go func() { _, _, err := e.svc.StartSession(ctx, alice, a.ID); done <- err }()
	<-entered
	got, _, err := e.svc.DeleteApp(ctx, alice, a.ID)
	close(release)
	if err != nil || got.Phase() != ports.AppPendingDeletion {
		t.Fatalf("delete: %v %+v", err, got.Deletion)
	}
	if err := <-done; codeOf(err) != "APP_DELETED" {
		t.Fatalf("start: %v", err)
	}
	if ag := e.preview.AgentFor(ref("shop")); ag != nil {
		t.Fatal("the starting session's workspace outlived the delete")
	}
	if _, err := e.store.ActiveSessionFor(ctx, a.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("a session is still live: %v", err)
	}
}

// A project restored in GitLab while the app is pending deletion is marked
// again by a repeated delete, so the app does not stay pending for good.
func TestDeleteApp_RestoredRepoIsMarkedAgain(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	if _, _, err := e.svc.DeleteApp(ctx, alice, a.ID); err != nil {
		t.Fatal(err)
	}
	e.git.Restore(ref("shop"))
	e.advance(time.Hour)
	got, removed, err := e.svc.DeleteApp(ctx, alice, a.ID)
	if err != nil || removed || got.Phase() != ports.AppPendingDeletion {
		t.Fatalf("again: %v removed %v %+v", err, removed, got.Deletion)
	}
	if !e.git.Marked[a.ID] || e.git.Deletes != 2 || !got.Deletion.Repo.MarkedAt.Equal(e.now) {
		t.Fatalf("marked %v deletes %d at %v", e.git.Marked[a.ID], e.git.Deletes, got.Deletion.Repo.MarkedAt)
	}
	// Only the repository: the app's objects were removed the first time.
	if len(e.runtime.Removed) != 1 {
		t.Fatalf("removes %d", len(e.runtime.Removed))
	}
	// Once GitLab removes it, deleting again ends the delete.
	e.git.Remove(ref("shop"))
	if _, removed, err := e.svc.DeleteApp(ctx, alice, a.ID); err != nil || !removed {
		t.Fatalf("after removal: %v removed %v", err, removed)
	}
	if _, err := e.store.GetApp(ctx, a.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("app kept: %v", err)
	}
}

// A request cancelled just after the repository is marked still records the
// mark, so the app is pending deletion and not left deleting.
func TestDeleteApp_CancelledAfterMarkingKeepsTheMark(t *testing.T) {
	e := newEnv(t)
	a := e.app(t, "shop")
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	e.git.AfterDelete = cancel
	if _, _, err := e.svc.DeleteApp(cctx, alice, a.ID); err != nil {
		t.Fatal(err)
	}
	got, err := e.store.GetApp(ctx, a.ID)
	if err != nil || got.Phase() != ports.AppPendingDeletion || got.Deletion.Repo.ID != "id:"+a.ID {
		t.Fatalf("app %+v %v", got.Deletion, err)
	}
}

// A new app of a deleted app's name gets another data directory, named by
// its new repository, and publishing deploys with it.
func TestDeleteApp_NewAppOfTheSameNameGetsNewData(t *testing.T) {
	e := newEnv(t)
	old := e.app(t, "shop")
	if old.DataID == "" {
		t.Fatal("new app without a data id")
	}
	if _, _, err := e.svc.DeleteApp(ctx, alice, old.ID); err != nil {
		t.Fatal(err)
	}
	e.git.Remove(ref("shop"))
	if _, err := e.svc.FinishDeletions(ctx); err != nil {
		t.Fatal(err)
	}
	a := e.app(t, "shop")
	if a.DataID == "" || a.DataID == old.DataID {
		t.Fatalf("data id %q, the old app's was %q", a.DataID, old.DataID)
	}
	if _, err := e.svc.Sync(ctx, alice, a.ID); err != nil {
		t.Fatal(err)
	}
	if d := e.runtime.Deploys[0]; d.DataID != a.DataID {
		t.Fatalf("deployed with data id %q, want %q", d.DataID, a.DataID)
	}
}
