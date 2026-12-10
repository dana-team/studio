package api

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/config"
)

func loginServer(t *testing.T, log *slog.Logger) *Server {
	t.Helper()
	gin.SetMode(gin.TestMode)
	f := newFakeBackend(t)
	srv := NewServer(Deps{Config: &config.Config{Clusters: []config.Cluster{{Name: "c1"}}}, Backend: cappbackend.New(f.srv.URL, f.srv.Client()), Log: log})
	RegisterLogin(srv)
	return srv
}

func post(h http.Handler, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestLoginProxy_PasswordLogin(t *testing.T) {
	srv := loginServer(t, nil)
	w := post(srv, "/api/v1/auth/login", `{"username":"alice","password":"pw"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"accessToken":"t-alice"`) || !strings.Contains(w.Body.String(), "expiresAt") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "refresh") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("body %s cache %q", w.Body, w.Header().Get("Cache-Control"))
	}
	if w := post(srv, "/api/v1/auth/login", `{"username":"alice","password":"bad"}`); w.Code != 401 || !strings.Contains(w.Body.String(), "UNAUTHORIZED") {
		t.Fatalf("wrong password: %d %s", w.Code, w.Body)
	}
	big := `{"username":"alice","password":"` + strings.Repeat("x", 5<<10) + `"}`
	if w := post(srv, "/api/v1/auth/login", big); w.Code != 413 {
		t.Fatalf("big body: %d", w.Code)
	}
}

func TestLoginProxy_NeverLogsPassword(t *testing.T) {
	var buf bytes.Buffer
	srv := loginServer(t, slog.New(slog.NewTextHandler(&buf, nil)))
	post(srv, "/api/v1/auth/login", `{"username":"alice","password":"s3cret-pw"}`)
	if strings.Contains(buf.String(), "s3cret-pw") {
		t.Fatalf("password logged: %s", buf.String())
	}
}

func TestLoginProxy_Mode(t *testing.T) {
	srv := loginServer(t, nil)
	if code, body := call(srv, "GET", "/api/v1/auth/mode", ""); code != 200 || body["mode"] != "openshift" {
		t.Fatalf("%d %v", code, body)
	}
}
