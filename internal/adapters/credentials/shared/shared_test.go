package shared

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"
)

func TestShared_DockerConfigJSON(t *testing.T) {
	p, err := New(Options{Registry: Registry{Host: "registry.example.com", Username: "studio-robot"}, Git: Git{Username: "studio-clone"}}, "reg-pass", "git-token")
	if err != nil {
		t.Fatal(err)
	}
	if r := p.Refs(); r.Registry != "studio-registry" || r.Git != "studio-git" {
		t.Fatalf("refs %+v", r)
	}
	specs, err := p.NamespaceSecrets(context.Background(), "c1", "ns1")
	if err != nil || len(specs) != 2 {
		t.Fatalf("%v %v", specs, err)
	}
	reg, git := specs[0], specs[1]
	if reg.Name != "studio-registry" || reg.Type != "kubernetes.io/dockerconfigjson" {
		t.Fatalf("registry %+v", reg)
	}
	var cfg struct {
		Auths map[string]struct{ Username, Password, Auth string } `json:"auths"`
	}
	if err := json.Unmarshal([]byte(reg.Data[".dockerconfigjson"]), &cfg); err != nil {
		t.Fatal(err)
	}
	a := cfg.Auths["registry.example.com"]
	dec, _ := base64.StdEncoding.DecodeString(a.Auth)
	if string(dec) != "studio-robot:reg-pass" || a.Username != "studio-robot" || a.Password != "reg-pass" {
		t.Fatalf("auths %+v", cfg.Auths)
	}
	if git.Name != "studio-git" || git.Type != "kubernetes.io/basic-auth" || git.Data["username"] != "studio-clone" || git.Data["password"] != "git-token" {
		t.Fatalf("git %+v", git)
	}
}

func TestShared_RequiresSettings(t *testing.T) {
	ok := Options{Registry: Registry{Host: "r", Username: "u"}, Git: Git{Username: "g"}}
	cases := map[string]func() error{
		"no registry password": func() error { _, err := New(ok, "", "t"); return err },
		"no git token":         func() error { _, err := New(ok, "p", ""); return err },
		"no registry host": func() error {
			o := ok
			o.Registry.Host = ""
			_, err := New(o, "p", "t")
			return err
		},
	}
	for name, f := range cases {
		if err := f(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// The pull secret must be for the registry studio pushes app images to
// (registry.host); one for another host makes every image pull fail.
func TestShared_RegistryHostFollowsTheRegistry(t *testing.T) {
	o, err := withRegistryHost(Options{}, "registry.example.com")
	if err != nil || o.Registry.Host != "registry.example.com" {
		t.Fatalf("default: %+v %v", o, err)
	}
	if _, err := withRegistryHost(Options{Registry: Registry{Host: "registry.example.com"}}, "registry.example.com"); err != nil {
		t.Fatalf("same host: %v", err)
	}
	if _, err := withRegistryHost(Options{Registry: Registry{Host: "other.example.com"}}, "registry.example.com"); err == nil {
		t.Fatal("another host: no error")
	}
}
