package imagebuild

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/dana-team/studio/internal/cappbackend/backendtest"
	"github.com/dana-team/studio/internal/ports"
)

var (
	ctx   = context.Background()
	alice = ports.Caller{Token: "t-alice", Username: "alice"}
	ref   = ports.RepoRef{Cluster: "c1", Namespace: "ns1", App: "shop"}
)

func spec(rev string) ports.BuildSpec {
	return ports.BuildSpec{Ref: ref, GitURL: "https://git.example.com/rcs-apps/c1/ns1/shop.git", Revision: rev,
		OutputImage: "registry.example.com/rcs-apps/c1/ns1/shop:latest", CloneSecret: "studio-git", PushSecret: "studio-registry"}
}

func TestEnsure_CreateThenUpdateOn409(t *testing.T) {
	be, client := backendtest.New(t)
	b := New(client)
	if err := b.Ensure(ctx, alice, spec("aaa")); err != nil {
		t.Fatal(err)
	}
	if err := b.Ensure(ctx, alice, spec("bbb")); err != nil {
		t.Fatal(err)
	}
	if got := be.WritesOf("imagebuilds"); !slices.Equal(got, []string{"POST shop", "POST shop", "PUT shop"}) {
		t.Fatalf("writes %v", got)
	}
	last := be.Last("imagebuilds", "shop")
	want := map[string]any{"gitUrl": "https://git.example.com/rcs-apps/c1/ns1/shop.git", "revision": "bbb", "cloneSecret": "studio-git",
		"buildFileMode": "Present", "outputImage": "registry.example.com/rcs-apps/c1/ns1/shop:latest", "pushSecret": "studio-registry"}
	for k, v := range want {
		if last[k] != v {
			t.Errorf("%s = %v, want %v", k, last[k], v)
		}
	}
	if be.Get("ns1", "imagebuilds", "shop")["revision"] != "bbb" {
		t.Fatal("not updated")
	}
}

func TestStatus(t *testing.T) {
	be, client := backendtest.New(t)
	b := New(client)
	if _, err := b.Status(ctx, alice, ref); err == nil {
		t.Fatal("status of a missing build")
	}
	be.Put("ns1", "imagebuilds", "shop", map[string]any{"phase": "Succeeded", "message": "built", "latestImage": "registry.example.com/x@sha256:abc",
		"revision": "r2", "generation": 2, "observedGeneration": 2})
	st, err := b.Status(ctx, alice, ref)
	if err != nil || st.Phase != ports.BuildSucceeded || st.Message != "built" || st.LatestImage != "registry.example.com/x@sha256:abc" || st.Revision != "r2" || !st.Observed {
		t.Fatalf("%+v %v", st, err)
	}
	be.Put("ns1", "imagebuilds", "shop", map[string]any{"phase": "Succeeded", "revision": "r3", "generation": 3, "observedGeneration": 2})
	if st, _ := b.Status(ctx, alice, ref); st.Observed {
		t.Fatal("an unobserved spec reported as observed")
	}
}

func TestCheck_ForeignImageBuildNameTaken(t *testing.T) {
	be, client := backendtest.New(t)
	b := New(client)
	if err := b.Check(ctx, alice, spec("")); err != nil {
		t.Fatalf("no build yet: %v", err)
	}
	be.Put("ns1", "imagebuilds", "shop", map[string]any{"name": "shop", "outputImage": "registry.example.com/team/shop:latest"})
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

// Publishing a revision whose build failed builds it again: the same spec
// would not change the ImageBuild's generation, so it is recreated.
func TestEnsure_RetriesFailedBuildOfSameRevision(t *testing.T) {
	be, client := backendtest.New(t)
	b := New(client)
	if err := b.Ensure(ctx, alice, spec("aaa")); err != nil {
		t.Fatal(err)
	}
	be.Status["imagebuilds/shop"] = map[string]any{"phase": "Failed", "revision": "aaa", "generation": 1, "observedGeneration": 1}
	if err := b.Ensure(ctx, alice, spec("aaa")); err != nil {
		t.Fatal(err)
	}
	if got := be.WritesOf("imagebuilds"); !slices.Equal(got, []string{"POST shop", "POST shop", "DELETE shop", "POST shop"}) {
		t.Fatalf("writes %v", got)
	}
	// A failed build of an older revision is simply updated.
	be.Status["imagebuilds/shop"] = map[string]any{"phase": "Failed", "revision": "aaa", "generation": 1, "observedGeneration": 1}
	if err := b.Ensure(ctx, alice, spec("bbb")); err != nil {
		t.Fatal(err)
	}
	if got := be.WritesOf("imagebuilds"); got[len(got)-1] != "PUT shop" {
		t.Fatalf("writes %v", got)
	}
}
