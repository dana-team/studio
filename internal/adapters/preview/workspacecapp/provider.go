// Package workspacecapp runs each app's live preview as a Capp,
// studio-ws-<app>, from the workspace image (spec D6).
package workspacecapp

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/dana-team/capp-backend/pkg/api/capps"
	"github.com/dana-team/capp-backend/pkg/api/secrets"
	"gopkg.in/yaml.v3"

	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/config"
	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/registry"
)

// Options are the adapter's settings under preview.options.
type Options struct {
	Image        string        `yaml:"image"`
	Size         string        `yaml:"size"`
	ReadyTimeout time.Duration `yaml:"readyTimeout"`
}

// Provider implements ports.PreviewProvider.
type Provider struct {
	opts    Options
	cfg     *config.Config
	backend *cappbackend.Client
	hc      *http.Client
	poll    time.Duration
	baseURL func(host string) string
}

func init() {
	registry.Register("preview", "workspace-capp", func(d registry.Deps, n yaml.Node) (ports.PreviewProvider, error) {
		var o Options
		if err := n.Decode(&o); err != nil {
			return nil, fmt.Errorf("preview.options: %w", err)
		}
		if o.Image == "" {
			return nil, errors.New("preview.options.image is required")
		}
		return New(o, d.Config, d.Backend, &http.Client{}), nil
	})
}

// New applies the defaults: size medium, readyTimeout 3m.
func New(o Options, cfg *config.Config, backend *cappbackend.Client, hc *http.Client) *Provider {
	if o.Size == "" {
		o.Size = string(capps.CappSizeMedium)
	}
	if o.ReadyTimeout == 0 {
		o.ReadyTimeout = 3 * time.Minute
	}
	return &Provider{opts: o, cfg: cfg, backend: backend, hc: hc, poll: 2 * time.Second,
		baseURL: func(host string) string { return "https://" + host }}
}

// Name is the workspace Capp's and Secret's name.
func Name(app string) string { return "studio-ws-" + app }

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// secret returns the workspace token, creating the Secret when missing.
func (p *Provider) secret(ctx context.Context, caller ports.Caller, ref ports.RepoRef) (string, error) {
	name := Name(ref.App)
	s, err := p.backend.GetSecret(ctx, caller, ref.Cluster, ref.Namespace, name)
	if cappbackend.IsNotFound(err) {
		ws, err1 := randomToken()
		data, err2 := randomToken()
		if err := errors.Join(err1, err2); err != nil {
			return "", err
		}
		s, err = p.backend.CreateSecret(ctx, caller, ref.Cluster, ref.Namespace, secrets.SecretRequest{
			Name: name, Type: "Opaque", Data: map[string]string{"WORKSPACE_TOKEN": ws, "RCS_DATA_TOKEN": data},
		})
		if err == nil {
			return ws, nil
		}
		if cappbackend.IsConflict(err) { // created meanwhile
			s, err = p.backend.GetSecret(ctx, caller, ref.Cluster, ref.Namespace, name)
		}
	}
	if err != nil {
		return "", err
	}
	tok := s.Data["WORKSPACE_TOKEN"]
	if tok == "" {
		return "", fmt.Errorf("workspace Secret %s has no WORKSPACE_TOKEN; delete it to start over", name)
	}
	return tok, nil
}

// cappRequest sets no routeSpec: Knative already serves the workspace on its
// default hostname, and a route for that same name conflicts with the Capp webhooks.
func (p *Provider) cappRequest(spec ports.WorkspaceSpec) capps.CappRequest {
	name := Name(spec.Ref.App)
	one, port := int32(1), int32(8080)
	fromSecret := func(key string) capps.EnvVar {
		return capps.EnvVar{Name: key, ValueFrom: &capps.EnvVarSource{SecretKeyRef: &capps.KeySelector{Name: name, Key: key}}}
	}
	return capps.CappRequest{
		Name:          name,
		Image:         p.opts.Image,
		ContainerPort: &port,
		Size:          capps.CappSize(p.opts.Size),
		ScaleSpec:     capps.ScaleSpec{MinReplicas: &one, MaxReplicas: &one},
		Env: []capps.EnvVar{
			fromSecret("WORKSPACE_TOKEN"),
			fromSecret("RCS_DATA_TOKEN"),
			{Name: "RCS_APP_ID", Value: spec.Ref.Cluster + "/" + spec.Ref.Namespace + "/" + spec.Ref.App},
			{Name: "RCS_AUTH_MODE", Value: "preview"},
			{Name: "RCS_PREVIEW_USER", Value: spec.Owner.Username},
			{Name: "RCS_PREVIEW_GROUPS", Value: strings.Join(spec.Owner.Groups, ",")},
		},
	}
}

// Ensure creates the workspace Secret and Capp when missing and waits until
// the agent answers. An existing Capp is reused as it is, unless its preview
// runs as another user (the app was taken over): then it is updated to the
// new owner's identity, and Ensure waits until the new revision serves.
// capp-backend errors (quota, admission, access) are returned unchanged.
func (p *Provider) Ensure(ctx context.Context, caller ports.Caller, spec ports.WorkspaceSpec) (ports.Workspace, error) {
	ref := spec.Ref
	cl, ok := p.cfg.Cluster(ref.Cluster)
	if !ok {
		return ports.Workspace{}, fmt.Errorf("cluster %q is not configured in studio", ref.Cluster)
	}
	host := cl.WorkspaceHost(ref.App, ref.Namespace)
	token, err := p.secret(ctx, caller, ref)
	if err != nil {
		return ports.Workspace{}, err
	}
	wantUser := ""
	existing, err := p.backend.GetCapp(ctx, caller, ref.Cluster, ref.Namespace, Name(ref.App))
	switch {
	case cappbackend.IsNotFound(err):
		_, err = p.backend.CreateCapp(ctx, caller, ref.Cluster, ref.Namespace, p.cappRequest(spec))
		if cappbackend.IsConflict(err) {
			err = nil
		}
	case err == nil && previewUser(existing.Env) != spec.Owner.Username:
		_, err = p.backend.UpdateCapp(ctx, caller, ref.Cluster, ref.Namespace, Name(ref.App), p.cappRequest(spec))
		wantUser = spec.Owner.Username
	}
	if err != nil {
		return ports.Workspace{}, err
	}
	ws := ports.Workspace{Ref: ref, URL: p.baseURL(host), Token: token}
	if err := p.waitReady(ctx, caller, ws, wantUser); err != nil {
		return ports.Workspace{}, err
	}
	ws.URL = "https://" + host
	return ws, nil
}

func previewUser(env []capps.EnvVar) string {
	for _, e := range env {
		if e.Name == "RCS_PREVIEW_USER" {
			return e.Value
		}
	}
	return ""
}

// waitReady waits until the agent answers and, when user is set, until it
// runs as user: after an update the old revision answers until Knative
// switches to the new one.
func (p *Provider) waitReady(ctx context.Context, caller ports.Caller, ws ports.Workspace, user string) error {
	deadline := time.Now().Add(p.opts.ReadyTimeout)
	agent := newAgentClient(ws.URL, ws.Token, p.hc)
	for {
		probe, cancel := context.WithTimeout(ctx, 10*time.Second)
		var err error
		if user == "" {
			_, err = agent.ListFiles(probe)
		} else {
			var info agentInfo
			if info, err = agent.Info(probe); err == nil && info.PreviewUser != user {
				err = errOldRevision
			}
		}
		cancel()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			reason := "no answer from " + ws.URL
			if user != "" {
				reason = "the workspace did not restart for " + user
			}
			if c, err := p.backend.GetCapp(ctx, caller, ws.Ref.Cluster, ws.Ref.Namespace, Name(ws.Ref.App)); err == nil {
				for _, cond := range c.Status.Conditions {
					if cond.Type == "Ready" && cond.Message != "" {
						reason += ": " + cond.Message
					}
				}
			}
			return fmt.Errorf("%w after %s: %s", ports.ErrWorkspaceNotReady, p.opts.ReadyTimeout, reason)
		}
		select {
		case <-time.After(p.poll):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Destroy deletes the workspace Capp and its Secret; missing ones are fine.
func (p *Provider) Destroy(ctx context.Context, caller ports.Caller, ref ports.RepoRef) error {
	name := Name(ref.App)
	err := p.backend.DeleteCapp(ctx, caller, ref.Cluster, ref.Namespace, name)
	if err != nil && !cappbackend.IsNotFound(err) {
		return err
	}
	err = p.backend.DeleteSecret(ctx, caller, ref.Cluster, ref.Namespace, name)
	if err != nil && !cappbackend.IsNotFound(err) {
		return err
	}
	return nil
}

// Agent is the client of the workspace's agent API.
func (p *Provider) Agent(ws ports.Workspace) ports.WorkspaceAgent {
	return newAgentClient(ws.URL, ws.Token, p.hc)
}

var _ ports.PreviewProvider = (*Provider)(nil)
