// Package gitlab hosts app repositories on GitLab: projects and groups through
// the REST API, and git operations in memory through go-git.
package gitlab

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/registry"
)

// TokenEnv holds the GitLab token (scope api, Owner of the root group).
const TokenEnv = "STUDIO_GITLAB_TOKEN"

// Options are the adapter's settings under git.options.
type Options struct {
	URL       string `yaml:"url"`
	RootGroup string `yaml:"rootGroup"`
	// KeepMembers are never removed by access sync (bots, admins).
	KeepMembers []string `yaml:"keepMembers"`
	// GroupSharePrefix maps a namespace group binding <name> to the GitLab
	// group <prefix>/<name>; empty skips group bindings with a warning.
	GroupSharePrefix string `yaml:"groupSharePrefix"`
}

// Provider implements ports.GitProvider.
type Provider struct {
	opts  Options
	token string
	hc    *http.Client
	slots chan struct{}
}

// New returns a provider; rootGroup defaults to rcs-apps.
func New(opts Options, token string, hc *http.Client) *Provider {
	if opts.RootGroup == "" {
		opts.RootGroup = "rcs-apps"
	}
	opts.URL = strings.TrimRight(opts.URL, "/")
	return &Provider{opts: opts, token: token, hc: hc, slots: make(chan struct{}, maxConcurrentOps)}
}

// Options returns the provider's settings.
func (p *Provider) Options() Options { return p.opts }

// GroupPath is the GitLab group that holds a namespace's app repos.
func (p *Provider) GroupPath(cluster, namespace string) string {
	return p.opts.RootGroup + "/" + cluster + "/" + namespace
}

func (p *Provider) host() string {
	u, err := url.Parse(p.opts.URL)
	if err != nil {
		return "gitlab"
	}
	return u.Hostname()
}

func init() {
	registry.Register("git", "gitlab", func(d registry.Deps, n yaml.Node) (ports.GitProvider, error) {
		return Build(d, n)
	})
}

// Build creates the provider from config; AccessSync uses it to reach the
// GitLab-only member operations.
func Build(d registry.Deps, n yaml.Node) (*Provider, error) {
	var o Options
	if err := n.Decode(&o); err != nil {
		return nil, fmt.Errorf("git.options: %w", err)
	}
	if o.URL == "" {
		return nil, fmt.Errorf("git.options.url is required")
	}
	if u, err := url.Parse(o.URL); err != nil || u.Scheme != "https" && u.Scheme != "http" {
		return nil, fmt.Errorf("git.options.url must be an http(s) URL")
	}
	token := d.Config.Env(TokenEnv)
	if token == "" {
		return nil, fmt.Errorf("%s must be set", TokenEnv)
	}
	return New(o, token, &http.Client{Timeout: 60 * time.Second}), nil
}

var _ ports.GitProvider = (*Provider)(nil)
