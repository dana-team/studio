package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/config"
)

func corsServer(t *testing.T) *Server {
	t.Helper()
	f := newFakeBackend(t)
	cfg := &config.Config{Clusters: []config.Cluster{{Name: "c1"}}}
	cfg.Console.URL = "https://console.example.com"
	return NewServer(Deps{Config: cfg, Backend: cappbackend.New(f.srv.URL, f.srv.Client())})
}

func corsCall(e http.Handler, method, path, origin string, extra map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.ServeHTTP(w, req)
	return w
}

// Studio's UI lives in the RCS console, on another origin: the console may
// call /api/v1 from the browser, and no other origin may.
func TestCORS_ConsoleOnly(t *testing.T) {
	e := corsServer(t)
	pre := map[string]string{"Access-Control-Request-Method": "POST", "Access-Control-Request-Headers": "authorization,content-type"}

	w := corsCall(e, "OPTIONS", "/api/v1/sessions/s1/messages", "https://console.example.com", pre)
	if w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Origin") != "https://console.example.com" {
		t.Fatalf("preflight %d %v", w.Code, w.Header())
	}
	for _, h := range []string{"Authorization", "Content-Type", "Last-Event-ID"} {
		if !containsFold(w.Header().Get("Access-Control-Allow-Headers"), h) {
			t.Fatalf("allow-headers %q lacks %s", w.Header().Get("Access-Control-Allow-Headers"), h)
		}
	}
	if !containsFold(w.Header().Get("Access-Control-Allow-Methods"), "DELETE") {
		t.Fatalf("allow-methods %q", w.Header().Get("Access-Control-Allow-Methods"))
	}

	w = corsCall(e, "GET", "/api/v1/me", "https://console.example.com", map[string]string{"Authorization": "Bearer t-alice"})
	if w.Code != 200 || w.Header().Get("Access-Control-Allow-Origin") != "https://console.example.com" || w.Header().Get("Vary") == "" {
		t.Fatalf("get %d %v", w.Code, w.Header())
	}
	// A refused call still carries the header, so the console can read the error.
	w = corsCall(e, "GET", "/api/v1/me", "https://console.example.com", nil)
	if w.Code != 401 || w.Header().Get("Access-Control-Allow-Origin") != "https://console.example.com" {
		t.Fatalf("401 %d %v", w.Code, w.Header())
	}

	w = corsCall(e, "OPTIONS", "/api/v1/me", "https://evil.example.com", pre)
	if w.Code != http.StatusForbidden || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("foreign preflight %d %v", w.Code, w.Header())
	}
	w = corsCall(e, "GET", "/api/v1/me", "https://evil.example.com", map[string]string{"Authorization": "Bearer t-alice"})
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("foreign get %v", w.Header())
	}
	// Only the API: the jobs endpoint and the JWKS are not for browsers.
	w = corsCall(e, "OPTIONS", "/internal/jobs/access-sync", "https://console.example.com", pre)
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("internal %d %v", w.Code, w.Header())
	}
}

// Studio serves no UI: any other path is a JSON 404.
func TestNoUI(t *testing.T) {
	e := corsServer(t)
	for _, p := range []string{"/", "/sessions/s1", "/assets/index.js", "/api/v1/auth/login", "/api/v1/auth/mode"} {
		code, body := call(e, "GET", p, "")
		if code != 404 || errCode(body) != "NOT_FOUND" {
			t.Errorf("%s: %d %v", p, code, body)
		}
	}
}

func containsFold(list, want string) bool {
	for _, part := range strings.Split(list, ",") {
		if strings.EqualFold(strings.TrimSpace(part), want) {
			return true
		}
	}
	return false
}
