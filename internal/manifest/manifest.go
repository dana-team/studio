// Package manifest parses and validates rcs-app.yaml exactly as @dana-team/sdk does:
// the shared JSON Schema, then the same code checks. The fixtures in
// schema/testdata are run by both, so the two cannot drift apart.
package manifest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"

	"github.com/dana-team/studio/schema"
)

// tagStr is the YAML tag of a plain string scalar.
const tagStr = "!!str"

// Manifest is a validated rcs-app.yaml.
type Manifest struct {
	APIVersion string   `yaml:"apiVersion"`
	Kind       string   `yaml:"kind"`
	Metadata   Metadata `yaml:"metadata"`
	Spec       Spec     `yaml:"spec"`
}

type Metadata struct {
	Name string `yaml:"name"`
}

type Spec struct {
	Template  TemplateRef `yaml:"template"`
	Service   Service     `yaml:"service"`
	Functions []Function  `yaml:"functions,omitempty"`
	Entities  []Entity    `yaml:"entities,omitempty"`
	Auth      Auth        `yaml:"auth"`
}

type TemplateRef struct {
	Name    string `yaml:"name"`
	Version string `yaml:"version"`
}

type Service struct {
	Port int      `yaml:"port,omitempty"`
	Size string   `yaml:"size,omitempty"`
	Env  []EnvVar `yaml:"env,omitempty"`
}

type EnvVar struct {
	Name  string `yaml:"name"`
	Value string `yaml:"value"`
}

type Function struct {
	Name     string    `yaml:"name"`
	Triggers []Trigger `yaml:"triggers"`
}

// Trigger is an http (Method, Path) or cron (Schedule) trigger.
type Trigger struct {
	Type     string `yaml:"type"`
	Method   string `yaml:"method,omitempty"`
	Path     string `yaml:"path,omitempty"`
	Schedule string `yaml:"schedule,omitempty"`
}

type Entity struct {
	Name   string           `yaml:"name"`
	Fields map[string]Field `yaml:"fields"`
}

type Field struct {
	Type     string   `yaml:"type"`
	Required bool     `yaml:"required,omitempty"`
	Enum     []string `yaml:"enum,omitempty"`
}

type Auth struct {
	Enabled       *bool    `yaml:"enabled,omitempty"`
	AllowedUsers  []string `yaml:"allowedUsers,omitempty"`
	AllowedGroups []string `yaml:"allowedGroups,omitempty"`
}

// ValidationError lists every problem found, in the SDK's wording.
type ValidationError struct {
	Issues []string
}

func (e *ValidationError) Error() string {
	return "rcs-app.yaml is invalid: " + strings.Join(e.Issues, "; ")
}

// reservedFields are on every stored record; prototypeNames would shadow
// methods every record needs in JavaScript. Both lists match @dana-team/sdk.
var (
	reservedFields = []string{"id", "createdAt", "updatedAt"}
	prototypeNames = []string{
		"constructor", "hasOwnProperty", "isPrototypeOf", "propertyIsEnumerable", "toLocaleString",
		"toString", "valueOf", "__proto__", "__defineGetter__", "__defineSetter__", "__lookupGetter__", "__lookupSetter__",
	}
)

var compiled = sync.OnceValues(func() (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schema.JSON))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("rcs-app.schema.json", doc); err != nil {
		return nil, err
	}
	return c.Compile("rcs-app.schema.json")
})

// Parse validates rcs-app.yaml and decodes it.
func Parse(data []byte) (*Manifest, error) {
	var doc any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, &ValidationError{Issues: []string{"not valid YAML: " + err.Error()}}
	}
	if err := validateSchema(doc); err != nil {
		return nil, err
	}
	var m Manifest
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, &ValidationError{Issues: []string{err.Error()}}
	}
	if issues := checks(&m); len(issues) > 0 {
		return nil, &ValidationError{Issues: issues}
	}
	return &m, nil
}

func validateSchema(doc any) error {
	sch, err := compiled()
	if err != nil {
		return fmt.Errorf("manifest schema: %w", err)
	}
	// Round-trip through JSON so the validator sees JSON types (json.Number).
	raw, err := json.Marshal(doc)
	if err != nil {
		return &ValidationError{Issues: []string{"not valid YAML: " + err.Error()}}
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return &ValidationError{Issues: []string{err.Error()}}
	}
	err = sch.Validate(inst)
	if err == nil {
		return nil
	}
	var verr *jsonschema.ValidationError
	if !errors.As(err, &verr) {
		return err
	}
	var issues []string
	for _, u := range verr.BasicOutput().Errors {
		if u.Error == nil {
			continue
		}
		loc := u.InstanceLocation
		if loc == "" {
			loc = "/"
		}
		issues = append(issues, loc+" "+u.Error.String())
	}
	return &ValidationError{Issues: issues}
}

func checks(m *Manifest) []string {
	var issues []string
	for _, e := range m.Spec.Entities {
		names := make([]string, 0, len(e.Fields))
		for f := range e.Fields {
			names = append(names, f)
		}
		slices.Sort(names)
		for _, f := range names {
			switch {
			case slices.Contains(reservedFields, f):
				issues = append(issues, fmt.Sprintf("entity %q: reserved field %q (every record already has id, createdAt and updatedAt)", e.Name, f))
			case slices.Contains(prototypeNames, f):
				issues = append(issues, fmt.Sprintf("entity %q: reserved field %q (a built-in JavaScript object property)", e.Name, f))
			}
		}
	}
	for _, n := range duplicates(m.Spec.Entities, func(e Entity) string { return e.Name }) {
		issues = append(issues, fmt.Sprintf("duplicate entity %q", n))
	}
	for _, n := range duplicates(m.Spec.Functions, func(f Function) string { return f.Name }) {
		issues = append(issues, fmt.Sprintf("duplicate function %q", n))
	}
	return issues
}

func duplicates[T any](items []T, name func(T) string) []string {
	seen := map[string]bool{}
	var dup []string
	for _, it := range items {
		n := name(it)
		if seen[n] {
			dup = append(dup, n)
		}
		seen[n] = true
	}
	return dup
}

// AddEntity appends an entity to spec.entities, keeping the file's comments.
// The result must validate; otherwise it returns an error and nil.
func AddEntity(src []byte, e Entity) ([]byte, error) {
	return appendTo(src, "entities", e)
}

// AddFunction appends a function to spec.functions, under the same rules.
func AddFunction(src []byte, f Function) ([]byte, error) {
	return appendTo(src, "functions", f)
}

// SetName sets metadata.name, under the same rules.
func SetName(src []byte, name string) ([]byte, error) {
	root, err := parseNode(src)
	if err != nil {
		return nil, err
	}
	md := mapValue(root.Content[0], "metadata")
	if md == nil {
		return nil, &ValidationError{Issues: []string{"rcs-app.yaml has no metadata"}}
	}
	n := mapValue(md, "name")
	if n == nil {
		n = &yaml.Node{Kind: yaml.ScalarNode, Tag: tagStr}
		md.Content = append(md.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: tagStr, Value: "name"}, n)
	}
	n.Value, n.Tag, n.Style = name, tagStr, 0
	return encodeValid(root)
}

func parseNode(src []byte) (*yaml.Node, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(src, &root); err != nil || len(root.Content) == 0 {
		return nil, &ValidationError{Issues: []string{"rcs-app.yaml is not valid YAML"}}
	}
	return &root, nil
}

func appendTo(src []byte, key string, item any) ([]byte, error) {
	root, err := parseNode(src)
	if err != nil {
		return nil, err
	}
	spec := mapValue(root.Content[0], "spec")
	if spec == nil {
		return nil, &ValidationError{Issues: []string{"rcs-app.yaml has no spec"}}
	}
	list := mapValue(spec, key)
	if list == nil {
		list = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		spec.Content = append(spec.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: tagStr, Value: key}, list)
	}
	var itemNode yaml.Node
	if err := itemNode.Encode(item); err != nil {
		return nil, err
	}
	list.Content = append(list.Content, &itemNode)
	return encodeValid(root)
}

// encodeValid writes the document back and returns it only if it validates.
func encodeValid(root *yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(root); err != nil {
		return nil, err
	}
	if _, err := Parse(buf.Bytes()); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func mapValue(m *yaml.Node, key string) *yaml.Node {
	if m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}
