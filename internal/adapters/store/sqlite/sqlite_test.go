package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dana-team/studio/internal/ports"
)

var ctx = context.Background()

func open(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "studio.db")
	s, err := Open(Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, path
}

var t0 = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

func TestLock_SecondSessionDenied(t *testing.T) {
	s, _ := open(t)
	if _, ok, err := s.AcquireLock(ctx, "c/n/a", "s1", "alice", 2*time.Minute, t0); !ok || err != nil {
		t.Fatalf("first: %v %v", ok, err)
	}
	held, ok, err := s.AcquireLock(ctx, "c/n/a", "s2", "bob", 2*time.Minute, t0.Add(time.Minute))
	if ok || err != nil || held.Owner != "alice" || held.SessionID != "s1" || !held.ExpiresAt.Equal(t0.Add(2*time.Minute)) {
		t.Fatalf("second: %+v %v %v", held, ok, err)
	}
}

func TestLock_SameSessionRenews(t *testing.T) {
	s, _ := open(t)
	if _, _, err := s.AcquireLock(ctx, "c/n/a", "s1", "alice", 2*time.Minute, t0); err != nil {
		t.Fatal(err)
	}
	l, ok, err := s.AcquireLock(ctx, "c/n/a", "s1", "alice", 2*time.Minute, t0.Add(90*time.Second))
	if !ok || err != nil || !l.ExpiresAt.Equal(t0.Add(210*time.Second)) {
		t.Fatalf("renew: %+v %v %v", l, ok, err)
	}
}

func TestLock_ExpiredTakenOver(t *testing.T) {
	s, _ := open(t)
	if _, _, err := s.AcquireLock(ctx, "c/n/a", "s1", "alice", 2*time.Minute, t0); err != nil {
		t.Fatal(err)
	}
	l, ok, err := s.AcquireLock(ctx, "c/n/a", "s2", "bob", 2*time.Minute, t0.Add(3*time.Minute))
	if !ok || err != nil || l.Owner != "bob" {
		t.Fatalf("takeover: %+v %v %v", l, ok, err)
	}
	if err := s.ReleaseLock(ctx, "c/n/a", "s1"); err != nil { // the old holder's release does nothing
		t.Fatal(err)
	}
	if held, ok, _ := s.AcquireLock(ctx, "c/n/a", "s3", "carol", 2*time.Minute, t0.Add(3*time.Minute)); ok || held.Owner != "bob" {
		t.Fatalf("release by old holder removed the new lease: %+v", held)
	}
}

func TestLock_Concurrent(t *testing.T) {
	s, _ := open(t)
	var won atomic.Int32
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ok, err := s.AcquireLock(ctx, "c/n/a", string(rune('a'+i)), "u", time.Minute, t0)
			if err != nil {
				t.Error(err)
			}
			if ok {
				won.Add(1)
			}
		}()
	}
	wg.Wait()
	if won.Load() != 1 {
		t.Fatalf("%d sessions acquired the lock", won.Load())
	}
}

func TestStartRound_OneAtATime(t *testing.T) {
	s, _ := open(t)
	r, err := s.StartRound(ctx, "s1", "build it")
	if err != nil || r.N != 1 || r.Status != ports.RoundRunning {
		t.Fatalf("first: %+v %v", r, err)
	}
	if _, err := s.StartRound(ctx, "s1", "again"); !errors.Is(err, ports.ErrRoundRunning) {
		t.Fatalf("second: %v", err)
	}
	r.Status, r.CommitSHA = ports.RoundCommitted, "abc"
	if err := s.FinishRound(ctx, r); err != nil {
		t.Fatal(err)
	}
	r2, err := s.StartRound(ctx, "s1", "next")
	if err != nil || r2.N != 2 {
		t.Fatalf("third: %+v %v", r2, err)
	}
	rounds, _ := s.ListRounds(ctx, "s1")
	if len(rounds) != 2 || rounds[0].CommitSHA != "abc" || rounds[0].EndedAt == nil {
		t.Fatalf("rounds: %+v", rounds)
	}
}

func TestEvents_SeqAndAfter(t *testing.T) {
	s, _ := open(t)
	for _, typ := range []string{"a", "b", "c"} {
		if _, err := s.AppendEvent(ctx, "s1", typ, map[string]string{"k": typ}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.AppendEvent(ctx, "s2", "other", nil); err != nil {
		t.Fatal(err)
	}
	ev, err := s.EventsAfter(ctx, "s1", 1)
	if err != nil || len(ev) != 2 || ev[0].Seq != 2 || ev[1].Type != "c" || string(ev[1].Data) != `{"k":"c"}` {
		t.Fatalf("after 1: %+v %v", ev, err)
	}
}

func TestOverlay_WriteDeleteClear(t *testing.T) {
	s, _ := open(t)
	if err := s.PutOverlay(ctx, "s1", "a", []byte("A")); err != nil {
		t.Fatal(err)
	}
	if err := s.PutOverlay(ctx, "s1", "b", []byte("B")); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteOverlay(ctx, "s1", "b"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteOverlay(ctx, "s1", "c"); err != nil {
		t.Fatal(err)
	}
	ch, err := s.Overlay(ctx, "s1")
	slices.Sort(ch.Delete)
	if err != nil || len(ch.Write) != 1 || string(ch.Write["a"]) != "A" || !slices.Equal(ch.Delete, []string{"b", "c"}) {
		t.Fatalf("overlay: %+v %v", ch, err)
	}
	if err := s.PutOverlay(ctx, "s1", "c", []byte("C")); err != nil { // a write after a delete wins
		t.Fatal(err)
	}
	if ch, _ := s.Overlay(ctx, "s1"); string(ch.Write["c"]) != "C" || slices.Contains(ch.Delete, "c") {
		t.Fatalf("rewrite: %+v", ch)
	}
	if err := s.ClearOverlay(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	if ch, _ := s.Overlay(ctx, "s1"); len(ch.Write) != 0 || len(ch.Delete) != 0 {
		t.Fatalf("cleared: %+v", ch)
	}
}

func app() ports.App {
	return ports.App{ID: "c/n/a", Cluster: "c", Namespace: "n", Name: "a", CloneURL: "https://g/a.git", Template: "ts-react-hono", TemplateVersion: "1", CreatedBy: "alice", CreatedAt: t0}
}

func TestApp_DuplicateIsErrExists(t *testing.T) {
	s, _ := open(t)
	if err := s.CreateApp(ctx, app()); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateApp(ctx, app()); !errors.Is(err, ports.ErrExists) {
		t.Fatalf("got %v", err)
	}
	if _, err := s.GetApp(ctx, "x/y/z"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
	if err := s.SetAppFunctions(ctx, "c/n/a", []string{"a-daily"}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetApp(ctx, "c/n/a")
	list, _ := s.ListApps(ctx, "c", "n")
	if got.CloneURL != "https://g/a.git" || !got.CreatedAt.Equal(t0) || got.Functions[0] != "a-daily" || len(list) != 1 {
		t.Fatalf("got %+v %+v", got, list)
	}
}

func TestSessionsAndPublishes(t *testing.T) {
	s, _ := open(t)
	sess := ports.Session{ID: "s1", AppID: "c/n/a", Owner: "alice", Status: ports.SessionActive, CreatedAt: t0, LastSeen: t0}
	if err := s.CreateSession(ctx, sess); err != nil {
		t.Fatal(err)
	}
	sess.DraftHead = "abc"
	if err := s.UpdateSession(ctx, sess); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ActiveSessionFor(ctx, "c/n/a"); err != nil || got.DraftHead != "abc" {
		t.Fatalf("active: %+v %v", got, err)
	}
	sess.Status = ports.SessionEnded
	if err := s.UpdateSession(ctx, sess); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ActiveSessionFor(ctx, "c/n/a"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("ended session still active: %v", err)
	}
	p := ports.Publish{ID: "p1", AppID: "c/n/a", Kind: "publish", CommitSHA: "abc", Phase: ports.PublishBuilding, StartedBy: "alice", StartedAt: t0, UpdatedAt: t0}
	if err := s.CreatePublish(ctx, p); err != nil {
		t.Fatal(err)
	}
	p.Phase = ports.PublishLive
	if err := s.UpdatePublish(ctx, p); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetPublish(ctx, "p1")
	list, _ := s.ListPublishes(ctx, "c/n/a")
	if err != nil || got.Phase != ports.PublishLive || len(list) != 1 {
		t.Fatalf("publish: %+v %v", got, err)
	}
}

func TestReopen_KeepsData(t *testing.T) {
	s, path := open(t)
	if err := s.CreateApp(ctx, app()); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s2.Close() }()
	if _, err := s2.GetApp(ctx, "c/n/a"); err != nil {
		t.Fatal(err)
	}
}

// A write from a stale copy never brings an ended session back.
func TestUpdateSession_NeverRevivesEnded(t *testing.T) {
	s, _ := open(t)
	sess := ports.Session{ID: "s1", AppID: "c/n/a", Owner: "alice", Status: ports.SessionStarting, CreatedAt: t0, LastSeen: t0}
	if err := s.CreateSession(ctx, sess); err != nil {
		t.Fatal(err)
	}
	stale := sess
	sess.Status = ports.SessionEnded
	if err := s.UpdateSession(ctx, sess); err != nil {
		t.Fatal(err)
	}
	stale.Status, stale.DraftHead = ports.SessionActive, "abc"
	if err := s.UpdateSession(ctx, stale); !errors.Is(err, ports.ErrSessionEnded) {
		t.Fatalf("stale write: %v", err)
	}
	if got, _ := s.GetSession(ctx, "s1"); got.Status != ports.SessionEnded {
		t.Fatalf("revived: %+v", got)
	}
	if err := s.UpdateSession(ctx, ports.Session{ID: "nope", Status: ports.SessionActive}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
}

// The newest instance holds the Store; a release frees it only for its holder.
func TestInstanceClaim(t *testing.T) {
	s, _ := open(t)
	if prev, err := s.ClaimInstance(ctx, "a"); err != nil || prev != "" {
		t.Fatalf("first claim: %q %v", prev, err)
	}
	if prev, err := s.ClaimInstance(ctx, "b"); err != nil || prev != "a" {
		t.Fatalf("second claim: %q %v", prev, err)
	}
	if h, _ := s.InstanceHolder(ctx); h != "b" {
		t.Fatalf("holder %q", h)
	}
	if err := s.ReleaseInstance(ctx, "a"); err != nil { // no longer the holder: nothing changes
		t.Fatal(err)
	}
	if h, _ := s.InstanceHolder(ctx); h != "b" {
		t.Fatalf("holder after a stale release %q", h)
	}
	if err := s.ReleaseInstance(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	if prev, _ := s.ClaimInstance(ctx, "c"); prev != "" {
		t.Fatalf("claim after release: previous %q", prev)
	}
}

func TestStaleSessionsAndUnfinished(t *testing.T) {
	s, _ := open(t)
	for _, a := range []string{"c/n/a", "c/m/b"} {
		if err := s.CreateApp(ctx, ports.App{ID: a, Cluster: "c", Namespace: a[2:3], Name: a[4:], CreatedAt: t0}); err != nil {
			t.Fatal(err)
		}
	}
	sessions := []ports.Session{
		{ID: "old-active", AppID: "c/n/a", Owner: "alice", Status: ports.SessionActive, LastSeen: t0},
		{ID: "old-starting", AppID: "c/n/a", Owner: "alice", Status: ports.SessionStarting, LastSeen: t0.Add(500 * time.Millisecond)},
		{ID: "old-ended", AppID: "c/n/a", Owner: "alice", Status: ports.SessionEnded, LastSeen: t0},
		{ID: "fresh", AppID: "c/m/b", Owner: "bob", Status: ports.SessionActive, LastSeen: t0.Add(20 * time.Minute)},
	}
	for _, x := range sessions {
		x.CreatedAt = t0
		if err := s.CreateSession(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	stale, err := s.StaleSessions(ctx, t0.Add(10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(stale))
	for _, x := range stale {
		ids = append(ids, x.ID)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []string{"old-active", "old-starting"}) {
		t.Fatalf("stale %v", ids)
	}
	// The cutoff is exact even where RFC 3339 text would sort wrongly
	// (".5Z" sorts before "Z").
	if stale, _ := s.StaleSessions(ctx, t0.Add(time.Second)); len(stale) != 2 {
		t.Fatalf("cutoff t0+1s: %d", len(stale))
	}
	if stale, _ := s.StaleSessions(ctx, t0.Add(400*time.Millisecond)); len(stale) != 1 || stale[0].ID != "old-active" {
		t.Fatalf("cutoff t0+400ms: %+v", stale)
	}

	apps, err := s.AllApps(ctx)
	if err != nil || len(apps) != 2 {
		t.Fatalf("all apps %d %v", len(apps), err)
	}

	for i, phase := range []string{ports.PublishBuilding, ports.PublishDeploying, ports.PublishLive, ports.PublishFailed, ports.PublishSuperseded} {
		p := ports.Publish{ID: phase, AppID: "c/n/a", Kind: "publish", Phase: phase, StartedAt: t0.Add(time.Duration(i) * time.Second), UpdatedAt: t0}
		if err := s.CreatePublish(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	unfinished, err := s.UnfinishedPublishes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	phases := make([]string, 0, len(unfinished))
	for _, p := range unfinished {
		phases = append(phases, p.Phase)
	}
	slices.Sort(phases)
	if !slices.Equal(phases, []string{ports.PublishBuilding, ports.PublishDeploying}) {
		t.Fatalf("unfinished %v", phases)
	}
}

func TestApp_DeletionPhases(t *testing.T) {
	s, _ := open(t)
	if err := s.CreateApp(ctx, app()); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetApp(ctx, "c/n/a"); got.Deletion != nil || got.Phase() != ports.AppActive {
		t.Fatalf("new app: %+v", got.Deletion)
	}
	d := ports.AppDeletion{RequestedBy: "bob", RequestedAt: t0, Error: "capp-backend: 502"}
	if err := s.SetAppDeletion(ctx, "c/n/a", d); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetApp(ctx, "c/n/a")
	if got.Phase() != ports.AppDeleting || got.Deletion.RequestedBy != "bob" || !got.Deletion.RequestedAt.Equal(t0) || got.Deletion.Error != "capp-backend: 502" {
		t.Fatalf("deleting: %+v", got.Deletion)
	}
	d.Error, d.Repo = "", &ports.RepoDeletion{ID: "42", MarkedAt: t0.Add(time.Minute)}
	if err := s.SetAppDeletion(ctx, "c/n/a", d); err != nil {
		t.Fatal(err)
	}
	list, _ := s.ListApps(ctx, "c", "n")
	if len(list) != 1 || list[0].Phase() != ports.AppPendingDeletion || list[0].Deletion.Repo.ID != "42" {
		t.Fatalf("pending: %+v", list)
	}
	if err := s.SetAppDeletion(ctx, "x/y/z", d); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("missing app: %v", err)
	}
}

// DeleteApp forgets the app and everything kept about it, and nothing of
// another app.
func TestDeleteApp_ForgetsEverything(t *testing.T) {
	s, _ := open(t)
	other := app()
	other.ID, other.Name = "c/n/b", "b"
	for _, a := range []ports.App{app(), other} {
		if err := s.CreateApp(ctx, a); err != nil {
			t.Fatal(err)
		}
		sid := "s-" + a.Name
		if err := s.CreateSession(ctx, ports.Session{ID: sid, AppID: a.ID, Owner: "alice", Status: ports.SessionEnded, CreatedAt: t0, LastSeen: t0}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.StartRound(ctx, sid, "hi"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AppendEvent(ctx, sid, "x", map[string]string{}); err != nil {
			t.Fatal(err)
		}
		if err := s.PutOverlay(ctx, sid, "f", []byte("x")); err != nil {
			t.Fatal(err)
		}
		if err := s.CreatePublish(ctx, ports.Publish{ID: "p-" + a.Name, AppID: a.ID, Phase: ports.PublishLive, StartedAt: t0, UpdatedAt: t0}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.AcquireLock(ctx, a.ID, sid, "alice", time.Hour, t0); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeleteApp(ctx, "c/n/a"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetApp(ctx, "c/n/a"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("app kept: %v", err)
	}
	if _, err := s.GetSession(ctx, "s-a"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("session kept: %v", err)
	}
	if rs, _ := s.ListRounds(ctx, "s-a"); len(rs) != 0 {
		t.Fatalf("rounds kept: %v", rs)
	}
	if evs, _ := s.EventsAfter(ctx, "s-a", 0); len(evs) != 0 {
		t.Fatalf("events kept: %v", evs)
	}
	if ov, _ := s.Overlay(ctx, "s-a"); len(ov.Write) != 0 {
		t.Fatalf("overlay kept: %v", ov)
	}
	if ps, _ := s.ListPublishes(ctx, "c/n/a"); len(ps) != 0 {
		t.Fatalf("publishes kept: %v", ps)
	}
	// The lease is gone: anyone takes the name's lease at once.
	if _, ok, _ := s.AcquireLock(ctx, "c/n/a", "s-new", "bob", time.Minute, t0); !ok {
		t.Fatal("lease kept")
	}
	// The other app is untouched.
	if _, err := s.GetApp(ctx, "c/n/b"); err != nil {
		t.Fatal(err)
	}
	if rs, _ := s.ListRounds(ctx, "s-b"); len(rs) != 1 {
		t.Fatalf("other app's rounds: %v", rs)
	}
	if ps, _ := s.ListPublishes(ctx, "c/n/b"); len(ps) != 1 {
		t.Fatalf("other app's publishes: %v", ps)
	}
	if err := s.DeleteApp(ctx, "c/n/a"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

// A database from before migrations 3 and 4 keeps its apps, active and
// without a data id, so their data stays at the bare app name.
func TestMigrate_AppsFromBeforeDeletionAreActive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "studio.db")
	s, err := Open(Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	// Roll back to schema 2 and write a row the way that schema did.
	for _, q := range []string{
		`ALTER TABLE apps DROP COLUMN deletion`,
		`ALTER TABLE apps DROP COLUMN data_id`,
		`DELETE FROM schema_version WHERE version > 2`,
		`INSERT INTO apps VALUES ('c/n/a','c','n','a','https://g/a.git','','t','1','alice','2026-12-08T12:00:00Z','[]')`,
	} {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			t.Fatal(q, err)
		}
	}
	_ = s.Close()
	s, err = Open(Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	got, err := s.GetApp(ctx, "c/n/a")
	if err != nil || got.Phase() != ports.AppActive || got.DataID != "" {
		t.Fatalf("got %+v %v", got, err)
	}
}

func TestApp_DataIDRoundTrips(t *testing.T) {
	s, err := Open(Options{Path: filepath.Join(t.TempDir(), "studio.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if err := s.CreateApp(ctx, ports.App{ID: "c/n/a", Cluster: "c", Namespace: "n", Name: "a", DataID: "1042"}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetApp(ctx, "c/n/a"); err != nil || got.DataID != "1042" {
		t.Fatalf("got %+v %v", got, err)
	}
}
