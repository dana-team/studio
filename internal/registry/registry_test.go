package registry

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type model interface{ Name() string }

type fake struct{ name string }

func (f fake) Name() string { return f.name }

func TestRegistry_BuildUnknownListsKnown(t *testing.T) {
	Register("test-model-a", "fake", func(Deps, yaml.Node) (model, error) { return fake{}, nil })
	_, err := Build[model]("test-model-a", "nope", Deps{}, yaml.Node{})
	if err == nil || !strings.Contains(err.Error(), "fake") {
		t.Fatalf("got %v", err)
	}
}

func TestRegistry_PassesOptions(t *testing.T) {
	Register("test-model-b", "fake", func(_ Deps, opts yaml.Node) (model, error) {
		var o struct{ Name string }
		if err := opts.Decode(&o); err != nil {
			return nil, err
		}
		return fake{o.Name}, nil
	})
	var node yaml.Node
	if err := yaml.Unmarshal([]byte("name: gpt"), &node); err != nil {
		t.Fatal(err)
	}
	m, err := Build[model]("test-model-b", "fake", Deps{}, *node.Content[0])
	if err != nil || m.Name() != "gpt" {
		t.Fatalf("got %v %v", m, err)
	}
}

func TestRegistry_WrongTypeIsError(t *testing.T) {
	Register("test-model-c", "fake", func(Deps, yaml.Node) (string, error) { return "x", nil })
	if _, err := Build[model]("test-model-c", "fake", Deps{}, yaml.Node{}); err == nil {
		t.Fatal("want error")
	}
}
