package api

import (
	"context"
	"testing"

	"github.com/dana-team/studio/internal/ports"
)

func TestDeleteApp_PendingUntilTheRepoIsGone(t *testing.T) {
	se := newSessionEnv(t)
	base := "/api/v1/clusters/c1/namespaces/ns1/apps"
	if code, body := doJSON(se.srv, "POST", base, "t-alice", `{"name":"shop"}`); code != 201 || as[map[string]any](body["app"])["phase"] != "active" {
		t.Fatalf("create %d %v", code, body)
	}
	code, body := doJSON(se.srv, "DELETE", base+"/shop", "t-alice", "")
	if code != 202 || body["phase"] != "pendingDeletion" {
		t.Fatalf("delete %d %v", code, body)
	}
	del := as[map[string]any](body["deletion"])
	if del["requestedBy"] != "alice" || del["repoMarkedAt"] == nil || del["error"] != nil {
		t.Fatalf("deletion %v", del)
	}
	// Still listed, as pending deletion.
	_, body = doJSON(se.srv, "GET", base, "t-alice", "")
	if item := as[map[string]any](first(body["items"])); item["phase"] != "pendingDeletion" {
		t.Fatalf("list %v", body)
	}
	if code, body := doJSON(se.srv, "POST", base+"/shop/sessions", "t-alice", ""); code != 409 || errCode(body) != "APP_DELETED" {
		t.Fatalf("session %d %v", code, body)
	}
	if code, body := doJSON(se.srv, "POST", base, "t-alice", `{"name":"shop"}`); code != 409 || errCode(body) != "APP_PENDING_DELETION" {
		t.Fatalf("recreate %d %v", code, body)
	}
	// Once GitLab has removed the repository, the app is gone.
	se.git.Remove(ports.RepoRef{Cluster: "c1", Namespace: "ns1", App: "shop"})
	if n, err := se.svc.FinishDeletions(context.Background()); n != 1 || err != nil {
		t.Fatalf("finish %d %v", n, err)
	}
	if code, _ := doJSON(se.srv, "GET", base+"/shop", "t-alice", ""); code != 404 {
		t.Fatalf("get after removal %d", code)
	}
	if code, _ := doJSON(se.srv, "DELETE", base+"/shop", "t-alice", ""); code != 404 {
		t.Fatalf("delete after removal %d", code)
	}
}

func TestDeleteApp_RepoAlreadyGone204(t *testing.T) {
	se := newSessionEnv(t)
	base := "/api/v1/clusters/c1/namespaces/ns1/apps"
	if code, _ := doJSON(se.srv, "POST", base, "t-alice", `{"name":"shop"}`); code != 201 {
		t.Fatal(code)
	}
	se.git.Remove(ports.RepoRef{Cluster: "c1", Namespace: "ns1", App: "shop"})
	if code, body := doJSON(se.srv, "DELETE", base+"/shop", "t-alice", ""); code != 204 {
		t.Fatalf("delete %d %v", code, body)
	}
}

func TestDeleteApp_OtherUsersSession409(t *testing.T) {
	se := newSessionEnv(t)
	se.startSession(t)
	code, body := doJSON(se.srv, "DELETE", "/api/v1/clusters/c1/namespaces/ns1/apps/shop", "t-bob", "")
	if code != 409 || errCode(body) != "LOCKED" {
		t.Fatalf("got %d %v", code, body)
	}
}
