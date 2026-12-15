package api

import (
	"context"
	"testing"

	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/prereq"
)

type stubPrereq struct{ fixedBy string }

func (s *stubPrereq) Check(_ context.Context, c ports.Caller, cluster, ns string) ([]prereq.Item, error) {
	return []prereq.Item{{ID: "git-secret", Status: "missing", Fixable: true, Message: cluster + "/" + ns}}, nil
}

func (s *stubPrereq) Fix(_ context.Context, c ports.Caller, _, _ string) ([]prereq.Item, error) {
	if c.Username == "" {
		return nil, &cappbackend.Error{Status: 401, Code: "UNAUTHORIZED", Message: "token expired"}
	}
	s.fixedBy = c.Username
	return []prereq.Item{{ID: "git-secret", Status: "ok"}}, nil
}

func TestPrereqRoutes(t *testing.T) {
	e, _ := testServer(t)
	stub := &stubPrereq{}
	RegisterPrereq(e, stub)
	code, body := call(e, "GET", "/api/v1/clusters/c1/namespaces/ns1/prerequisites", "t-alice")
	items, _ := body["items"].([]any)
	if code != 200 || len(items) != 1 || as[map[string]any](items[0])["message"] != "c1/ns1" {
		t.Fatalf("GET %d %v", code, body)
	}
	code, body = call(e, "POST", "/api/v1/clusters/c1/namespaces/ns1/prerequisites/fix", "t-alice")
	if code != 200 || stub.fixedBy != "alice" {
		t.Fatalf("POST %d %v", code, body)
	}
	if code, _ := call(e, "POST", "/api/v1/clusters/c1/namespaces/secret-ns/prerequisites/fix", "t-alice"); code != 403 {
		t.Fatalf("namespace access not enforced: %d", code)
	}
}
