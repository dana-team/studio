package cappbackend

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dana-team/capp-backend/pkg/api/capps"

	"github.com/dana-team/studio/internal/ports"
)

type recorded struct {
	method, path, rawPath, auth string
	body                        map[string]any
}

func server(t *testing.T, status int, body string) (*Client, *recorded) {
	t.Helper()
	rec := &recorded{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.method, rec.path, rec.rawPath, rec.auth = r.Method, r.URL.Path, r.URL.EscapedPath(), r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&rec.body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, srv.Client()), rec
}

var (
	ctx   = context.Background()
	alice = ports.Caller{Token: "t-alice", Username: "alice"}
)

func TestClient_ForwardsCallerToken(t *testing.T) {
	c, rec := server(t, 200, `{"name":"app","namespace":"ns1","status":{"conditions":[]}}`)
	got, err := c.GetCapp(ctx, alice, "c1", "ns1", "app")
	if err != nil || got.Name != "app" {
		t.Fatalf("got %+v %v", got, err)
	}
	if rec.auth != "Bearer t-alice" || rec.method != "GET" || rec.path != "/api/v1/clusters/c1/namespaces/ns1/capps/app" {
		t.Fatalf("request: %+v", rec)
	}
}

func TestClient_SendsBody(t *testing.T) {
	c, rec := server(t, 201, `{"name":"app"}`)
	if _, err := c.CreateCapp(ctx, alice, "c1", "ns1", capps.CappRequest{Name: "app", State: "enabled"}); err != nil {
		t.Fatal(err)
	}
	if rec.method != "POST" || rec.path != "/api/v1/clusters/c1/namespaces/ns1/capps" || rec.body["name"] != "app" {
		t.Fatalf("request: %+v", rec)
	}
}

func TestClient_ErrorMapping(t *testing.T) {
	for status, is := range map[int]func(error) bool{404: IsNotFound, 409: IsConflict, 401: IsUnauthorized, 403: IsForbidden} {
		c, _ := server(t, status, `{"error":{"code":"X","message":"quota exceeded for ns1","status":`+http.StatusText(status)[:0]+`0}}`)
		_, err := c.GetCapp(ctx, alice, "c1", "ns1", "app")
		if !is(err) {
			t.Fatalf("%d: predicate false for %v", status, err)
		}
		var e *Error
		if !errors.As(err, &e) || e.Status != status || e.Code != "X" || !strings.Contains(err.Error(), "quota exceeded for ns1") || strings.Contains(err.Error(), "t-alice") {
			t.Fatalf("%d: %v", status, err)
		}
	}
}

func TestClient_NonJSONError(t *testing.T) {
	c, _ := server(t, 502, `<html>bad gateway</html>`)
	_, err := c.GetCapp(ctx, alice, "c1", "ns1", "app")
	var e *Error
	if !errors.As(err, &e) || e.Status != 502 {
		t.Fatalf("got %v", err)
	}
}

func TestClient_EscapesPathSegments(t *testing.T) {
	c, rec := server(t, 200, `{}`)
	if _, err := c.GetCapp(ctx, alice, "c1", "ns1", "a/b"); err != nil {
		t.Fatal(err)
	}
	if rec.rawPath != "/api/v1/clusters/c1/namespaces/ns1/capps/a%2Fb" {
		t.Fatalf("raw path %q", rec.rawPath)
	}
}

func TestWhoAmI(t *testing.T) {
	c, rec := server(t, 200, `{"username":"alice","groups":["g"],"authProvider":"ldap"}`)
	who, err := c.WhoAmI(ctx, "t-alice")
	if err != nil || who.Username != "alice" || who.Groups[0] != "g" || rec.path != "/api/v1/auth/whoami" || rec.auth != "Bearer t-alice" {
		t.Fatalf("got %+v %v %+v", who, err, rec)
	}
}

func TestWhoAmI_501IsUnsupported(t *testing.T) {
	c, _ := server(t, 501, `{"error":{"code":"NOT_SUPPORTED","message":"whoami","status":501}}`)
	if _, err := c.WhoAmI(ctx, "t"); !errors.Is(err, ErrIdentityUnsupported) {
		t.Fatalf("got %v", err)
	}
}

func TestClient_EveryRoute(t *testing.T) {
	type call struct {
		do           func(c *Client) error
		method, path string
	}
	ns := "/api/v1/clusters/c1/namespaces/ns1"
	calls := []call{
		{func(c *Client) error { _, err := c.ListNamespaces(ctx, alice, "c1"); return err }, "GET", "/api/v1/clusters/c1/namespaces"},
		{func(c *Client) error { _, err := c.GetNamespace(ctx, alice, "c1", "ns1"); return err }, "GET", ns},
		{func(c *Client) error {
			_, err := c.UpdateCapp(ctx, alice, "c1", "ns1", "x", capps.CappRequest{})
			return err
		}, "PUT", ns + "/capps/x"},
		{func(c *Client) error { return c.DeleteCapp(ctx, alice, "c1", "ns1", "x") }, "DELETE", ns + "/capps/x"},
		{func(c *Client) error { _, err := c.SecretNames(ctx, alice, "c1", "ns1"); return err }, "GET", ns + "/secrets/names"},
		{func(c *Client) error { _, err := c.GetSecret(ctx, alice, "c1", "ns1", "s"); return err }, "GET", ns + "/secrets/s"},
		{func(c *Client) error { return c.DeleteSecret(ctx, alice, "c1", "ns1", "s") }, "DELETE", ns + "/secrets/s"},
		{func(c *Client) error { _, err := c.GetPool(ctx, alice, "c1", "ns1", "p"); return err }, "GET", ns + "/cfunc/pools/p"},
		{func(c *Client) error { _, err := c.GetFunction(ctx, alice, "c1", "ns1", "f"); return err }, "GET", ns + "/cfunc/functions/f"},
		{func(c *Client) error { return c.DeleteFunction(ctx, alice, "c1", "ns1", "f") }, "DELETE", ns + "/cfunc/functions/f"},
		{func(c *Client) error { _, err := c.GetImageBuild(ctx, alice, "c1", "ns1", "b"); return err }, "GET", ns + "/imagebuilds/b"},
		{func(c *Client) error {
			_, err := c.UpdateImageBuild(ctx, alice, "c1", "ns1", "b", ImageBuildUpdateRequest{Revision: "abc"})
			return err
		}, "PUT", ns + "/imagebuilds/b"},
	}
	for _, cl := range calls {
		c, rec := server(t, 200, `{"items":[]}`)
		if err := cl.do(c); err != nil {
			t.Fatalf("%s %s: %v", cl.method, cl.path, err)
		}
		if rec.method != cl.method || rec.path != cl.path {
			t.Fatalf("want %s %s, got %s %s", cl.method, cl.path, rec.method, rec.path)
		}
	}
}

func TestClient_PasswordLogin(t *testing.T) {
	c, rec := server(t, 200, `{"accessToken":"a1","refreshToken":"r1","expiresAt":"2026-12-10T12:00:00Z"}`)
	tp, err := c.PasswordLogin(ctx, "alice", "pw")
	if err != nil || tp.AccessToken != "a1" || tp.ExpiresAt.Hour() != 12 {
		t.Fatalf("got %+v %v", tp, err)
	}
	if rec.method != "POST" || rec.path != "/api/v1/auth/login" || rec.auth != "" || rec.body["username"] != "alice" || rec.body["password"] != "pw" {
		t.Fatalf("request: %+v", rec)
	}
}

func TestClient_PasswordLoginRefused(t *testing.T) {
	c, _ := server(t, 401, `{"error":{"code":"UNAUTHORIZED","message":"invalid credentials"}}`)
	if _, err := c.PasswordLogin(ctx, "alice", "bad"); !IsUnauthorized(err) {
		t.Fatalf("err %v", err)
	}
}

func TestClient_AuthMode(t *testing.T) {
	c, rec := server(t, 200, `{"mode":"ldap"}`)
	mode, err := c.AuthMode(ctx)
	if err != nil || mode != "ldap" || rec.path != "/api/v1/auth/mode" || rec.auth != "" {
		t.Fatalf("%q %v %+v", mode, err, rec)
	}
}
