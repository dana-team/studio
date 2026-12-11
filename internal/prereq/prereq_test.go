package prereq

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/config"
	"github.com/dana-team/studio/internal/ports"
)

var (
	ctx   = context.Background()
	alice = ports.Caller{Token: "t-alice", Username: "alice"}
)

type fakeCreds struct{}

func (fakeCreds) NamespaceSecrets(context.Context, string, string) ([]ports.SecretSpec, error) {
	return []ports.SecretSpec{
		{Name: "studio-registry", Type: "kubernetes.io/dockerconfigjson", Data: map[string]string{".dockerconfigjson": "{}"}},
		{Name: "studio-git", Type: "kubernetes.io/basic-auth", Data: map[string]string{"username": "u", "password": "p"}},
	}, nil
}
func (fakeCreds) Refs() ports.CredentialRefs {
	return ports.CredentialRefs{Registry: "studio-registry", Git: "studio-git"}
}

// fakeBackend keeps the namespace's secret names and pools.
type fakeBackend struct {
	mu             sync.Mutex
	secrets        map[string]bool
	pools          map[string]bool
	forbidSecrets  bool
	createdSecrets []string
	poolRequests   []map[string]any
}

func (f *fakeBackend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	const ns = "/api/v1/clusters/c1/namespaces/ns1"
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	switch {
	case r.Method == "GET" && r.URL.Path == ns+"/secrets/names":
		names := make([]string, 0, len(f.secrets))
		for n := range f.secrets {
			names = append(names, n)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": names})
	case r.Method == "POST" && r.URL.Path == ns+"/secrets":
		if f.forbidSecrets {
			w.WriteHeader(403)
			_, _ = io.WriteString(w, `{"error":{"code":"FORBIDDEN","message":"alice cannot create secrets in ns1"}}`)
			return
		}
		name, _ := body["name"].(string)
		f.secrets[name] = true
		f.createdSecrets = append(f.createdSecrets, name)
		w.WriteHeader(201)
		_, _ = io.WriteString(w, `{}`)
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, ns+"/cfunc/pools/"):
		if f.pools[strings.TrimPrefix(r.URL.Path, ns+"/cfunc/pools/")] {
			_, _ = io.WriteString(w, `{"name":"studio-node","flavor":"node"}`)
			return
		}
		w.WriteHeader(404)
		_, _ = io.WriteString(w, `{"error":{"code":"NOT_FOUND","message":"not found"}}`)
	case r.Method == "POST" && r.URL.Path == ns+"/cfunc/pools":
		name, _ := body["name"].(string)
		f.pools[name] = true
		f.poolRequests = append(f.poolRequests, body)
		w.WriteHeader(201)
		_, _ = io.WriteString(w, `{}`)
	case r.Method == "GET" && r.URL.Path == ns:
		_, _ = io.WriteString(w, `{"name":"ns1","status":"Active","quota":{"cpu":"4","memory":"8Gi","pods":20,"used":{"cpu":"1","memory":"2Gi","pods":3}}}`)
	default:
		w.WriteHeader(404)
	}
}

func setup(t *testing.T, f *fakeBackend, nfs bool) *Checker {
	if f.secrets == nil {
		f.secrets = map[string]bool{}
	}
	if f.pools == nil {
		f.pools = map[string]bool{}
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	cfg := &config.Config{}
	cfg.Cfunc.Pool, cfg.Cfunc.Flavor = "studio-node", "node"
	if nfs {
		cfg.NFS.Server, cfg.NFS.ExportPath = "nfs.example.com", "/exports/rcs-apps"
	}
	return New(cappbackend.New(srv.URL, srv.Client()), fakeCreds{}, cfg)
}

func byID(items []Item) map[string]Item {
	m := map[string]Item{}
	for _, it := range items {
		m[it.ID] = it
	}
	return m
}

func TestCheck_ReportsMissing(t *testing.T) {
	c := setup(t, &fakeBackend{secrets: map[string]bool{"studio-git": true}}, false)
	items, err := c.Check(ctx, alice, "c1", "ns1")
	if err != nil {
		t.Fatal(err)
	}
	got := byID(items)
	if len(items) != 5 {
		t.Fatalf("items %+v", items)
	}
	for id, want := range map[string]string{"registry-secret": "missing", "git-secret": "ok", "cfunc-pool": "missing", "nfs": "info", "quota": "info"} {
		if got[id].Status != want {
			t.Errorf("%s = %+v, want %s", id, got[id], want)
		}
	}
	if !got["registry-secret"].Fixable || !got["cfunc-pool"].Fixable || got["nfs"].Fixable || got["quota"].Fixable {
		t.Errorf("fixable %+v", items)
	}
	if !strings.Contains(got["nfs"].Message, "not configured") || !strings.Contains(got["quota"].Message, "1/4") || !strings.Contains(got["quota"].Message, "2Gi/8Gi") {
		t.Errorf("info %+v %+v", got["nfs"], got["quota"])
	}
}

func TestFix_CreatesOnlyMissing(t *testing.T) {
	f := &fakeBackend{secrets: map[string]bool{"studio-git": true}}
	c := setup(t, f, true)
	items, err := c.Fix(ctx, alice, "c1", "ns1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.createdSecrets, ",") != "studio-registry" {
		t.Fatalf("created %v", f.createdSecrets)
	}
	if len(f.poolRequests) != 1 || f.poolRequests[0]["name"] != "studio-node" || f.poolRequests[0]["flavor"] != "node" || f.poolRequests[0]["poolSize"] != float64(1) {
		t.Fatalf("pool requests %v", f.poolRequests)
	}
	for _, it := range items {
		if it.Status == "missing" {
			t.Errorf("still missing: %+v", it)
		}
	}
	if !strings.Contains(byID(items)["nfs"].Message, "nfs.example.com") {
		t.Errorf("nfs %+v", byID(items)["nfs"])
	}
}

func TestFix_ForbiddenIsReturned(t *testing.T) {
	f := &fakeBackend{forbidSecrets: true}
	c := setup(t, f, false)
	items, err := c.Fix(ctx, alice, "c1", "ns1")
	if err != nil {
		t.Fatal(err)
	}
	got := byID(items)
	for _, id := range []string{"registry-secret", "git-secret"} {
		if got[id].Status != "missing" || !strings.Contains(got[id].Message, "alice cannot create secrets in ns1") {
			t.Errorf("%s %+v", id, got[id])
		}
	}
	if got["cfunc-pool"].Status != "ok" || len(f.poolRequests) != 1 {
		t.Errorf("pool %+v %v", got["cfunc-pool"], f.poolRequests)
	}
}
