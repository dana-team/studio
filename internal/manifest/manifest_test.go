package manifest

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fixtures = "../../schema/testdata"

func TestParse_Fixtures(t *testing.T) {
	valid, _ := filepath.Glob(filepath.Join(fixtures, "valid", "*.yaml"))
	invalid, _ := filepath.Glob(filepath.Join(fixtures, "invalid", "*.yaml"))
	if len(valid) < 2 || len(invalid) < 9 {
		t.Fatalf("fixtures missing: %d valid, %d invalid", len(valid), len(invalid))
	}
	for _, f := range valid {
		data, _ := os.ReadFile(f)
		if _, err := Parse(data); err != nil {
			t.Errorf("%s: %v", filepath.Base(f), err)
		}
	}
	for _, f := range invalid {
		data, _ := os.ReadFile(f)
		first, _, _ := bytes.Cut(data, []byte("\n"))
		expect := strings.TrimPrefix(string(first), "# expect: ")
		_, err := Parse(data)
		var verr *ValidationError
		if !errors.As(err, &verr) {
			t.Errorf("%s: want ValidationError, got %v", filepath.Base(f), err)
			continue
		}
		if !strings.Contains(strings.Join(verr.Issues, "\n"), expect) {
			t.Errorf("%s: issues %q do not contain %q", filepath.Base(f), verr.Issues, expect)
		}
	}
}

func TestParse_Fields(t *testing.T) {
	data, _ := os.ReadFile(filepath.Join(fixtures, "valid", "full.yaml"))
	m, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if m.Metadata.Name != "tickets" || m.Spec.Service.Port != 8080 || len(m.Spec.Functions) != 2 ||
		m.Spec.Functions[0].Triggers[0].Path != "/hook" || m.Spec.Entities[0].Fields["status"].Enum[1] != "closed" ||
		!m.Spec.Entities[0].Fields["title"].Required || m.Spec.Auth.AllowedGroups[0] != "team-a" {
		t.Fatalf("parsed: %+v", m)
	}
}

func template(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(fixtures, "valid", "template.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestAddEntity_KeepsCommentsAndValidates(t *testing.T) {
	src := template(t)
	out, err := AddEntity(src, Entity{Name: "Ticket", Fields: map[string]Field{"title": {Type: "string", Required: true}}})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(out, []byte("# Declares this app")) {
		t.Fatalf("header comment lost:\n%s", out)
	}
	m, err := Parse(out)
	if err != nil || len(m.Spec.Entities) != 2 || m.Spec.Entities[1].Name != "Ticket" || !m.Spec.Entities[1].Fields["title"].Required {
		t.Fatalf("got %+v, %v\n%s", m, err, out)
	}
	out, err = AddEntity(src, Entity{Name: "Note", Fields: map[string]Field{"x": {Type: "string"}}})
	if err == nil || out != nil {
		t.Fatalf("duplicate entity: got %v, %q", err, out)
	}
}

func TestAddFunction_Validates(t *testing.T) {
	src := template(t)
	out, err := AddFunction(src, Function{Name: "daily", Triggers: []Trigger{{Type: "cron", Schedule: "@daily"}}})
	if err != nil {
		t.Fatal(err)
	}
	if m, err := Parse(out); err != nil || len(m.Spec.Functions) != 1 || m.Spec.Functions[0].Triggers[0].Schedule != "@daily" {
		t.Fatalf("got %+v %v", m, err)
	}
	if out, err := AddFunction(src, Function{Name: "empty"}); err == nil || out != nil {
		t.Fatalf("zero triggers: got %v", err)
	}
}

func TestParse_NotYAML(t *testing.T) {
	var verr *ValidationError
	if _, err := Parse([]byte("a: [")); !errors.As(err, &verr) {
		t.Fatalf("got %v", err)
	}
}

func TestSetName_KeepsComments(t *testing.T) {
	src := []byte("# top\napiVersion: studio.rcs.dana.io/v1alpha1\nkind: App\nmetadata:\n  name: app # the name\nspec:\n  template: { name: ts-react-hono, version: \"1\" }\n")
	out, err := SetName(src, "todo")
	if err != nil {
		t.Fatal(err)
	}
	m, err := Parse(out)
	if err != nil || m.Metadata.Name != "todo" || !strings.Contains(string(out), "# top") {
		t.Fatalf("%s %v", out, err)
	}
	if _, err := SetName(src, "Bad Name"); err == nil {
		t.Fatal("invalid name accepted")
	}
}
