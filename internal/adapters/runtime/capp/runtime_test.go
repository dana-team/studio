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
		Manifest: m, Image: "registry.example.com/rcs-apps/c1/ns1/shop:latest", PreviousFunctions: prev}
}

func setup(t *testing.T) (*backendtest.Backend, *Runtime) {
	be, client := backendtest.New(t)
	return be, New(Options{}, testConfig(), client, fakeAuth{}, ports.CredentialRefs{Registry: "studio-registry", Git: "studio-git"})
}

// js round-trips v through JSON for comparison with recorded bodies.
func js(v any) any {
	b, _ := json.Marshal(v)
	var out any
	json.Unmarshal(b, &out)
	return out
}

func envMap(capp map[string]any) map[string]any {
	out := map[string]any{}
	for _, e := range capp["env"].([]any) {
		m := e.(map[string]any)
		if vf, ok := m["valueFrom"]; ok {
			out[m["name"].(string)] = vf
		} else {
			out[m["name"].(string)] = m["value"]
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
	data := sec["data"].(map[string]any)
	if data["RCS_DATA_PROVIDER"] != "http" || data["RCS_DATA_URL"] != "http://shop.ns1.svc.cluster.local/_rcs/data" ||
		data["RCS_APP_ID"] != "c1/ns1/shop" || len(data["RCS_DATA_TOKEN"].(string)) < 40 {
		t.Fatalf("secret %v", data)
	}
	c := be.Last("capps", "shop")
	checks := map[string]any{
		"containerName":    "app",
		"imageUpdate":      js(map[string]any{"repository": "registry.example.com/rcs-apps/c1/ns1/shop", "credentialsSecretRef": "studio-registry", "tag": "latest"}),
		"containerPort":    float64(3000),
		"size":             "small",
		"scaleSpec":        js(map[string]any{"maxReplicas": 1}),
		"nfsVolumes":       js([]map[string]any{{"name": "data", "server": "nfs.example.com", "path": "/exports/rcs-apps/c1/ns1/shop", "capacity": "1Gi"}}),
		"volumeMounts":     js([]map[string]any{{"name": "data", "mountPath": "/data"}}),
		"routeSpec":        js(map[string]any{"hostname": "shop-ns1.apps.example.com", "tlsEnabled": true}),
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
	sv := f["secretVolumes"].([]any)[0].(map[string]any)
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
	if be.Get("ns1", "cfunc/functions", "shop-report")["source"].(map[string]any)["ref"] != "r2" {
		t.Fatal("function not updated to r2")
	}
}

func TestApply_RuntimeSecretNeverRegenerated(t *testing.T) {
	be, rt := setup(t)
	m := parse(t, baseManifest)
	rt.Apply(ctx, alice, deploy(m, "r1"))
	tok := be.Get("ns1", "secrets", "studio-rt-shop")["data"].(map[string]any)["RCS_DATA_TOKEN"]
	rt.Apply(ctx, alice, deploy(m, "r2"))
	if got := be.Get("ns1", "secrets", "studio-rt-shop")["data"].(map[string]any)["RCS_DATA_TOKEN"]; got != tok {
		t.Fatal("token regenerated")
	}
	if got := be.WritesOf("secrets"); !slices.Equal(got, []string{"POST studio-rt-shop"}) {
		t.Fatalf("secret writes %v", got)
	}
}

func TestApply_RemovedFunctionDeleted(t *testing.T) {
	be, rt := setup(t)
	rt.Apply(ctx, alice, deploy(parse(t, baseManifest+functions), "r1"))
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

func TestApply_NFSRequired(t *testing.T) {
	be, client := backendtest.New(t)
	cfg := testConfig()
	cfg.NFS.Server = ""
	rt := New(Options{}, cfg, client, fakeAuth{}, ports.CredentialRefs{Registry: "studio-registry"})
	if _, err := rt.Apply(ctx, alice, deploy(parse(t, baseManifest), "r1")); err == nil || len(be.Writes) != 0 {
		t.Fatalf("published without nfs: %v", err)
	}
}

func TestStatus(t *testing.T) {
	be, rt := setup(t)
	rt.Apply(ctx, alice, deploy(parse(t, baseManifest), "r1"))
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
