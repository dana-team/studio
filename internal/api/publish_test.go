package api

import (
	"testing"

	"github.com/dana-team/studio/internal/ports"
)

func TestPublishRoutes(t *testing.T) {
	se := newSessionEnv(t)
	se.startSession(t)
	base := "/api/v1/clusters/c1/namespaces/ns1/apps/shop"
	code, body := doJSON(se.srv, "POST", base+"/publish", "t-alice", "")
	if code != 202 || body["phase"] != ports.PublishBuilding || body["kind"] != "publish" {
		t.Fatalf("publish %d %v", code, body)
	}
	id := as[string](body["id"])
	first := id
	code, body = doJSON(se.srv, "POST", base+"/sync", "t-alice", "")
	if code != 202 || body["kind"] != "sync" {
		t.Fatalf("sync %d %v", code, body)
	}
	id = as[string](body["id"])
	if code, body := doJSON(se.srv, "GET", base+"/publishes", "t-alice", ""); code != 200 || len(as[[]any](body["items"])) != 2 {
		t.Fatalf("list %d %v", code, body)
	}
	se.builder.Statuses = []ports.BuildStatus{{Phase: ports.BuildFailed, Message: "boom", Observed: true}}
	se.builder.Statuses[0].Revision = se.lastBuildRevision()
	if code, body := doJSON(se.srv, "GET", base+"/publishes/"+id, "t-alice", ""); code != 200 || body["phase"] != ports.PublishFailed {
		t.Fatalf("status %d %v", code, body)
	}
	if code, body := doJSON(se.srv, "GET", base+"/publishes/"+first, "t-alice", ""); code != 200 || body["phase"] != ports.PublishSuperseded {
		t.Fatalf("replaced publish %d %v", code, body)
	}
	if code, _ := doJSON(se.srv, "GET", "/api/v1/clusters/c1/namespaces/ns1/apps/other/publishes/"+id, "t-alice", ""); code != 404 {
		t.Fatalf("publish under another app: %d", code)
	}
	if code, _ := doJSON(se.srv, "POST", "/api/v1/clusters/c1/namespaces/secret-ns/apps/shop/publish", "t-alice", ""); code != 403 {
		t.Fatalf("namespace access: %d", code)
	}
}
