package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/config"
)

// fakeBackend answers whoami per token and GET namespace per (token, ns).
type fakeBackend struct {
	whoami    atomic.Int32
	namespace atomic.Int32
	// revoked holds tokens whose namespace access was taken away.
	revoked sync.Map
	// nsDown makes namespace reads answer 503 (capp-backend in trouble).
	nsDown atomic.Bool
	srv    *httptest.Server
}

func newFakeBackend(t *testing.T) *fakeBackend {
	f := &fakeBackend{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v1/auth/mode":
			_, _ = io.WriteString(w, `{"mode":"openshift"}`)
		case r.URL.Path == "/api/v1/auth/login":
			var in struct{ Username, Password string }
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in.Username != "alice" || in.Password != "pw" {
				w.WriteHeader(401)
				_, _ = io.WriteString(w, `{"error":{"code":"UNAUTHORIZED","message":"invalid credentials"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"accessToken":"t-alice","refreshToken":"r-1","expiresAt":"2026-12-10T12:00:00Z"}`)
		case r.URL.Path == "/api/v1/auth/whoami":
			f.whoami.Add(1)
			switch token {
			case "t-alice":
				_, _ = io.WriteString(w, `{"username":"alice","groups":["team-a"]}`)
			case "t-bob":
				_, _ = io.WriteString(w, `{"username":"bob","groups":["team-b"]}`)
			case "t-viewer":
				_, _ = io.WriteString(w, `{"username":"vera","groups":["viewers"]}`)
			case "t-passthrough":
				w.WriteHeader(501)
				_, _ = io.WriteString(w, `{"error":{"code":"NOT_SUPPORTED","message":"whoami is not supported"}}`)
			default:
				w.WriteHeader(401)
				_, _ = io.WriteString(w, `{"error":{"code":"UNAUTHORIZED","message":"token expired"}}`)
			}
		case r.URL.Path == "/api/v1/clusters/c1/namespaces":
			_, _ = io.WriteString(w, `{"items":[{"name":"ns1","status":"Active","canEdit":false}],"total":1}`)
		case strings.HasPrefix(r.URL.Path, "/api/v1/clusters/c1/namespaces/") && strings.HasSuffix(r.URL.Path, "/secrets/names"):
			// Listing Secrets needs edit rights: a viewer is refused.
			if token == "t-viewer" {
				w.WriteHeader(403)
				_, _ = io.WriteString(w, `{"error":{"code":"FORBIDDEN","message":"vera cannot list secrets"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"items":[]}`)
		case strings.HasPrefix(r.URL.Path, "/api/v1/clusters/c1/namespaces/"):
			f.namespace.Add(1)
			if f.nsDown.Load() {
				w.WriteHeader(503)
				_, _ = io.WriteString(w, `{"error":{"code":"UNAVAILABLE","message":"cluster c1 is unreachable"}}`)
				return
			}
			if _, gone := f.revoked.Load(token); gone {
				w.WriteHeader(403)
				_, _ = io.WriteString(w, `{"error":{"code":"FORBIDDEN","message":"no access"}}`)
				return
			}
			if strings.HasSuffix(r.URL.Path, "/secret-ns") {
				w.WriteHeader(403)
				_, _ = io.WriteString(w, `{"error":{"code":"FORBIDDEN","message":"alice cannot read secret-ns"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"name":"ns1","status":"Active","canEdit":false}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func testServer(t *testing.T) (*Server, *fakeBackend) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	f := newFakeBackend(t)
	cfg := &config.Config{Clusters: []config.Cluster{{Name: "c1"}}}
	e := NewServer(Deps{Config: cfg, Backend: cappbackend.New(f.srv.URL, f.srv.Client())})
	// A probe route behind the namespace middleware, as later tasks add.
	e.Namespace.GET("/probe", func(c *gin.Context) { c.JSON(200, gin.H{"user": CallerFrom(c).Username}) })
	return e, f
}

func call(e http.Handler, method, path, token string) (int, map[string]any) {
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	e.ServeHTTP(w, req)
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w.Code, body
}

func errCode(body map[string]any) string {
	e, _ := body["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

func TestHealthz(t *testing.T) {
	e, _ := testServer(t)
	if code, _ := call(e, "GET", "/healthz", ""); code != 200 {
		t.Fatalf("healthz %d", code)
	}
}

func TestIdentity_NoToken401(t *testing.T) {
	e, _ := testServer(t)
	if code, body := call(e, "GET", "/api/v1/me", ""); code != 401 || errCode(body) != "UNAUTHORIZED" {
		t.Fatalf("%d %v", code, body)
	}
}

func TestIdentity_WhoAmI401Is401(t *testing.T) {
	e, _ := testServer(t)
	if code, _ := call(e, "GET", "/api/v1/me", "t-bad"); code != 401 {
		t.Fatalf("%d", code)
	}
}

func TestIdentity_Me(t *testing.T) {
	e, _ := testServer(t)
	code, body := call(e, "GET", "/api/v1/me", "t-alice")
	if code != 200 || body["username"] != "alice" || as[string](first(body["groups"])) != "team-a" {
		t.Fatalf("%d %v", code, body)
	}
}

func TestIdentity_CachesByToken(t *testing.T) {
	e, f := testServer(t)
	call(e, "GET", "/api/v1/me", "t-alice")
	call(e, "GET", "/api/v1/me", "t-alice")
	if n := f.whoami.Load(); n != 1 {
		t.Fatalf("whoami called %d times", n)
	}
}

func TestIdentity_PassthroughIs503WithReason(t *testing.T) {
	e, _ := testServer(t)
	code, body := call(e, "GET", "/api/v1/me", "t-passthrough")
	msg, _ := body["error"].(map[string]any)["message"].(string)
	if code != 503 || !strings.Contains(msg, "passthrough") {
		t.Fatalf("%d %v", code, body)
	}
}

func TestNamespaceAccess_Allowed(t *testing.T) {
	e, f := testServer(t)
	code, body := call(e, "GET", "/api/v1/clusters/c1/namespaces/ns1/probe", "t-alice")
	call(e, "GET", "/api/v1/clusters/c1/namespaces/ns1/probe", "t-alice")
	if code != 200 || body["user"] != "alice" || f.namespace.Load() != 1 {
		t.Fatalf("%d %v, namespace calls %d", code, body, f.namespace.Load())
	}
}

func TestNamespaceAccess_ForbiddenPassesThrough(t *testing.T) {
	e, _ := testServer(t)
	code, body := call(e, "GET", "/api/v1/clusters/c1/namespaces/secret-ns/probe", "t-alice")
	msg, _ := body["error"].(map[string]any)["message"].(string)
	if code != 403 || !strings.Contains(msg, "alice cannot read secret-ns") || body["user"] != nil {
		t.Fatalf("%d %v", code, body)
	}
}

func TestNamespaceAccess_UnknownCluster404(t *testing.T) {
	e, f := testServer(t)
	if code, _ := call(e, "GET", "/api/v1/clusters/nope/namespaces/ns1/probe", "t-alice"); code != 404 || f.namespace.Load() != 0 {
		t.Fatalf("%d", code)
	}
}

func TestClustersAndNamespaces_ListedAsCaller(t *testing.T) {
	e, _ := testServer(t)
	code, body := call(e, "GET", "/api/v1/clusters", "t-alice")
	if code != 200 || first(body["items"]) != "c1" {
		t.Fatalf("clusters %d %v", code, body)
	}
	code, body = call(e, "GET", "/api/v1/clusters/c1/namespaces", "t-alice")
	if code != 200 || as[map[string]any](first(body["items"]))["name"] != "ns1" {
		t.Fatalf("namespaces %d %v", code, body)
	}
}

// as returns v as a T, or T's zero value when v is not one, so the check that
// reads it fails instead of the test panicking.
func as[T any](v any) T {
	x, _ := v.(T)
	return x
}

// first returns the first element of a JSON array, or nil when v is not a
// non-empty array.
func first(v any) any {
	if a := as[[]any](v); len(a) > 0 {
		return a[0]
	}
	return nil
}
