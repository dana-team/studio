// Package shared gives every namespace the same registry and git credentials
// (spec D10, the POC's shared-credential model; see docs/deployment.md §7).
package shared

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"

	"gopkg.in/yaml.v3"

	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/registry"
)

// Secret names and the environment variables holding their secrets.
const (
	RegistrySecret      = "studio-registry"
	GitSecret           = "studio-git"
	RegistryPasswordEnv = "STUDIO_REGISTRY_PASSWORD"
	GitTokenEnv         = "STUDIO_GIT_CLONE_TOKEN"
)

// Registry is the push/pull account of the image registry. Host defaults to
// registry.host and must equal it.
type Registry struct {
	Host     string `yaml:"host"`
	Username string `yaml:"username"`
}

// Git is the clone account of the git server.
type Git struct {
	Username string `yaml:"username"`
}

// Options are the adapter's settings under credentials.options.
type Options struct {
	Registry Registry `yaml:"registry"`
	Git      Git      `yaml:"git"`
}

// Provider implements ports.CredentialProvider.
type Provider struct {
	opts             Options
	registryPassword string
	gitToken         string
}

func init() {
	registry.Register("credentials", "shared", func(d registry.Deps, n yaml.Node) (ports.CredentialProvider, error) {
		var o Options
		if err := n.Decode(&o); err != nil {
			return nil, fmt.Errorf("credentials.options: %w", err)
		}
		o, err := withRegistryHost(o, d.Config.Registry.Host)
		if err != nil {
			return nil, err
		}
		return New(o, d.Config.Env(RegistryPasswordEnv), d.Config.Env(GitTokenEnv))
	})
}

// withRegistryHost defaults the pull secret's host to registry.host, where
// app images are pushed, and refuses another: a secret for another host
// would make every pull of an app image fail.
func withRegistryHost(o Options, host string) (Options, error) {
	if o.Registry.Host == "" {
		o.Registry.Host = host
		return o, nil
	}
	if o.Registry.Host != host {
		return o, fmt.Errorf("credentials.options.registry.host %q is not registry.host %q; leave it out to use registry.host", o.Registry.Host, host)
	}
	return o, nil
}

// New checks the settings; both secrets are required.
func New(o Options, registryPassword, gitToken string) (*Provider, error) {
	var errs []error
	if o.Registry.Host == "" || o.Registry.Username == "" {
		errs = append(errs, errors.New("credentials.options.registry.host and .username are required"))
	}
	if o.Git.Username == "" {
		errs = append(errs, errors.New("credentials.options.git.username is required"))
	}
	if registryPassword == "" {
		errs = append(errs, fmt.Errorf("%s must be set", RegistryPasswordEnv))
	}
	if gitToken == "" {
		errs = append(errs, fmt.Errorf("%s must be set", GitTokenEnv))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return &Provider{opts: o, registryPassword: registryPassword, gitToken: gitToken}, nil
}

// Refs are the same names in every namespace.
func (p *Provider) Refs() ports.CredentialRefs {
	return ports.CredentialRefs{Registry: RegistrySecret, Git: GitSecret}
}

// NamespaceSecrets returns the same two Secrets for every namespace.
func (p *Provider) NamespaceSecrets(context.Context, string, string) ([]ports.SecretSpec, error) {
	u, pw := p.opts.Registry.Username, p.registryPassword
	cfg, err := json.Marshal(map[string]any{"auths": map[string]any{p.opts.Registry.Host: map[string]string{
		"username": u, "password": pw, "auth": base64.StdEncoding.EncodeToString([]byte(u + ":" + pw)),
	}}})
	if err != nil {
		return nil, err
	}
	return []ports.SecretSpec{
		{Name: RegistrySecret, Type: "kubernetes.io/dockerconfigjson", Data: map[string]string{".dockerconfigjson": string(cfg)}},
		{Name: GitSecret, Type: "kubernetes.io/basic-auth", Data: map[string]string{"username": p.opts.Git.Username, "password": p.gitToken}},
	}, nil
}

var _ ports.CredentialProvider = (*Provider)(nil)
