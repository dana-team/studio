package imagebuild

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dana-team/studio/internal/cappbackend/backendtest"
	"github.com/dana-team/studio/internal/ports"
)

var (
	ctx   = context.Background()
	alice = ports.Caller{Token: "t-alice", Username: "alice"}
	ref   = ports.RepoRef{Cluster: "c1", Namespace: "ns1", App: "shop"}
)

const repo = "registry.example.com/rcs-apps/c1/ns1/shop"

func init() { rebuildRetries = []time.Duration{time.Millisecond, time.Millisecond} }

func spec(rev string) ports.BuildSpec {
	return ports.BuildSpec{Ref: ref, GitURL: "https://git.example.com/rcs-apps/c1/ns1/shop.git", Revision: rev,
		OutputImage: repo, CloneSecret: "studio-git", PushSecret: "studio-registry"}
}

// stored is an ImageBuild as capp-backend returns it.
func stored(rev, image string, status map[string]any) map[string]any {
	return map[string]any{
		"spec": map[string]any{
			"source": map[string]any{"type": "Git", "git": map[string]any{"url": "https://git.example.com/rcs-apps/c1/ns1/shop.git", "revision": rev}},
			"output": map[string]any{"image": image},
		},
		"status": status,
	}
}

func TestEnsure_CreatesThenUpdatesAndRequestsBuild(t *testing.T) {
	be, client := backendtest.New(t)
	b := New(client)
	if err := b.Ensure(ctx, alice, spec("aaa")); err != nil {
		t.Fatal(err)
	}
	if err := b.Ensure(ctx, alice, spec("bbb")); err != nil {
		t.Fatal(err)
	}
	if got := be.WritesOf("imagebuilds"); !slices.Equal(got, []string{"POST shop", "POST shop/rebuild", "POST shop", "PUT shop", "POST shop/rebuild"}) {
		t.Fatalf("writes %v", got)
	}
	if tag := be.Last("imagebuilds", "shop/rebuild")["tag"]; tag != "bbb" {
		t.Fatalf("rebuild tag %v", tag)
	}
	put := be.Last("imagebuilds", "shop")
	if put["name"] != "shop" {
		t.Fatalf("name %v", put["name"])
	}
	raw, _ := json.Marshal(put["spec"])
	want := `{"buildFile":{"mode":"Present"},"output":{"image":"` + repo + `","pushSecret":"studio-registry"},` +
		`"source":{"git":{"cloneSecret":"studio-git","revision":"bbb","url":"https://git.example.com/rcs-apps/c1/ns1/shop.git"},"type":"Git"}}`
	if string(raw) != want {
		t.Fatalf("spec %s", raw)
	}
}

// The output image is a repository: capp-backend refuses a tag there, and
// each build picks its own.
func TestEnsure_StripsTagFromOutputImage(t *testing.T) {
	be, client := backendtest.New(t)
	s := spec("aaa")
	s.OutputImage = repo + ":latest"
	if err := New(client).Ensure(ctx, alice, s); err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(be.Last("imagebuilds", "shop")["spec"]); !strings.Contains(string(raw), `"image":"`+repo+`"`) {
		t.Fatalf("spec %s", raw)
	}
}

func TestEnsure_SkipsBuildOfBuiltRevision(t *testing.T) {
	be, client := backendtest.New(t)
	be.Put("ns1", "imagebuilds", "shop", stored("aaa", repo, map[string]any{"latestImage": repo + ":aaa@sha256:abc"}))
	if err := New(client).Ensure(ctx, alice, spec("aaa")); err != nil {
		t.Fatal(err)
	}
	if got := be.WritesOf("imagebuilds"); !slices.Equal(got, []string{"POST shop", "PUT shop"}) {
		t.Fatalf("writes %v", got)
	}
}

// Publishing a revision whose build failed builds it again.
func TestEnsure_RebuildsFailedRevision(t *testing.T) {
	be, client := backendtest.New(t)
	be.Put("ns1", "imagebuilds", "shop", stored("aaa", repo, map[string]any{"latestImage": repo + ":old@sha256:abc",
		"conditions": []any{map[string]any{"type": "BuildSucceeded", "status": "False", "message": "BuildRun failed"}}}))
	if err := New(client).Ensure(ctx, alice, spec("aaa")); err != nil {
		t.Fatal(err)
	}
	if got := be.WritesOf("imagebuilds"); !slices.Equal(got, []string{"POST shop", "PUT shop", "POST shop/rebuild"}) {
		t.Fatalf("writes %v", got)
	}
}

func TestEnsure_WaitsForPendingRebuildRequest(t *testing.T) {
	be, client := backendtest.New(t)
	b := New(client)
	be.Refuse["imagebuilds/shop/rebuild"] = []int{409, 409}
	if err := b.Ensure(ctx, alice, spec("aaa")); err != nil {
		t.Fatal(err)
	}
	if got := be.WritesOf("imagebuilds"); len(got) != 4 || got[3] != "POST shop/rebuild" {
		t.Fatalf("writes %v", got)
	}
	be.Refuse["imagebuilds/shop/rebuild"] = []int{409, 409, 409}
	if err := b.Ensure(ctx, alice, spec("bbb")); err == nil {
		t.Fatal("ensure succeeded while the request stayed refused")
	}
}

func TestStatus(t *testing.T) {
	be, client := backendtest.New(t)
	b := New(client)
	if _, err := b.Status(ctx, alice, ref); err == nil {
		t.Fatal("status of a missing build")
	}
	cond := func(typ, status, msg string) map[string]any {
		return map[string]any{"type": typ, "status": status, "message": msg, "lastTransitionTime": "2026-12-21T10:00:00Z"}
	}
	ready := cond("Ready", "True", "ImageBuild is reconciled")
	cases := []struct {
		name   string
		status map[string]any
		want   ports.BuildStatus
	}{
		{"no build yet", map[string]any{}, ports.BuildStatus{Phase: ports.BuildPending}},
		{"built", map[string]any{"latestImage": repo + ":r2@sha256:abc", "conditions": []any{ready, cond("BuildSucceeded", "True", "")}},
			ports.BuildStatus{Phase: ports.BuildSucceeded, LatestImage: repo + ":r2@sha256:abc", Observed: true}},
		{"earlier revision built", map[string]any{"latestImage": repo + ":r1@sha256:abc", "conditions": []any{ready, cond("BuildSucceeded", "True", "")}},
			ports.BuildStatus{Phase: ports.BuildPending, LatestImage: repo + ":r1@sha256:abc"}},
		{"building", map[string]any{"conditions": []any{ready, cond("BuildSucceeded", "Unknown", "BuildRun is running")}},
			ports.BuildStatus{Phase: ports.BuildBuilding, Observed: true}},
		{"failed", map[string]any{"conditions": []any{ready, cond("BuildSucceeded", "False", "BuildRun failed: npm ci")}},
			ports.BuildStatus{Phase: ports.BuildFailed, Observed: true, Since: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)}},
		{"cannot build", map[string]any{"conditions": []any{cond("Ready", "False", "ImageBuildPolicy is missing")}},
			ports.BuildStatus{Phase: ports.BuildFailed, Observed: true}},
	}
	for _, tc := range cases {
		be.Put("ns1", "imagebuilds", "shop", stored("r2", repo, tc.status))
		st, err := b.Status(ctx, alice, ref)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		tc.want.Revision = "r2"
		st.Message = ""
		if st != tc.want {
			t.Errorf("%s: got %+v, want %+v", tc.name, st, tc.want)
		}
	}
}

func TestCheck_ForeignImageBuildNameTaken(t *testing.T) {
	be, client := backendtest.New(t)
	b := New(client)
	if err := b.Check(ctx, alice, spec("")); err != nil {
		t.Fatalf("no build yet: %v", err)
	}
	be.Put("ns1", "imagebuilds", "shop", stored("x", "registry.example.com/team/shop", nil))
	if err := b.Check(ctx, alice, spec("")); !errors.Is(err, ports.ErrNameTaken) {
		t.Fatalf("check: %v", err)
	}
	if err := b.Ensure(ctx, alice, spec("aaa")); !errors.Is(err, ports.ErrNameTaken) {
		t.Fatalf("ensure: %v", err)
	}
	if got := be.WritesOf("imagebuilds"); !slices.Equal(got, []string{"POST shop"}) {
		t.Fatalf("foreign build written: %v", got)
	}
}

func TestImageRefs(t *testing.T) {
	for in, want := range map[string][2]string{
		"host:5000/a/b":          {"host:5000/a/b", ""},
		"host:5000/a/b:abc":      {"host:5000/a/b", "abc"},
		"host/a/b:abc@sha256:00": {"host/a/b", "abc"},
		"host/a/b@sha256:00":     {"host/a/b", ""},
	} {
		if repository(in) != want[0] || tagOf(in) != want[1] {
			t.Errorf("%s: %q %q", in, repository(in), tagOf(in))
		}
	}
}

func TestRemove_DeletesOnlyTheAppsBuild(t *testing.T) {
	be, client := backendtest.New(t)
	b := New(client)
	if err := b.Remove(ctx, alice, spec("")); err != nil {
		t.Fatalf("no build: %v", err)
	}
	be.Put("ns1", "imagebuilds", "shop", stored("x", "registry.example.com/team/shop", nil))
	if err := b.Remove(ctx, alice, spec("")); err != nil {
		t.Fatalf("foreign build: %v", err)
	}
	if be.Get("ns1", "imagebuilds", "shop") == nil || len(be.WritesOf("imagebuilds")) != 0 {
		t.Fatalf("foreign build deleted: %v", be.WritesOf("imagebuilds"))
	}
	be.Put("ns1", "imagebuilds", "shop", stored("aaa", repo+":aaa", nil))
	if err := b.Remove(ctx, alice, spec("")); err != nil {
		t.Fatal(err)
	}
	if be.Get("ns1", "imagebuilds", "shop") != nil || !slices.Equal(be.WritesOf("imagebuilds"), []string{"DELETE shop"}) {
		t.Fatalf("own build kept: %v", be.WritesOf("imagebuilds"))
	}
}
