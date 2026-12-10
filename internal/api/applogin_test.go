package api

import (
	"context"
	"crypto/ed25519"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/dana-team/studio/internal/adapters/appauth/broker"
	"github.com/dana-team/studio/internal/manifest"
	"github.com/dana-team/studio/internal/ports"
)

const goodState = "abcdefghijklmnopqrstuvwxyz012345"

func appLoginEnv(t *testing.T) *sessionEnv {
	t.Helper()
	se := newSessionEnv(t)
	b := broker.New("https://studio.example.com", "https://console.example.com/app-login", ed25519.NewKeyFromSeed(make([]byte, 32)), 12*time.Hour)
	RegisterAppLogin(se.srv, se.svc, b)
	if _, _, err := se.svc.CreateApp(context.Background(), ports.Caller{Token: "t-alice", Username: "alice"}, "c1", "ns1", "shop"); err != nil {
		t.Fatal(err)
	}
	return se
}

func appLogin(se *sessionEnv, token, app, state string) (int, map[string]any) {
	return doJSON(se.srv, "POST", "/api/v1/app-login", token, `{"app":"`+app+`","state":"`+state+`","return":"/orders?x=1"}`)
}

func TestAppLogin_NamespaceMembersByDefault(t *testing.T) {
	se := appLoginEnv(t)
	code, body := appLogin(se, "t-alice", "c1/ns1/shop", goodState)
	if code != 200 || body["action"] != "https://shop.apps.example.com/_rcs/auth/callback" {
		t.Fatalf("%d %v", code, body)
	}
	f, _ := body["fields"].(map[string]any)
	if tok, _ := f["token"].(string); strings.Count(tok, ".") != 2 || f["state"] != goodState || f["return"] != "/orders?x=1" {
		t.Fatalf("fields %v", f)
	}
	se.backend.revoked.Store("t-bob", true)
	if code, body := appLogin(se, "t-bob", "c1/ns1/shop", goodState); code != 403 || errCode(body) != "NOT_ALLOWED" {
		t.Fatalf("bob: %d %v", code, body)
	}
}

func TestAppLogin_ListsDecide(t *testing.T) {
	se := appLoginEnv(t)
	ref := ports.RepoRef{Cluster: "c1", Namespace: "ns1", App: "shop"}
	main := se.git.Branch(ref, ports.BranchMain)
	m, err := manifest.Parse(main.Tree["rcs-app.yaml"])
	if err != nil {
		t.Fatal(err)
	}
	m.Spec.Auth.AllowedUsers = []string{"bob"}
	b, _ := yaml.Marshal(m)
	tree := ports.FileTree{}
	for k, v := range main.Tree {
		tree[k] = v
	}
	tree["rcs-app.yaml"] = b
	se.git.SetBranch(ref, ports.BranchMain, tree)
	if code, body := appLogin(se, "t-alice", "c1/ns1/shop", goodState); code != 403 || errCode(body) != "NOT_ALLOWED" {
		t.Fatalf("alice: %d %v", code, body)
	}
	se.backend.revoked.Store("t-bob", true)
	if code, body := appLogin(se, "t-bob", "c1/ns1/shop", goodState); code != 200 {
		t.Fatalf("bob: %d %v", code, body)
	}
}

func TestAppLogin_BadInput(t *testing.T) {
	se := appLoginEnv(t)
	if code, body := appLogin(se, "t-alice", "c1/ns1/none", goodState); code != 404 {
		t.Fatalf("unknown app: %d %v", code, body)
	}
	if code, body := appLogin(se, "t-alice", "not-an-id", goodState); code != 400 {
		t.Fatalf("bad id: %d %v", code, body)
	}
	for _, st := range []string{"short", goodState + "!", strings.Repeat("a", 129)} {
		if code, body := appLogin(se, "t-alice", "c1/ns1/shop", st); code != 400 || errCode(body) != "INVALID_STATE" {
			t.Fatalf("state %q: %d %v", st, code, body)
		}
	}
	if code, _ := appLogin(se, "", "c1/ns1/shop", goodState); code != 401 {
		t.Fatalf("no token: %d", code)
	}
}

func TestJWKS_Public(t *testing.T) {
	se := appLoginEnv(t)
	code, body := call(se.srv, "GET", "/.well-known/jwks.json", "")
	keys, _ := body["keys"].([]any)
	if code != 200 || len(keys) != 1 {
		t.Fatalf("%d %v", code, body)
	}
}

// Only a refusal from capp-backend means "not allowed"; an outage is an
// outage (final review, M2 re-graded).
func TestAppLogin_BackendErrorIsNotNotAllowed(t *testing.T) {
	se := appLoginEnv(t)
	se.backend.nsDown.Store(true)
	code, body := appLogin(se, "t-alice", "c1/ns1/shop", goodState)
	if code < 500 || errCode(body) == "NOT_ALLOWED" {
		t.Fatalf("%d %v", code, body)
	}
}
