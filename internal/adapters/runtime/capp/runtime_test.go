package capp

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/dana-team/studio/internal/cappbackend/backendtest"
	"github.com/dana-team/studio/internal/config"
	"github.com/dana-team/studio/internal/manifest"
	"github.com/dana-team/studio/internal/ports"
)

var (
	ctx   = context.Background()
	alice = ports.Caller{Token: "t-alice", Username: "alice"}
	ref   = ports.RepoRef{Cluster: "c1", Namespace: "ns1", App: "shop"}
)

type fakeAuth struct{}

func (fakeAuth) AppEnv(ports.RepoRef) []ports.EnvVar {
	return []ports.EnvVar{{Name: "RCS_AUTH_ISSUER", Value: "https://studio.example.com"}}
}

func testConfig() *config.Config {
	cfg := &config.Config{Clusters: []config.Cluster{{Name: "c1", AppHostname: "{app}-{namespace}.apps.example.com"}}}
	cfg.NFS.Server, cfg.NFS.ExportPath, cfg.NFS.Capacity = "nfs.example.com", "/exports/rcs-apps", "1Gi"
	cfg.Cfunc.Pool = "studio-node"
	return cfg
}

const baseManifest = `apiVersion: studio.rcs.dana.io/v1alpha1
kind: App
metadata:
  name: shop
spec:
  template:
    name: ts-react-hono
    version: "1"
  service:
    port: 3000
    env:
      - name: GREETING
        value: hello
`

const functions = `  functions:
    - name: report
      triggers:
        - type: cron
          schedule: "0 * * * *"
    - name: hook
      triggers:
        - type: http
          method: POST
          path: /hook
`

func parse(t *testing.T, src string) *manifest.Manifest {
	t.Helper()
	m, err := manifest.Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func deploy(m *manifest.Manifest, rev string, prev ...string) ports.Deploy {
	return ports.Deploy{Ref: ref, Repo: ports.Repo{Ref: ref, CloneURL: "https://git.example.com/rcs-apps/c1/ns1/shop.git"}, Revision: rev,
		Manifest: m, Image: "registry.example.com/rcs-apps/c1/ns1/shop", PreviousFunctions: prev}
}

func setup(t *testing.T) (*backendtest.Backend, *Runtime) {
	be, client := backendtest.New(t)
	return be, New(Options{}, testConfig(), client, fakeAuth{}, ports.CredentialRefs{Registry: "studio-registry", Git: "studio-git"})
}

// js round-trips v through JSON for comparison with recorded bodies.
func js(v any) any {
	b, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

func envMap(capp map[string]any) map[string]any {
	out := map[string]any{}
	for _, e := range as[[]any](capp["env"]) {
		m := as[map[string]any](e)
		if vf, ok := m["valueFrom"]; ok {
			out[as[string](m["name"])] = vf
		} else {
			out[as[string](m["name"])] = m["value"]
		}
	}
	return out
}

func TestApply_FirstPublishCreatesAll(t *testing.T) {
	be, rt := setup(t)
	res, err := rt.Apply(ctx, alice, deploy(parse(t, baseManifest+functions), "abc123"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Functions, []string{"report", "hook"}) || res.URL != "https://shop-ns1.apps.example.com" {
		t.Fatalf("result %+v", res)
	}
	sec := be.Get("ns1", "secrets", "studio-rt-shop")
	data := as[map[string]any](sec["data"])
	if data["RCS_DATA_PROVIDER"] != "http" || data["RCS_DATA_URL"] != "http://shop.ns1.svc.cluster.local/_rcs/data" ||
		data["RCS_APP_ID"] != "c1/ns1/shop" || len(as[string](data["RCS_DATA_TOKEN"])) < 40 {
		t.Fatalf("secret %v", data)
	}
	c := be.Last("capps", "shop")
	checks := map[string]any{
		"containerName":    "app",
		"imageUpdate":      js(map[string]any{"repository": "registry.example.com/rcs-apps/c1/ns1/shop", "credentialsSecretRef": "studio-registry", "tag": "abc123"}),
		"containerPort":    float64(3000),
		"size":             "small",
		"scaleSpec":        js(map[string]any{"maxReplicas": 1, "activationScale": 1}),
		"nfsVolumes":       js([]map[string]any{{"name": "data", "server": "nfs.example.com", "path": "/exports/rcs-apps/c1/ns1/shop", "capacity": "1Gi"}}),
		"volumeMounts":     js([]map[string]any{{"name": "data", "mountPath": "/data"}}),
		"imagePullSecrets": js([]string{"studio-registry"}),
	}
	for k, want := range checks {
		if got := js(c[k]); !equalJSON(got, want) {
			t.Errorf("capp %s = %v, want %v", k, got, want)
		}
	}
	if _, has := c["image"]; has {
		t.Error("capp has both image and imageUpdate")
	}
	// Knative serves the app on its default hostname; asking for the same one in
	// a routeSpec conflicts with the Capp webhooks.
	if route, has := c["routeSpec"]; has {
		t.Errorf("capp has a routeSpec: %v", route)
	}
	env := envMap(c)
	wantEnv := map[string]any{
		"GREETING": "hello", "RCS_APP_ID": "c1/ns1/shop", "RCS_DATA_PROVIDER": "sqlite", "RCS_DATA_SQLITE_PATH": "/data/app.db",
		"RCS_AUTH_MODE": "broker", "RCS_AUTH_ISSUER": "https://studio.example.com",
		"RCS_DATA_TOKEN": js(map[string]any{"secretKeyRef": map[string]any{"name": "studio-rt-shop", "key": "RCS_DATA_TOKEN"}}),
	}
	for k, want := range wantEnv {
		if !equalJSON(env[k], want) {
			t.Errorf("env %s = %v, want %v", k, env[k], want)
		}
	}
	f := be.Last("cfunc/functions", "shop-report")
	if f["pool"] != "studio-node" || !equalJSON(f["source"], js(map[string]any{"url": "https://git.example.com/rcs-apps/c1/ns1/shop.git", "ref": "abc123", "path": "functions/report/dist/index.js", "build": false})) {
		t.Fatalf("function %v", f)
	}
	vols := as[[]any](f["secretVolumes"])
	if len(vols) == 0 {
		t.Fatalf("no secret volumes in %v", f)
	}
	sv := as[map[string]any](vols[0])
	if sv["secretName"] != "studio-rt-shop" {
		t.Fatalf("secret volume %v", sv)
	}
	if !equalJSON(f["triggers"], js([]map[string]any{{"name": "cron-0", "type": "cron", "schedule": "0 * * * *"}})) {
		t.Fatalf("cron triggers %v", f["triggers"])
	}
	if h := be.Last("cfunc/functions", "shop-hook"); !equalJSON(h["triggers"], js([]map[string]any{{"name": "http-0", "type": "http", "path": "/hook", "methods": []string{"POST"}}})) {
		t.Fatalf("http triggers %v", h["triggers"])
	}
}

func equalJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func TestApply_SecondPublishUpdatesNotDuplicates(t *testing.T) {
	be, rt := setup(t)
	m := parse(t, baseManifest+functions)
	if _, err := rt.Apply(ctx, alice, deploy(m, "r1")); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Apply(ctx, alice, deploy(m, "r2", "report", "hook")); err != nil {
		t.Fatal(err)
	}
	if got := be.WritesOf("capps"); !slices.Equal(got, []string{"POST shop", "PUT shop"}) {
		t.Fatalf("capp writes %v", got)
	}
	if got := be.WritesOf("cfunc/functions"); !slices.Equal(got, []string{"POST shop-report", "POST shop-hook", "POST shop-report", "PUT shop-report", "POST shop-hook", "PUT shop-hook"}) {
		t.Fatalf("function writes %v", got)
	}
	if as[map[string]any](be.Get("ns1", "cfunc/functions", "shop-report")["source"])["ref"] != "r2" {
		t.Fatal("function not updated to r2")
	}
}

func TestApply_RuntimeSecretNeverRegenerated(t *testing.T) {
	be, rt := setup(t)
	m := parse(t, baseManifest)
	if _, err := rt.Apply(ctx, alice, deploy(m, "r1")); err != nil {
		t.Fatal(err)
	}
	tok := as[map[string]any](be.Get("ns1", "secrets", "studio-rt-shop")["data"])["RCS_DATA_TOKEN"]
	if _, err := rt.Apply(ctx, alice, deploy(m, "r2")); err != nil {
		t.Fatal(err)
	}
	if got := as[map[string]any](be.Get("ns1", "secrets", "studio-rt-shop")["data"])["RCS_DATA_TOKEN"]; got != tok {
		t.Fatal("token regenerated")
	}
	if got := be.WritesOf("secrets"); !slices.Equal(got, []string{"POST studio-rt-shop"}) {
		t.Fatalf("secret writes %v", got)
	}
}

func TestApply_RemovedFunctionDeleted(t *testing.T) {
	be, rt := setup(t)
	if _, err := rt.Apply(ctx, alice, deploy(parse(t, baseManifest+functions), "r1")); err != nil {
		t.Fatal(err)
	}
	res, err := rt.Apply(ctx, alice, deploy(parse(t, baseManifest), "r2", "report", "hook", "gone"))
	if err != nil || len(res.Functions) != 0 {
		t.Fatal(res, err)
	}
	if be.Get("ns1", "cfunc/functions", "shop-report") != nil || be.Get("ns1", "cfunc/functions", "shop-hook") != nil {
		t.Fatal("removed functions still exist")
	}
	dels := slices.DeleteFunc(be.WritesOf("cfunc/functions"), func(s string) bool { return !strings.HasPrefix(s, "DELETE") })
	if !slices.Equal(dels, []string{"DELETE shop-report", "DELETE shop-hook", "DELETE shop-gone"}) {
		t.Fatalf("deletes %v", dels)
	}
}

func TestApply_ReservedEnvRejected(t *testing.T) {
	for _, name := range []string{"RCS_DATA_TOKEN", "RCS_ANYTHING", "PORT"} {
		be, rt := setup(t)
		src := strings.Replace(baseManifest, "GREETING", name, 1)
		_, err := rt.Apply(ctx, alice, deploy(parse(t, src), "r1"))
		if !errors.Is(err, ports.ErrInvalidApp) || !strings.Contains(err.Error(), name) {
			t.Fatalf("%s: %v", name, err)
		}
		if len(be.Writes) != 0 {
			t.Fatalf("%s: wrote %v", name, be.Writes)
		}
	}
}

func TestApply_AuthDisabledRejected(t *testing.T) {
	be, rt := setup(t)
	_, err := rt.Apply(ctx, alice, deploy(parse(t, baseManifest+"  auth:\n    enabled: false\n"), "r1"))
	if !errors.Is(err, ports.ErrInvalidApp) || !strings.Contains(err.Error(), "generated apps always require login") || len(be.Writes) != 0 {
		t.Fatalf("%v %v", err, be.Writes)
	}
}

func TestStatus(t *testing.T) {
	be, rt := setup(t)
	if _, err := rt.Apply(ctx, alice, deploy(parse(t, baseManifest), "r1")); err != nil {
		t.Fatal(err)
	}
	be.Status["capps/shop"] = map[string]any{"status": map[string]any{
		"conditions":  []any{map[string]any{"type": "Ready", "status": "True"}, map[string]any{"type": "ImageUpdateResolved", "status": "True"}},
		"imageUpdate": map[string]any{"resolvedDigest": "sha256:abc"},
	}}
	st, err := rt.Status(ctx, alice, ref)
	if err != nil || !st.Ready || !st.ImageResolved || st.ResolvedDigest != "sha256:abc" {
		t.Fatalf("%+v %v", st, err)
	}
	be.Status["capps/shop"] = map[string]any{"status": map[string]any{
		"conditions":  []any{map[string]any{"type": "Ready", "status": "False", "message": "pulling"}},
		"imageUpdate": map[string]any{"conditions": []any{map[string]any{"type": "ImageUpdateResolved", "status": "True"}}},
	}}
	st, _ = rt.Status(ctx, alice, ref)
	if st.Ready || !st.ImageResolved || st.Message != "pulling" {
		t.Fatalf("%+v", st)
	}
}

func TestCheck_ForeignCappNameTaken(t *testing.T) {
	be, rt := setup(t)
	be.Put("ns1", "capps", "shop", map[string]any{"name": "shop", "image": "nginx"})
	d := deploy(parse(t, baseManifest), "r1")
	if err := rt.Check(ctx, alice, d); !errors.Is(err, ports.ErrNameTaken) || !strings.Contains(err.Error(), "Capp shop") {
		t.Fatalf("check: %v", err)
	}
	if _, err := rt.Apply(ctx, alice, d); !errors.Is(err, ports.ErrNameTaken) {
		t.Fatalf("apply: %v", err)
	}
	if got := be.WritesOf("capps"); len(got) != 0 {
		t.Fatalf("foreign Capp written: %v", got)
	}
	// A Capp that tracks this app's image is this app's.
	be.Put("ns1", "capps", "shop", map[string]any{"name": "shop", "imageUpdate": map[string]any{"repository": "registry.example.com/rcs-apps/c1/ns1/shop"}})
	if err := rt.Check(ctx, alice, d); err != nil {
		t.Fatalf("own Capp: %v", err)
	}
	// Without a manifest (app creation) only names are checked.
	if err := rt.Check(ctx, alice, ports.Deploy{Ref: ref, Image: d.Image}); err != nil {
		t.Fatalf("no manifest: %v", err)
	}
}

func TestCheck_ForeignFunctionNameTaken(t *testing.T) {
	be, rt := setup(t)
	be.Put("ns1", "cfunc/functions", "shop-hook", map[string]any{"name": "shop-hook", "source": map[string]any{"url": "https://git.example.com/other.git"}})
	d := deploy(parse(t, baseManifest+functions), "r1")
	if err := rt.Check(ctx, alice, d); !errors.Is(err, ports.ErrNameTaken) || !strings.Contains(err.Error(), "shop-hook") {
		t.Fatalf("check: %v", err)
	}
	// Apply stops at the foreign function and still reports the one it made.
	res, err := rt.Apply(ctx, alice, d)
	if !errors.Is(err, ports.ErrNameTaken) || !slices.Equal(res.Functions, []string{"report"}) {
		t.Fatalf("apply: %+v %v", res, err)
	}
	be.Put("ns1", "cfunc/functions", "shop-hook", map[string]any{"name": "shop-hook", "source": map[string]any{"url": d.Repo.CloneURL}})
	if err := rt.Check(ctx, alice, d); err != nil {
		t.Fatalf("own function: %v", err)
	}
}

func TestCheck_InvalidManifest(t *testing.T) {
	be, rt := setup(t)
	err := rt.Check(ctx, alice, deploy(parse(t, baseManifest+"  auth:\n    enabled: false\n"), "r1"))
	if !errors.Is(err, ports.ErrInvalidApp) || len(be.Writes) != 0 {
		t.Fatalf("%v %v", err, be.Writes)
	}
}

// as returns v as a T, or T's zero value when v is not one, so the check that
// reads it fails instead of the test panicking.
func as[T any](v any) T {
	x, _ := v.(T)
	return x
}

// An app with a data id gets its own directory, so a new app of a deleted
// app's name never mounts the old app's data; older apps keep the bare name.
func TestApply_DataDirectoryHasTheDataID(t *testing.T) {
	be, rt := setup(t)
	d := deploy(parse(t, baseManifest), "abc123")
	d.DataID = "1042"
	if _, err := rt.Apply(ctx, alice, d); err != nil {
		t.Fatal(err)
	}
	want := js([]map[string]any{{"name": "data", "server": "nfs.example.com", "path": "/exports/rcs-apps/c1/ns1/shop_1042", "capacity": "1Gi"}})
	if got := js(be.Last("capps", "shop")["nfsVolumes"]); !equalJSON(got, want) {
		t.Fatalf("nfsVolumes = %v, want %v", got, want)
	}
	if DataDir("shop", "") != "shop" {
		t.Fatal("an app without a data id moved its data")
	}
}
