package api

import (
	"net/http"
	"testing"
)

// A process that lost the store to a newer one stays up but serves nothing:
// exiting would get its container restarted, and the restarted process
// would claim the store back from the newer one.
func TestStandby(t *testing.T) {
	srv, _ := testServer(t)
	if code, _ := call(srv, http.MethodGet, "/api/v1/me", "t-alice"); code != http.StatusOK {
		t.Fatalf("before: %d", code)
	}
	srv.Standby()
	if code, body := call(srv, http.MethodGet, "/api/v1/me", "t-alice"); code != http.StatusServiceUnavailable || errCode(body) != "STANDBY" {
		t.Fatalf("api: %d %v", code, body)
	}
	if code, _ := call(srv, http.MethodGet, "/readyz", ""); code != http.StatusServiceUnavailable {
		t.Fatalf("readyz: %d", code)
	}
	if code, _ := call(srv, http.MethodGet, "/healthz", ""); code != http.StatusOK {
		t.Fatalf("healthz: %d (a failing liveness probe restarts the container)", code)
	}
	select {
	case <-srv.streams:
	default:
		t.Fatal("event streams still open")
	}
}
