package api

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWeb_AssetsAndFallback(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "assets"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html>INDEX</html>"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "assets", "a.js"), []byte("JS"), 0o644)
	_ = os.WriteFile(filepath.Join(filepath.Dir(dir), "secret.txt"), []byte("SECRET"), 0o644)
	srv := loginServer(t, nil)
	RegisterWeb(srv, dir)
	get := func(method, p string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest(method, p, nil))
		return w
	}
	if w := get("GET", "/assets/a.js"); w.Code != 200 || w.Body.String() != "JS" || w.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("asset: %d %q %q", w.Code, w.Body, w.Header().Get("Cache-Control"))
	}
	for _, p := range []string{"/", "/apps/x", "/sessions/s1"} {
		w := get("GET", p)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "INDEX") || w.Header().Get("Cache-Control") != "no-cache" ||
			w.Header().Get("Content-Security-Policy") != "frame-ancestors 'none'" {
			t.Fatalf("%s: %d %q %v", p, w.Code, w.Body, w.Header())
		}
	}
	if w := get("GET", "/api/v1/nope"); w.Code != 404 || strings.Contains(w.Body.String(), "INDEX") || !strings.Contains(w.Body.String(), "NOT_FOUND") {
		t.Fatalf("api 404: %d %s", w.Code, w.Body)
	}
	if w := get("GET", "/.well-known/x"); w.Code != 404 {
		t.Fatalf("well-known: %d", w.Code)
	}
	if w := get("GET", "/assets/missing.js"); w.Code != 404 {
		t.Fatalf("missing asset: %d", w.Code)
	}
	for _, p := range []string{"/%2e%2e/secret.txt", "/assets/%2e%2e/%2e%2e/secret.txt"} {
		if w := get("GET", p); strings.Contains(w.Body.String(), "SECRET") {
			t.Fatalf("%s escaped the web dir", p)
		}
	}
	if w := get("POST", "/apps"); w.Code != 404 {
		t.Fatalf("POST: %d", w.Code)
	}
}

func TestWeb_MissingDirNotServed(t *testing.T) {
	srv := loginServer(t, nil)
	RegisterWeb(srv, filepath.Join(t.TempDir(), "none"))
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 404 {
		t.Fatalf("%d", w.Code)
	}
}
