package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const minimal = `
publicURL: https://studio.example.com
cappBackend:
  url: https://capp-backend.example.com
clusters:
  - name: c1
    appHostname: "{app}-{namespace}.apps.c1.example.com"
    workspaceHostname: "studio-ws-{app}-{namespace}.apps.c1.example.com"
registry:
  host: registry.example.com
nfs:
  server: nfs.example.com
  exportPath: /exports/rcs-apps
`

func write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "studio.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func noEnv(string) string { return "" }

func TestLoad_Defaults(t *testing.T) {
	c, err := Load(write(t, minimal), noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != ":8080" || c.Agent.MaxSteps != 60 || c.Agent.MaxCheckAttempts != 3 || c.Agent.HistoryRounds != 10 {
		t.Fatalf("defaults: %+v", c)
	}
	if c.CappBackend.Timeout != 30*time.Second || c.Registry.Project != "rcs-apps" || c.Cfunc.Pool != "studio-node" || c.Cfunc.Flavor != "node" {
		t.Fatalf("defaults: %+v", c)
	}
	if c.Web.Dir != "/opt/studio/web" {
		t.Fatalf("web.dir default %q", c.Web.Dir)
	}
}

func TestLoad_RequiresPublicURLAndBackend(t *testing.T) {
	for _, key := range []string{"publicURL", "cappBackend.url"} {
		body := minimal
		switch key {
		case "publicURL":
			body = strings.Replace(body, "publicURL: https://studio.example.com", "", 1)
		case "cappBackend.url":
			body = strings.Replace(body, "  url: https://capp-backend.example.com", "  timeout: 5s", 1)
		}
		_, err := Load(write(t, body), noEnv)
		if err == nil || !strings.Contains(err.Error(), key) {
			t.Fatalf("%s: got %v", key, err)
		}
	}
}

func TestLoad_HostnameTemplatesNeedPlaceholders(t *testing.T) {
	body := strings.Replace(minimal, `"{app}-{namespace}.apps.c1.example.com"`, `"fixed-{namespace}.apps.c1.example.com"`, 1)
	_, err := Load(write(t, body), noEnv)
	if err == nil || !strings.Contains(err.Error(), "{app}") {
		t.Fatalf("got %v", err)
	}
}

func TestLoad_RejectsSecretsInFile(t *testing.T) {
	for _, key := range []string{"apiKey", "token", "password"} {
		body := minimal + "model:\n  driver: openai\n  options:\n    nested:\n      " + key + ": hunter2\n"
		_, err := Load(write(t, body), noEnv)
		if err == nil || !strings.Contains(err.Error(), "secrets come from environment variables") {
			t.Fatalf("%s: got %v", key, err)
		}
	}
}

func TestLoad_EnvIsKept(t *testing.T) {
	c, err := Load(write(t, minimal), func(k string) string { return "v-" + k })
	if err != nil {
		t.Fatal(err)
	}
	if c.Env("X") != "v-X" {
		t.Fatalf("env: %q", c.Env("X"))
	}
}

func TestCluster_Hosts(t *testing.T) {
	c := Cluster{AppHostname: "{app}.{namespace}.apps.example.com", WorkspaceHostname: "ws-{app}-{namespace}.apps.example.com"}
	if c.AppHost("todo", "team-a") != "todo.team-a.apps.example.com" || c.WorkspaceHost("todo", "team-a") != "ws-todo-team-a.apps.example.com" {
		t.Fatalf("%q %q", c.AppHost("todo", "team-a"), c.WorkspaceHost("todo", "team-a"))
	}
}

// Every app needs an image and a data volume: refuse to start without them.
func TestLoad_RequiresRegistryAndNFS(t *testing.T) {
	for key, line := range map[string]string{"registry.host": "  host: registry.example.com\n", "nfs.server": "  server: nfs.example.com\n",
		"nfs.exportPath": "  exportPath: /exports/rcs-apps\n"} {
		_, err := Load(write(t, strings.Replace(minimal, line, "", 1)), noEnv)
		if err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s: got %v", key, err)
		}
	}
}

func TestLoad_UnknownKeyRefused(t *testing.T) {
	for key, body := range map[string]string{
		"publicUrl":   minimal + "publicUrl: https://typo.example.com\n",
		"maxStep":     minimal + "agent:\n  maxStep: 5\n",
		"idleTimeuot": minimal + "jobs:\n  idleTimeuot: 5m\n",
	} {
		_, err := Load(write(t, body), noEnv)
		if err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s: got %v", key, err)
		}
	}
	// Adapter options are the adapter's to check.
	if _, err := Load(write(t, minimal+"model:\n  driver: openai\n  options: { anything: 1 }\n"), noEnv); err != nil {
		t.Fatal(err)
	}
	// The example config has no unknown key.
	if _, err := Load("../../config/studio.example.yaml", noEnv); err != nil {
		t.Fatal(err)
	}
}

func TestLoad_MaxRoundDurationDefault(t *testing.T) {
	c, err := Load(write(t, minimal), noEnv)
	if err != nil || c.Agent.MaxRoundDuration != 20*time.Minute {
		t.Fatalf("%v %v", c.Agent.MaxRoundDuration, err)
	}
}
