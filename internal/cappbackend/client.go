// Package cappbackend is studio's client for the capp-backend REST API. Every
// call carries the caller's own token (spec D2): studio does namespace work
// with exactly the user's rights.
package cappbackend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dana-team/capp-backend/pkg/api/capps"
	"github.com/dana-team/capp-backend/pkg/api/cfunc"
	"github.com/dana-team/capp-backend/pkg/api/imagebuilds"
	"github.com/dana-team/capp-backend/pkg/api/namespaces"
	"github.com/dana-team/capp-backend/pkg/api/secrets"

	"github.com/dana-team/studio/internal/ports"
)

// Client talks to one capp-backend.
type Client struct {
	base string
	hc   *http.Client
}

// New returns a client for the capp-backend at baseURL.
func New(baseURL string, hc *http.Client) *Client {
	return &Client{base: strings.TrimRight(baseURL, "/"), hc: hc}
}

// path joins escaped segments under the API root.
func path(segments ...string) string {
	var b strings.Builder
	b.WriteString("/api/v1")
	for _, s := range segments {
		b.WriteByte('/')
		b.WriteString(url.PathEscape(s))
	}
	return b.String()
}

func nsPath(cluster, ns string, rest ...string) string {
	return path(append([]string{"clusters", cluster, "namespaces", ns}, rest...)...)
}

func (c *Client) do(ctx context.Context, token, method, p string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+p, body)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("capp-backend %s %s: %w", method, p, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return fmt.Errorf("capp-backend %s %s: %w", method, p, err)
	}
	if resp.StatusCode >= 300 {
		e := &Error{Status: resp.StatusCode, Method: method, Path: p, Code: http.StatusText(resp.StatusCode)}
		var envelope struct {
			Error struct{ Code, Message string } `json:"error"`
		}
		if json.Unmarshal(raw, &envelope) == nil && envelope.Error.Message != "" {
			e.Code, e.Message = envelope.Error.Code, envelope.Error.Message
		} else {
			e.Message = strings.TrimSpace(string(raw[:min(len(raw), 200)]))
		}
		return e
	}
	if out == nil || resp.StatusCode == http.StatusNoContent || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("capp-backend %s %s: decoding response: %w", method, p, err)
	}
	return nil
}

func get[T any](ctx context.Context, c *Client, token, p string) (T, error) {
	var out T
	err := c.do(ctx, token, http.MethodGet, p, nil, &out)
	return out, err
}

func send[T any](ctx context.Context, c *Client, token, method, p string, in any) (T, error) {
	var out T
	err := c.do(ctx, token, method, p, in, &out)
	return out, err
}

// WhoAmI returns the identity capp-backend verified for token.
func (c *Client) WhoAmI(ctx context.Context, token string) (WhoAmIResponse, error) {
	who, err := get[WhoAmIResponse](ctx, c, token, path("auth", "whoami"))
	if statusIs(err, http.StatusNotImplemented) {
		return who, ErrIdentityUnsupported
	}
	if err == nil && who.Username == "" {
		return who, errors.New("capp-backend whoami returned no username")
	}
	return who, err
}

// TokenPair is capp-backend's login answer, without the refresh token
// (studio never refreshes: the user logs in again).
type TokenPair struct {
	AccessToken string    `json:"accessToken"`
	ExpiresAt   time.Time `json:"expiresAt"`
}

// PasswordLogin is capp-backend's own login (openshift and ldap modes).
func (c *Client) PasswordLogin(ctx context.Context, username, password string) (TokenPair, error) {
	return send[TokenPair](ctx, c, "", http.MethodPost, path("auth", "login"), map[string]string{"username": username, "password": password})
}

// ── namespaces ──

func (c *Client) ListNamespaces(ctx context.Context, caller ports.Caller, cluster string) (namespaces.NamespaceListResponse, error) {
	return get[namespaces.NamespaceListResponse](ctx, c, caller.Token, path("clusters", cluster, "namespaces"))
}

func (c *Client) GetNamespace(ctx context.Context, caller ports.Caller, cluster, ns string) (namespaces.NamespaceItem, error) {
	return get[namespaces.NamespaceItem](ctx, c, caller.Token, nsPath(cluster, ns))
}

// ── capps ──

func (c *Client) GetCapp(ctx context.Context, caller ports.Caller, cluster, ns, name string) (capps.CappResponse, error) {
	return get[capps.CappResponse](ctx, c, caller.Token, nsPath(cluster, ns, "capps", name))
}

func (c *Client) CreateCapp(ctx context.Context, caller ports.Caller, cluster, ns string, req capps.CappRequest) (capps.CappResponse, error) {
	return send[capps.CappResponse](ctx, c, caller.Token, http.MethodPost, nsPath(cluster, ns, "capps"), req)
}

func (c *Client) UpdateCapp(ctx context.Context, caller ports.Caller, cluster, ns, name string, req capps.CappRequest) (capps.CappResponse, error) {
	return send[capps.CappResponse](ctx, c, caller.Token, http.MethodPut, nsPath(cluster, ns, "capps", name), req)
}

func (c *Client) DeleteCapp(ctx context.Context, caller ports.Caller, cluster, ns, name string) error {
	return c.do(ctx, caller.Token, http.MethodDelete, nsPath(cluster, ns, "capps", name), nil, nil)
}

// ── secrets ──

func (c *Client) GetSecret(ctx context.Context, caller ports.Caller, cluster, ns, name string) (secrets.SecretResponse, error) {
	return get[secrets.SecretResponse](ctx, c, caller.Token, nsPath(cluster, ns, "secrets", name))
}

func (c *Client) CreateSecret(ctx context.Context, caller ports.Caller, cluster, ns string, req secrets.SecretRequest) (secrets.SecretResponse, error) {
	return send[secrets.SecretResponse](ctx, c, caller.Token, http.MethodPost, nsPath(cluster, ns, "secrets"), req)
}

// UpdateSecret replaces the Secret's data (and its client labels, when req sets them).
func (c *Client) UpdateSecret(ctx context.Context, caller ports.Caller, cluster, ns, name string, req secrets.SecretUpdateRequest) (secrets.SecretResponse, error) {
	return send[secrets.SecretResponse](ctx, c, caller.Token, http.MethodPut, nsPath(cluster, ns, "secrets", name), req)
}

func (c *Client) DeleteSecret(ctx context.Context, caller ports.Caller, cluster, ns, name string) error {
	return c.do(ctx, caller.Token, http.MethodDelete, nsPath(cluster, ns, "secrets", name), nil, nil)
}

// SecretNames lists the namespace's Secret names without their data.
func (c *Client) SecretNames(ctx context.Context, caller ports.Caller, cluster, ns string) ([]string, error) {
	r, err := get[secrets.SecretNameListResponse](ctx, c, caller.Token, nsPath(cluster, ns, "secrets", "names"))
	return r.Items, err
}

// ── cfunc ──

func (c *Client) GetPool(ctx context.Context, caller ports.Caller, cluster, ns, name string) (cfunc.PoolResponse, error) {
	return get[cfunc.PoolResponse](ctx, c, caller.Token, nsPath(cluster, ns, "cfunc", "pools", name))
}

func (c *Client) CreatePool(ctx context.Context, caller ports.Caller, cluster, ns string, req cfunc.PoolRequest) (cfunc.PoolResponse, error) {
	return send[cfunc.PoolResponse](ctx, c, caller.Token, http.MethodPost, nsPath(cluster, ns, "cfunc", "pools"), req)
}

func (c *Client) GetFunction(ctx context.Context, caller ports.Caller, cluster, ns, name string) (cfunc.FunctionResponse, error) {
	return get[cfunc.FunctionResponse](ctx, c, caller.Token, nsPath(cluster, ns, "cfunc", "functions", name))
}

func (c *Client) CreateFunction(ctx context.Context, caller ports.Caller, cluster, ns string, req cfunc.FunctionRequest) (cfunc.FunctionResponse, error) {
	return send[cfunc.FunctionResponse](ctx, c, caller.Token, http.MethodPost, nsPath(cluster, ns, "cfunc", "functions"), req)
}

func (c *Client) UpdateFunction(ctx context.Context, caller ports.Caller, cluster, ns, name string, req cfunc.FunctionRequest) (cfunc.FunctionResponse, error) {
	return send[cfunc.FunctionResponse](ctx, c, caller.Token, http.MethodPut, nsPath(cluster, ns, "cfunc", "functions", name), req)
}

func (c *Client) DeleteFunction(ctx context.Context, caller ports.Caller, cluster, ns, name string) error {
	return c.do(ctx, caller.Token, http.MethodDelete, nsPath(cluster, ns, "cfunc", "functions", name), nil, nil)
}

// ── imagebuilds ──

func (c *Client) GetImageBuild(ctx context.Context, caller ports.Caller, cluster, ns, name string) (imagebuilds.Response, error) {
	return get[imagebuilds.Response](ctx, c, caller.Token, nsPath(cluster, ns, "imagebuilds", name))
}

func (c *Client) CreateImageBuild(ctx context.Context, caller ports.Caller, cluster, ns string, req imagebuilds.Request) (imagebuilds.Response, error) {
	return send[imagebuilds.Response](ctx, c, caller.Token, http.MethodPost, nsPath(cluster, ns, "imagebuilds"), req)
}

// UpdateImageBuild replaces the ImageBuild's spec. It starts no build.
func (c *Client) UpdateImageBuild(ctx context.Context, caller ports.Caller, cluster, ns, name string, req imagebuilds.Request) (imagebuilds.Response, error) {
	return send[imagebuilds.Response](ctx, c, caller.Token, http.MethodPut, nsPath(cluster, ns, "imagebuilds", name), req)
}

func (c *Client) DeleteImageBuild(ctx context.Context, caller ports.Caller, cluster, ns, name string) error {
	return c.do(ctx, caller.Token, http.MethodDelete, nsPath(cluster, ns, "imagebuilds", name), nil, nil)
}

// RebuildImageBuild asks for a build of the ImageBuild's current spec that
// pushes the output image with tag. capp-backend answers 409 while a
// request for another tag waits for the operator to take it.
func (c *Client) RebuildImageBuild(ctx context.Context, caller ports.Caller, cluster, ns, name, tag string) error {
	return c.do(ctx, caller.Token, http.MethodPost, nsPath(cluster, ns, "imagebuilds", name, "rebuild"), map[string]string{"tag": tag}, nil)
}
