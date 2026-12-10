package capp

import (
	"errors"
	"slices"
	"testing"

	"github.com/dana-team/studio/internal/ports"
)

func labelsOf(obj map[string]any) map[string]any {
	l, _ := obj["labels"].(map[string]any)
	return l
}

func TestApply_LabelsEveryObjectWithTheApp(t *testing.T) {
	be, rt := setup(t)
	if _, err := rt.Apply(ctx, alice, deploy(parse(t, baseManifest+functions), "r1")); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{AppLabel: "shop"}
	for _, o := range []struct{ kind, name string }{
		{"capps", "shop"}, {"secrets", "studio-rt-shop"}, {"cfunc/functions", "shop-report"}, {"cfunc/functions", "shop-hook"},
	} {
		if got := labelsOf(be.Last(o.kind, o.name)); !equalAny(got, want) {
			t.Errorf("%s %s labels %v", o.kind, o.name, got)
		}
	}
}

func TestOwnership_TheLabelDecides(t *testing.T) {
	be, rt := setup(t)
	d := deploy(parse(t, baseManifest+functions), "r1")
	repo := "registry.example.com/rcs-apps/c1/ns1/shop"

	// Labelled for another app: not this app's, whatever it tracks.
	be.Put("ns1", "capps", "shop", map[string]any{"name": "shop", "labels": map[string]any{AppLabel: "other"}, "imageUpdate": map[string]any{"repository": repo}})
	if err := rt.Check(ctx, alice, d); !errors.Is(err, ports.ErrNameTaken) {
		t.Fatalf("other app's Capp: %v", err)
	}
	// Labelled for this app: this app's, even if it tracks another image.
	be.Put("ns1", "capps", "shop", map[string]any{"name": "shop", "labels": map[string]any{AppLabel: "shop"}, "image": "nginx"})
	if err := rt.Check(ctx, alice, d); err != nil {
		t.Fatalf("own labelled Capp: %v", err)
	}

	be.Put("ns1", "cfunc/functions", "shop-hook", map[string]any{"name": "shop-hook", "labels": map[string]any{AppLabel: "other"}, "source": map[string]any{"url": d.Repo.CloneURL}})
	if err := rt.Check(ctx, alice, d); !errors.Is(err, ports.ErrNameTaken) {
		t.Fatalf("other app's function: %v", err)
	}
	be.Put("ns1", "cfunc/functions", "shop-hook", map[string]any{"name": "shop-hook", "labels": map[string]any{AppLabel: "shop"}})
	if err := rt.Check(ctx, alice, d); err != nil {
		t.Fatalf("own labelled function: %v", err)
	}

	be.Put("ns1", "secrets", "studio-rt-shop", map[string]any{"name": "studio-rt-shop", "labels": map[string]any{AppLabel: "other"}})
	if err := rt.Check(ctx, alice, d); !errors.Is(err, ports.ErrNameTaken) {
		t.Fatalf("other app's Secret: %v", err)
	}
}

func TestApply_LabelsTheSecretOfAnAppPublishedBeforeLabels(t *testing.T) {
	be, rt := setup(t)
	data := map[string]any{"RCS_DATA_TOKEN": "tok", "RCS_APP_ID": "c1/ns1/shop"}
	be.Put("ns1", "secrets", "studio-rt-shop", map[string]any{"name": "studio-rt-shop", "data": data})
	if _, err := rt.Apply(ctx, alice, deploy(parse(t, baseManifest), "r1")); err != nil {
		t.Fatal(err)
	}
	s := be.Get("ns1", "secrets", "studio-rt-shop")
	if !equalAny(labelsOf(s), map[string]any{AppLabel: "shop"}) || !equalAny(as[map[string]any](s["data"]), data) {
		t.Fatalf("secret %v", s)
	}
	if _, err := rt.Apply(ctx, alice, deploy(parse(t, baseManifest), "r2")); err != nil {
		t.Fatal(err)
	}
	if got := be.WritesOf("secrets"); !slices.Equal(got, []string{"PUT studio-rt-shop"}) {
		t.Fatalf("secret writes %v: labelled once, never regenerated", got)
	}
}

func equalAny(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
