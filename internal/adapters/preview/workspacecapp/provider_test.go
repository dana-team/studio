package workspacecapp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/config"
	"github.com/dana-team/studio/internal/ports"
)

var (
	ctx   = context.Background()
	alice = ports.Caller{Token: "t-alice", Username: "alice", Groups: []string{"team-a", "devs"}}
	ref   = ports.RepoRef{Cluster: "c1", Namespace: "ns1", App: "todo"}
)

// fakeBackend keeps Secrets and Capps of c1/ns1 and records requests.
type fakeBackend struct {
	mu        sync.Mutex
	secrets   map[string]map[string]string
	capps     map[string]map[string]any
	posts     []string
	deletes   []string
	cappError string // body of a 403 returned on Capp create
}

func (f *fakeBackend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	const ns = "/api/v1/clusters/c1/namespaces/ns1"
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	notFound := func() { w.WriteHeader(404); io.WriteString(w, `{"error":{"code":"NOT_FOUND","message":"not found"}}`) }
	switch {
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, ns+"/secrets/"):
		d, ok := f.secrets[strings.TrimPrefix(r.URL.Path, ns+"/secrets/")]
		if !ok {
			notFound()
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"name": "x", "data": d})
	case r.Method == "POST" && r.URL.Path == ns+"/secrets":
		d := map[string]string{}
		for k, v := range body["data"].(map[string]any) {
			d[k] = v.(string)
		}
		f.secrets[body["name"].(string)] = d
		f.posts = append(f.posts, "secret "+body["name"].(string))
		w.WriteHeader(201)
		io.WriteString(w, `{}`)
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, ns+"/capps/"):
		c, ok := f.capps[strings.TrimPrefix(r.URL.Path, ns+"/capps/")]
		if !ok {
			notFound()
			return
		}
		json.NewEncoder(w).Encode(c)
	case r.Method == "POST" && r.URL.Path == ns+"/capps":
		if f.cappError != "" {
			w.WriteHeader(403)
			io.WriteString(w, f.cappError)
			return
		}
		body["status"] = map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": "False", "message": "Revision is pending: 0/1 pods ready"}}}
		f.capps[body["name"].(string)] = body
		f.posts = append(f.posts, "capp "+body["name"].(string))
		w.WriteHeader(201)
		io.WriteString(w, `{}`)
	case r.Method == "DELETE":
		f.deletes = append(f.deletes, r.URL.Path)
		notFound()
	default:
		w.WriteHeader(404)
	}
}

type fakeAgent struct {
	ready  atomic.Bool
	tokens sync.Map
}

func (a *fakeAgent) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.tokens.Store(r.Header.Get("Authorization"), true)
	if r.URL.Path == "/_ws/files" && a.ready.Load() {
		io.WriteString(w, `{"files":[]}`)
		return
	}
	w.WriteHeader(503)
}

func setup(t *testing.T, f *fakeBackend, agent *fakeAgent) *Provider {
	t.Helper()
	if f.secrets == nil {
		f.secrets = map[string]map[string]string{}
	}
	if f.capps == nil {
		f.capps = map[string]map[string]any{}
	}
	be := httptest.NewServer(f)
	ws := httptest.NewServer(agent)
	t.Cleanup(be.Close)
	t.Cleanup(ws.Close)
	cfg := &config.Config{Clusters: []config.Cluster{{Name: "c1", AppHostname: "{app}.{namespace}.apps", WorkspaceHostname: "ws-{app}-{namespace}.apps.example.com"}}}
	p := New(Options{Image: "registry.example.com/studio-workspace:1", ReadyTimeout: 300 * time.Millisecond}, cfg, cappbackend.New(be.URL, be.Client()), ws.Client())
	p.poll = 10 * time.Millisecond
	p.baseURL = func(host string) string { return ws.URL }
	return p
}

func envOf(c map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, e := range c["env"].([]any) {
		m := e.(map[string]any)
		out[m["name"].(string)] = m
	}
	return out
}

func TestEnsure_CreatesSecretThenCapp(t *testing.T) {
	f, agent := &fakeBackend{}, &fakeAgent{}
	agent.ready.Store(true)
	p := setup(t, f, agent)
	ws, err := p.Ensure(ctx, alice, ports.WorkspaceSpec{Ref: ref, Owner: alice})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.posts, ",") != "secret studio-ws-todo,capp studio-ws-todo" {
		t.Fatalf("posts %v", f.posts)
	}
	sec := f.secrets["studio-ws-todo"]
	if len(sec["WORKSPACE_TOKEN"]) < 40 || len(sec["RCS_DATA_TOKEN"]) < 40 || sec["WORKSPACE_TOKEN"] == sec["RCS_DATA_TOKEN"] {
		t.Fatalf("secret %v", sec)
	}
	if ws.Token != sec["WORKSPACE_TOKEN"] || ws.URL != "https://ws-todo-ns1.apps.example.com" || ws.Ref != ref {
		t.Fatalf("workspace %+v", ws)
	}
	if _, ok := agent.tokens.Load("Bearer " + ws.Token); !ok {
		t.Fatal("readiness probe did not send the token")
	}
	c := f.capps["studio-ws-todo"]
	scale := c["scaleSpec"].(map[string]any)
	route := c["routeSpec"].(map[string]any)
	if c["image"] != "registry.example.com/studio-workspace:1" || c["containerPort"] != float64(8080) || c["size"] != "medium" ||
		scale["minReplicas"] != float64(1) || scale["maxReplicas"] != float64(1) ||
		route["hostname"] != "ws-todo-ns1.apps.example.com" || route["tlsEnabled"] != true {
		t.Fatalf("capp %v", c)
	}
	env := envOf(c)
	for _, k := range []string{"WORKSPACE_TOKEN", "RCS_DATA_TOKEN"} {
		ref := env[k]["valueFrom"].(map[string]any)["secretKeyRef"].(map[string]any)
		if _, plain := env[k]["value"]; plain || ref["name"] != "studio-ws-todo" || ref["key"] != k {
			t.Fatalf("%s = %v", k, env[k])
		}
	}
	for k, v := range map[string]string{"RCS_APP_ID": "c1/ns1/todo", "RCS_AUTH_MODE": "preview", "RCS_PREVIEW_USER": "alice", "RCS_PREVIEW_GROUPS": "team-a,devs"} {
		if env[k]["value"] != v {
			t.Errorf("%s = %v", k, env[k])
		}
	}
	raw, _ := json.Marshal(c)
	if strings.Contains(string(raw), sec["WORKSPACE_TOKEN"]) {
		t.Fatal("token in the Capp")
	}
}

func TestEnsure_ReusesExisting(t *testing.T) {
	f := &fakeBackend{
		secrets: map[string]map[string]string{"studio-ws-todo": {"WORKSPACE_TOKEN": "tok-1", "RCS_DATA_TOKEN": "d"}},
		capps:   map[string]map[string]any{"studio-ws-todo": {"name": "studio-ws-todo"}},
	}
	agent := &fakeAgent{}
	agent.ready.Store(true)
	ws, err := setup(t, f, agent).Ensure(ctx, alice, ports.WorkspaceSpec{Ref: ref, Owner: alice})
	if err != nil || ws.Token != "tok-1" || len(f.posts) != 0 {
		t.Fatalf("ws %+v err %v posts %v", ws, err, f.posts)
	}
}

func TestEnsure_QuotaErrorPassesThrough(t *testing.T) {
	f := &fakeBackend{cappError: `{"error":{"code":"FORBIDDEN","message":"exceeded quota: requests.cpu"}}`}
	_, err := setup(t, f, &fakeAgent{}).Ensure(ctx, alice, ports.WorkspaceSpec{Ref: ref, Owner: alice})
	var be *cappbackend.Error
	if !errors.As(err, &be) || be.Status != 403 || be.Message != "exceeded quota: requests.cpu" {
		t.Fatalf("got %v", err)
	}
}

func TestEnsure_TimesOutNotReady(t *testing.T) {
	f := &fakeBackend{}
	_, err := setup(t, f, &fakeAgent{}).Ensure(ctx, alice, ports.WorkspaceSpec{Ref: ref, Owner: alice})
	if !errors.Is(err, ports.ErrWorkspaceNotReady) || !strings.Contains(err.Error(), "0/1 pods ready") {
		t.Fatalf("got %v", err)
	}
}

func TestEnsure_UnknownCluster(t *testing.T) {
	_, err := setup(t, &fakeBackend{}, &fakeAgent{}).Ensure(ctx, alice, ports.WorkspaceSpec{Ref: ports.RepoRef{Cluster: "nope", Namespace: "ns1", App: "todo"}, Owner: alice})
	if err == nil {
		t.Fatal("want error")
	}
}

func TestDestroy_DeletesCappAndSecret404sFine(t *testing.T) {
	f := &fakeBackend{}
	if err := setup(t, f, &fakeAgent{}).Destroy(ctx, alice, ref); err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.deletes, ",") != "/api/v1/clusters/c1/namespaces/ns1/capps/studio-ws-todo,/api/v1/clusters/c1/namespaces/ns1/secrets/studio-ws-todo" {
		t.Fatalf("deletes %v", f.deletes)
	}
}
