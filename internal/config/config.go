// Package config loads studio's YAML configuration.
//
// Each port section names an adapter (driver) and passes it an opaque options
// node, which only that adapter decodes. Secrets never live in this file: they
// come from environment variables, read through Config.Env.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Port selects the adapter for one port and carries its options.
type Port struct {
	Driver  string    `yaml:"driver"`
	Options yaml.Node `yaml:"options"`
}

// Cluster is a capp-backend cluster studio may deploy to, with the hostname
// templates for apps and workspaces ({app} and {namespace} are substituted).
type Cluster struct {
	Name              string `yaml:"name"`
	AppHostname       string `yaml:"appHostname"`
	WorkspaceHostname string `yaml:"workspaceHostname"`
}

// Config is studio's whole configuration.
type Config struct {
	Listen      string `yaml:"listen"`
	PublicURL   string `yaml:"publicURL"`
	CappBackend struct {
		URL     string        `yaml:"url"`
		Timeout time.Duration `yaml:"timeout"`
	} `yaml:"cappBackend"`
	Clusters []Cluster `yaml:"clusters"`
	// Console is the RCS console (capp-frontend), which serves studio's UI
	// in its Studio section: it calls the API from the browser, and app
	// users log in on its /app-login. ExtraOrigins may also call the API
	// (e.g. http://localhost:3000 for UI development).
	Console struct {
		URL          string   `yaml:"url"`
		ExtraOrigins []string `yaml:"extraOrigins"`
	} `yaml:"console"`
	Registry struct {
		Host    string `yaml:"host"`
		Project string `yaml:"project"`
	} `yaml:"registry"`
	// Cfunc and NFS are platform facts shared by the namespace prerequisites
	// and the runtime adapter.
	Cfunc struct {
		Pool   string `yaml:"pool"`
		Flavor string `yaml:"flavor"`
	} `yaml:"cfunc"`
	NFS struct {
		Server     string `yaml:"server"`
		ExportPath string `yaml:"exportPath"`
		Capacity   string `yaml:"capacity"`
	} `yaml:"nfs"`
	// Jobs are the background jobs (internal/jobs). They run only when
	// STUDIO_JOBS_TOKEN is set, with STUDIO_SERVICE_TOKEN or ServiceUser plus
	// STUDIO_SERVICE_PASSWORD as studio's own capp-backend credential.
	Jobs struct {
		// IdleTimeout: a session with no heartbeat for this long is ended
		// and its workspace deleted, once its lease has expired.
		IdleTimeout time.Duration `yaml:"idleTimeout"`
		ServiceUser string        `yaml:"serviceUser"`
		// RepoDeletionInterval: how often studio asks the git host whether
		// the repositories of apps pending deletion are gone (default 10m).
		// This job runs in studio's process, needs no service credential,
		// and runs whether or not STUDIO_JOBS_TOKEN is set.
		RepoDeletionInterval time.Duration `yaml:"repoDeletionInterval"`
	} `yaml:"jobs"`
	Agent struct {
		MaxSteps         int `yaml:"maxSteps"`
		MaxCheckAttempts int `yaml:"maxCheckAttempts"`
		HistoryRounds    int `yaml:"historyRounds"`
		// MaxRoundDuration bounds one round's wall-clock time (default 20m).
		MaxRoundDuration time.Duration `yaml:"maxRoundDuration"`
	} `yaml:"agent"`

	Store       Port `yaml:"store"`
	Model       Port `yaml:"model"`
	Git         Port `yaml:"git"`
	AccessSync  Port `yaml:"accessSync"`
	Credentials Port `yaml:"credentials"`
	Template    Port `yaml:"template"`
	Preview     Port `yaml:"preview"`
	Builder     Port `yaml:"builder"`
	Runtime     Port `yaml:"runtime"`
	AppAuth     Port `yaml:"appAuth"`

	// Env reads an environment variable; adapters read their secrets with it.
	Env func(string) string `yaml:"-"`
}

// AppHost is an app's hostname on this cluster.
func (c Cluster) AppHost(app, namespace string) string { return render(c.AppHostname, app, namespace) }

// WorkspaceHost is an app's preview workspace hostname on this cluster.
func (c Cluster) WorkspaceHost(app, namespace string) string {
	return render(c.WorkspaceHostname, app, namespace)
}

func render(tmpl, app, namespace string) string {
	return strings.NewReplacer("{app}", app, "{namespace}", namespace).Replace(tmpl)
}

// Cluster returns the configured cluster with this name.
func (c *Config) Cluster(name string) (Cluster, bool) {
	for _, cl := range c.Clusters {
		if cl.Name == name {
			return cl, true
		}
	}
	return Cluster{}, false
}

// Load reads and validates the file at path. env is used for secrets.
func Load(path string, env func(string) string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	var c Config
	// Unknown keys are refused, so a typo is not silently a default.
	// Adapter options (yaml.Node) are checked by their adapters.
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	c.Env = env
	c.defaults()
	if err := c.validate(); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	return &c, nil
}

func (c *Config) defaults() {
	set := func(v *string, d string) {
		if *v == "" {
			*v = d
		}
	}
	setInt := func(v *int, d int) {
		if *v == 0 {
			*v = d
		}
	}
	set(&c.Listen, ":8080")
	set(&c.Registry.Project, "rcs-apps")
	set(&c.NFS.Capacity, "1Gi")
	set(&c.Cfunc.Pool, "studio-node")
	set(&c.Cfunc.Flavor, "node")
	if c.CappBackend.Timeout == 0 {
		c.CappBackend.Timeout = 30 * time.Second
	}
	if c.Jobs.IdleTimeout == 0 {
		c.Jobs.IdleTimeout = 15 * time.Minute
	}
	if c.Jobs.RepoDeletionInterval == 0 {
		c.Jobs.RepoDeletionInterval = 10 * time.Minute
	}
	if c.Agent.MaxRoundDuration == 0 {
		c.Agent.MaxRoundDuration = 20 * time.Minute
	}
	setInt(&c.Agent.MaxSteps, 60)
	setInt(&c.Agent.MaxCheckAttempts, 3)
	setInt(&c.Agent.HistoryRounds, 10)
}

func (c *Config) validate() error {
	var errs []error
	if c.PublicURL == "" {
		errs = append(errs, errors.New("publicURL is required"))
	}
	if c.CappBackend.URL == "" {
		errs = append(errs, errors.New("cappBackend.url is required"))
	}
	if c.Console.URL == "" {
		errs = append(errs, errors.New("console.url is required: the RCS console that serves studio's UI"))
	} else if !isOrigin(c.Console.URL) {
		errs = append(errs, fmt.Errorf("console.url %q must be an http(s) URL with no path, e.g. https://console.example.com", c.Console.URL))
	}
	for i, o := range c.Console.ExtraOrigins {
		if !isOrigin(o) {
			errs = append(errs, fmt.Errorf("console.extraOrigins[%d] %q must be an origin, e.g. http://localhost:3000", i, o))
		}
	}
	if len(c.Clusters) == 0 {
		errs = append(errs, errors.New("clusters: at least one cluster is required"))
	}
	if c.Jobs.IdleTimeout < 2*time.Minute {
		errs = append(errs, errors.New("jobs.idleTimeout must be at least 2m, a session's lease"))
	}
	if c.Jobs.RepoDeletionInterval < time.Minute {
		errs = append(errs, errors.New("jobs.repoDeletionInterval must be at least 1m"))
	}
	for i, cl := range c.Clusters {
		if cl.Name == "" {
			errs = append(errs, fmt.Errorf("clusters[%d].name is required", i))
		}
		for key, tmpl := range map[string]string{"appHostname": cl.AppHostname, "workspaceHostname": cl.WorkspaceHostname} {
			if !strings.Contains(tmpl, "{app}") || !strings.Contains(tmpl, "{namespace}") {
				errs = append(errs, fmt.Errorf("clusters[%d].%s must contain {app} and {namespace}", i, key))
			}
		}
	}
	// Every app is an image in the registry with its data on NFS (spec D8, D9).
	if c.Registry.Host == "" {
		errs = append(errs, errors.New("registry.host is required"))
	}
	if c.NFS.Server == "" || c.NFS.ExportPath == "" {
		errs = append(errs, errors.New("nfs.server and nfs.exportPath are required"))
	}
	for name, p := range c.ports() {
		if key := secretKey(&p.Options); key != "" {
			errs = append(errs, fmt.Errorf("%s.options.%s: secrets come from environment variables, not the config file", name, key))
		}
	}
	return errors.Join(errs...)
}

// ConsoleOrigins are the origins that may call the API from a browser.
func (c *Config) ConsoleOrigins() []string {
	out := make([]string, 0, 1+len(c.Console.ExtraOrigins))
	out = append(out, strings.TrimRight(c.Console.URL, "/"))
	for _, o := range c.Console.ExtraOrigins {
		out = append(out, strings.TrimRight(o, "/"))
	}
	return out
}

// AppLoginURL is the console page that app users are sent to for logging in.
func (c *Config) AppLoginURL() string {
	return strings.TrimRight(c.Console.URL, "/") + "/app-login"
}

// isOrigin: scheme http(s), a host, and nothing after it but an optional "/".
func isOrigin(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil &&
		(u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == ""
}

func (c *Config) ports() map[string]Port {
	return map[string]Port{
		"store": c.Store, "model": c.Model, "git": c.Git, "accessSync": c.AccessSync,
		"credentials": c.Credentials, "template": c.Template, "preview": c.Preview,
		"builder": c.Builder, "runtime": c.Runtime, "appAuth": c.AppAuth,
	}
}

var secretKeys = map[string]bool{"apikey": true, "token": true, "password": true, "secret": true, "clientsecret": true}

// secretKey returns the first mapping key under n that names a secret.
func secretKey(n *yaml.Node) string {
	if n.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(n.Content); i += 2 {
			if secretKeys[strings.ToLower(n.Content[i].Value)] {
				return n.Content[i].Value
			}
		}
	}
	for _, child := range n.Content {
		if key := secretKey(child); key != "" {
			return key
		}
	}
	return ""
}
