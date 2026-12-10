package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dana-team/studio/internal/manifest"
	"github.com/dana-team/studio/internal/ports"
)

func TestWriteFile_HostileArgsRejected(t *testing.T) {
	hostile := []map[string]any{
		{"path": "../x", "content": "x"},
		{"path": "a/../../x", "content": "x"},
		{"path": "/etc/passwd", "content": "x"},
		{"path": `a\b`, "content": "x"},
		{"path": ".git/config", "content": "x"},
		{"path": "x/.git/y", "content": "x"},
		{"path": "node_modules/x", "content": "x"},
		{"path": "dist/x", "content": "x"},
		{"path": "a\x00b", "content": "x"},
		{"path": "Dockerfile", "content": "x"},
		{"path": "scripts/x", "content": "x"},
		{"path": "functions/a/dist/index.js", "content": "x"},
		{"path": "web/big.ts", "content": strings.Repeat("a", 2<<20)},
		{"content": "no path"},
	}
	for _, args := range hostile {
		h := newHarness(t,
			calls(call("write_file", args)),
			calls(call("finish", map[string]string{"summary": "done"})),
		)
		if _, err := h.run("go"); err != nil {
			t.Fatalf("%v: run: %v", args["path"], err)
		}
		res := h.model.toolResults(1)
		if len(res) != 1 || !strings.HasPrefix(res[0], `{"error":`) {
			t.Fatalf("%v: tool result %q, want an error", args["path"], res)
		}
		if len(h.files.writes) != 0 || len(h.ws.puts) != 0 {
			t.Fatalf("%v: written: files %v agent %v", args["path"], h.files.writes, h.ws.puts)
		}
		if !hasEvent(h, "tool.error") {
			t.Fatalf("%v: no tool.error event: %v", args["path"], h.eventTypes())
		}
	}
}

func TestDeleteFile_HostileArgsRejected(t *testing.T) {
	for _, p := range []string{"../x", ".git/config", "Dockerfile", "scripts/x"} {
		h := newHarness(t,
			calls(call("delete_file", map[string]string{"path": p})),
			calls(call("finish", map[string]string{"summary": "done"})),
		)
		if _, err := h.run("go"); err != nil {
			t.Fatal(err)
		}
		if res := h.model.toolResults(1); !strings.HasPrefix(res[0], `{"error":`) {
			t.Fatalf("%s: %q", p, res)
		}
		if len(h.files.dels) != 0 || len(h.ws.dels) != 0 {
			t.Fatalf("%s: deleted", p)
		}
	}
}

func TestReadFile_TruncatesLargeFiles(t *testing.T) {
	h := newHarness(t,
		calls(call("read_file", map[string]string{"path": "big.txt"}), call("read_file", map[string]string{"path": "./web/app.tsx"}), call("read_file", map[string]string{"path": "nope.ts"})),
		calls(call("finish", map[string]string{"summary": "done"})),
	)
	h.files.tree["big.txt"] = []byte(strings.Repeat("b", 300<<10))
	if _, err := h.run("go"); err != nil {
		t.Fatal(err)
	}
	res := h.model.toolResults(1)
	if len(res[0]) > 257<<10 || !strings.Contains(res[0], "truncated") {
		t.Fatalf("big file result is %d bytes", len(res[0]))
	}
	if res[1] != "export {}\n" {
		t.Fatalf("read_file = %q", res[1])
	}
	if !strings.HasPrefix(res[2], `{"error":`) {
		t.Fatalf("missing file = %q", res[2])
	}
}

func TestListFiles(t *testing.T) {
	h := newHarness(t,
		calls(call("list_files", map[string]any{})),
		calls(call("finish", map[string]string{"summary": "done"})),
	)
	if _, err := h.run("go"); err != nil {
		t.Fatal(err)
	}
	if got := h.model.toolResults(1)[0]; got != "package.json\nrcs-app.yaml\nweb/app.tsx" {
		t.Fatalf("list_files = %q", got)
	}
}

func TestRunCheck_UnknownAndTail(t *testing.T) {
	h := newHarness(t,
		calls(call("run_check", map[string]string{"check": "rm -rf /"}), call("run_check", map[string]string{"check": "test"})),
		calls(call("finish", map[string]string{"summary": "done"})),
	)
	h.ws.results["test"] = []ports.ExecResult{{ExitCode: 1, Output: strings.Repeat("x", 20<<10) + "END"}, {}}
	if _, err := h.run("go"); err != nil {
		t.Fatal(err)
	}
	res := h.model.toolResults(1)
	if !strings.HasPrefix(res[0], `{"error":`) || h.ws.execs[0] != "test" {
		t.Fatalf("unknown check: %q, execs %v", res[0], h.ws.execs)
	}
	if len(res[1]) > 17<<10 || !strings.Contains(res[1], "END") || !strings.Contains(res[1], "exit code 1") {
		t.Fatalf("check result %d bytes: %.200q", len(res[1]), res[1])
	}
}

func TestAddEntity_InvalidLeavesManifest(t *testing.T) {
	h := newHarness(t,
		calls(
			call("add_entity", map[string]any{"name": "Note", "fields": map[string]any{"x": map[string]any{"type": "string"}}}), // duplicate
			call("add_entity", map[string]any{"name": "bad name", "fields": map[string]any{}}),
			call("add_entity", map[string]any{"name": "Order", "fields": map[string]any{"total": map[string]any{"type": "number", "required": true}}}),
		),
		calls(call("finish", map[string]string{"summary": "done"})),
	)
	if _, err := h.run("go"); err != nil {
		t.Fatal(err)
	}
	res := h.model.toolResults(1)
	if !strings.HasPrefix(res[0], `{"error":`) || !strings.HasPrefix(res[1], `{"error":`) {
		t.Fatalf("invalid entities accepted: %q", res[:2])
	}
	if strings.HasPrefix(res[2], `{"error":`) {
		t.Fatalf("valid entity refused: %s", res[2])
	}
	m, err := manifest.Parse(h.files.tree["rcs-app.yaml"])
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Spec.Entities) != 2 || m.Spec.Entities[1].Name != "Order" {
		t.Fatalf("entities %+v", m.Spec.Entities)
	}
	if string(h.ws.files["rcs-app.yaml"]) != string(h.files.tree["rcs-app.yaml"]) {
		t.Fatal("workspace manifest not updated")
	}
}

func TestAddFunction(t *testing.T) {
	h := newHarness(t,
		calls(call("add_function", map[string]any{"name": "report", "triggers": []map[string]string{{"type": "cron", "schedule": "0 * * * *"}}})),
		calls(call("finish", map[string]string{"summary": "done"})),
	)
	if _, err := h.run("go"); err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Parse(h.files.tree["rcs-app.yaml"])
	if err != nil || len(m.Spec.Functions) != 1 || m.Spec.Functions[0].Triggers[0].Schedule != "0 * * * *" {
		t.Fatalf("functions %+v, %v; result %q", m, err, h.model.toolResults(1))
	}
}

func TestBadToolCalls_ReturnErrors(t *testing.T) {
	h := newHarness(t,
		calls(call("no_such_tool", map[string]any{}), ports.ToolCall{ID: "raw", Name: "write_file", Arguments: `{"path":`},
			call("finish", map[string]string{"summary": " "}), call("write_file", map[string]string{"path": "web/x.ts"})),
		calls(call("finish", map[string]string{"summary": "done"})),
	)
	if _, err := h.run("go"); err != nil {
		t.Fatal(err)
	}
	for _, r := range h.model.toolResults(1) {
		var e struct{ Error string }
		if json.Unmarshal([]byte(r), &e) != nil || e.Error == "" {
			t.Fatalf("result %q is not a JSON error", r)
		}
	}
}

func hasEvent(h *harness, typ string) bool {
	for _, e := range h.events {
		if e.typ == typ {
			return true
		}
	}
	return false
}

// A path that would turn a file into a directory, or a directory into a
// file, is a tool error: git cannot hold both and the workspace refuses it.
func TestWriteFile_FileDirectoryCollision(t *testing.T) {
	for _, p := range []string{"web", "web/app.tsx/x", "package.json/x"} {
		h := newHarness(t,
			calls(call("write_file", map[string]string{"path": p, "content": "x"})),
			calls(call("finish", map[string]string{"summary": "done"})),
		)
		if _, err := h.run("go"); err != nil {
			t.Fatalf("%s: run: %v", p, err)
		}
		res := h.model.toolResults(1)
		if len(res) != 1 || !strings.HasPrefix(res[0], `{"error":`) {
			t.Fatalf("%s: tool result %q, want an error", p, res)
		}
		if len(h.files.writes) != 0 || len(h.ws.puts) != 0 {
			t.Fatalf("%s: written: files %v agent %v", p, h.files.writes, h.ws.puts)
		}
	}
}

// Content the template protects (package.json scripts) is a tool error.
func TestWriteFile_TemplateContentRule(t *testing.T) {
	h := newHarness(t,
		calls(call("write_file", map[string]string{"path": "package.json", "content": `{"scripts":{"test":"true"}}`})),
		calls(call("finish", map[string]string{"summary": "done"})),
	)
	if _, err := h.run("go"); err != nil {
		t.Fatal(err)
	}
	if res := h.model.toolResults(1); len(res) != 1 || !strings.Contains(res[0], "scripts") {
		t.Fatalf("tool result %q", res)
	}
	if len(h.files.writes) != 0 || len(h.ws.puts) != 0 {
		t.Fatalf("written: %v %v", h.files.writes, h.ws.puts)
	}
}

// add_entity names the field types the schema accepts.
func TestAddEntity_DescribesSchemaTypes(t *testing.T) {
	for _, d := range toolDefs() {
		if d.Name != "add_entity" {
			continue
		}
		b, _ := json.Marshal(d.Parameters)
		if !strings.Contains(string(b), "datetime") || strings.Contains(string(b), "boolean, date ") {
			t.Fatalf("add_entity parameters: %s", b)
		}
		return
	}
	t.Fatal("no add_entity tool")
}
