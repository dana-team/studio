package agent

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/dana-team/studio/internal/ports"
)

func finishCall() turn { return calls(call("finish", map[string]string{"summary": "Added a page."})) }

func TestRun_HappyPath(t *testing.T) {
	h := newHarness(t,
		turn{deltas: []ports.Delta{{Text: "Writing."}}, msg: ports.Message{Role: "assistant", Content: "Writing.", ToolCalls: []ports.ToolCall{
			call("write_file", map[string]string{"path": "./web/page.tsx", "content": "export const P = 1\n"}),
		}}},
		calls(call("run_check", map[string]string{"check": "typecheck"})),
		finishCall(),
	)
	h.ws.onExec = func(cmd string) {
		if cmd == "build" {
			h.ws.files["functions/a/dist/index.js"] = []byte("bundle")
		}
	}
	res, err := h.run("add a page")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || res.Summary != "Added a page." {
		t.Fatalf("result %+v", res)
	}
	if want := []string{"typecheck", "typecheck", "test", "build"}; !slices.Equal(h.ws.execs, want) {
		t.Fatalf("execs %v, want %v", h.ws.execs, want)
	}
	if string(h.files.tree["web/page.tsx"]) != "export const P = 1\n" || string(h.ws.files["web/page.tsx"]) != "export const P = 1\n" {
		t.Fatal("page not written to files and workspace")
	}
	if string(h.files.tree["functions/a/dist/index.js"]) != "bundle" {
		t.Fatalf("generated path not read back: %v", h.files.writes)
	}
	// The first request: system prompt with the template prompt, the file list and the manifest; then the request.
	first := h.model.requests[0].Messages
	if first[0].Role != "system" || !strings.Contains(first[0].Content, "TEMPLATE PROMPT") ||
		!strings.Contains(first[0].Content, "web/app.tsx") || !strings.Contains(first[0].Content, "name: shop") {
		t.Fatalf("system prompt %q", first[0].Content)
	}
	if last := first[len(first)-1]; last.Role != "user" || last.Content != "add a page" {
		t.Fatalf("last message %+v", last)
	}
	if len(h.model.requests[0].Tools) != 8 {
		t.Fatalf("%d tools", len(h.model.requests[0].Tools))
	}
	for _, typ := range []string{"model.text", "tool.call", "file.written", "check.started", "check.finished"} {
		if !hasEvent(h, typ) {
			t.Fatalf("no %s event in %v", typ, h.eventTypes())
		}
	}
	for _, e := range h.events {
		if e.persist != (e.typ != "model.text" && e.typ != "file.streaming") {
			t.Fatalf("%s persist=%v", e.typ, e.persist)
		}
	}
}

func TestRun_StreamsFileContent(t *testing.T) {
	args := `{"path":"web/s.tsx","content":"hello"}`
	h := newHarness(t,
		turn{deltas: []ports.Delta{
			{ToolIndex: 0, ToolID: "w1", ToolName: "write_file", ArgsDelta: args[:20]},
			{ToolIndex: 0, ArgsDelta: args[20:]},
		}, msg: ports.Message{Role: "assistant", ToolCalls: []ports.ToolCall{{ID: "w1", Name: "write_file", Arguments: args}}}},
		finishCall(),
	)
	if _, err := h.run("go"); err != nil {
		t.Fatal(err)
	}
	var text string
	for _, e := range h.events {
		if e.typ == "file.streaming" {
			d, _ := e.data.(map[string]any)
			if d["path"] != "web/s.tsx" {
				t.Fatalf("streaming %v", d)
			}
			delta, _ := d["delta"].(string)
			text += delta
		}
	}
	if text != "hello" {
		t.Fatalf("streamed %q", text)
	}
}

func TestRun_HistoryIsBounded(t *testing.T) {
	h := newHarness(t, finishCall())
	hist := make([]ports.Message, 0, 10)
	for i := range 5 {
		hist = append(hist, ports.Message{Role: "user", Content: "req" + string(rune('0'+i))}, ports.Message{Role: "assistant", Content: "sum"})
	}
	_, err := Run(t.Context(), h.deps(), Round{Request: "now", History: hist}, h.files, func(string, any, bool) {})
	if err != nil {
		t.Fatal(err)
	}
	msgs := h.model.requests[0].Messages
	if len(msgs) != 1+4+1 || msgs[1].Content != "req3" || msgs[5].Content != "now" {
		t.Fatalf("messages %+v", msgs)
	}
}

func TestRun_InstallWhenPackageJSONChanged(t *testing.T) {
	h := newHarness(t,
		calls(call("write_file", map[string]string{"path": "package.json", "content": `{"name":"shop","dependencies":{"zod":"3"}}`})),
		finishCall(),
	)
	h.ws.onExec = func(cmd string) {
		if cmd == "install" {
			h.ws.files["package-lock.json"] = []byte("lock v2")
		}
	}
	if _, err := h.run("add zod"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"install", "typecheck", "test", "build"}; !slices.Equal(h.ws.execs, want) {
		t.Fatalf("execs %v", h.ws.execs)
	}
	if string(h.files.tree["package-lock.json"]) != "lock v2" {
		t.Fatal("lockfile not read back")
	}

	// Without a package.json change there is no install.
	h2 := newHarness(t, calls(call("write_file", map[string]string{"path": "web/x.ts", "content": "1"})), finishCall())
	if _, err := h2.run("x"); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(h2.ws.execs, "install") {
		t.Fatalf("install ran: %v", h2.ws.execs)
	}
}

func TestRun_ChecksFailThenFix(t *testing.T) {
	h := newHarness(t,
		finishCall(),
		calls(call("write_file", map[string]string{"path": "web/app.tsx", "content": "fixed"})),
		finishCall(),
	)
	h.ws.results["typecheck"] = []ports.ExecResult{{ExitCode: 2, Output: "TS2322: bad type"}, {}}
	res, err := h.run("go")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed {
		t.Fatal("not changed")
	}
	fail := h.model.toolResults(1)[0]
	if !strings.Contains(fail, "typecheck") || !strings.Contains(fail, "TS2322") {
		t.Fatalf("finish failure result %q", fail)
	}
	// The first finish stopped at typecheck; the second ran all three.
	if want := []string{"typecheck", "typecheck", "test", "build"}; !slices.Equal(h.ws.execs, want) {
		t.Fatalf("execs %v", h.ws.execs)
	}
}

func TestRun_ChecksNeverPass(t *testing.T) {
	h := newHarness(t, finishCall(), finishCall(), finishCall())
	h.ws.results["test"] = []ports.ExecResult{{ExitCode: 1, Output: "1 failing"}}
	_, err := h.run("go")
	if !errors.Is(err, ErrChecksFailed) {
		t.Fatalf("err %v, want ErrChecksFailed", err)
	}
	var ce *ChecksError
	if !errors.As(err, &ce) || len(ce.Failures) != 1 || ce.Failures[0].Check != "test" || !strings.Contains(ce.Failures[0].Output, "1 failing") {
		t.Fatalf("checks error %+v", ce)
	}
}

func TestRun_NeverFinishes(t *testing.T) {
	turns := make([]turn, 0, 21)
	for range 21 {
		turns = append(turns, calls(call("list_files", map[string]any{})))
	}
	h := newHarness(t, turns...)
	if _, err := h.run("go"); !errors.Is(err, ErrStepLimit) {
		t.Fatalf("err %v, want ErrStepLimit", err)
	}
	if len(h.model.requests) != 21 {
		t.Fatalf("%d model calls", len(h.model.requests))
	}
}

func TestRun_NoToolCallsTwice(t *testing.T) {
	h := newHarness(t,
		turn{msg: ports.Message{Role: "assistant", Content: "I think..."}},
		turn{msg: ports.Message{Role: "assistant", Content: "Still thinking"}},
	)
	if _, err := h.run("go"); !errors.Is(err, ErrStepLimit) {
		t.Fatalf("err %v", err)
	}
	msgs := h.model.requests[1].Messages
	if last := msgs[len(msgs)-1]; last.Role != "user" || !strings.Contains(last.Content, "finish") {
		t.Fatalf("reminder %+v", last)
	}

	// One reminder is enough when the model then uses its tools.
	h2 := newHarness(t, turn{msg: ports.Message{Role: "assistant", Content: "hmm"}}, finishCall())
	if _, err := h2.run("go"); err != nil {
		t.Fatal(err)
	}
}

func TestRun_StreamInterrupted(t *testing.T) {
	h := newHarness(t,
		calls(call("write_file", map[string]string{"path": "web/a.ts", "content": "a"})),
		turn{deltas: []ports.Delta{{ToolIndex: 0, ToolID: "x", ToolName: "write_file", ArgsDelta: `{"path":"web/b.ts","content":"par`}}, err: ports.ErrStreamInterrupted},
	)
	_, err := h.run("go")
	if !errors.Is(err, ErrModel) || !errors.Is(err, ports.ErrStreamInterrupted) {
		t.Fatalf("err %v", err)
	}
	if string(h.files.tree["web/a.ts"]) != "a" {
		t.Fatal("earlier write lost")
	}
	if _, ok := h.files.tree["web/b.ts"]; ok {
		t.Fatal("partial write applied")
	}
}

func TestRun_InvalidManifestBlocksFinish(t *testing.T) {
	h := newHarness(t,
		calls(call("write_file", map[string]string{"path": "rcs-app.yaml", "content": "kind: Nope\n"})),
		finishCall(),
		calls(call("write_file", map[string]string{"path": "rcs-app.yaml", "content": testManifest})),
		finishCall(),
	)
	res, err := h.run("go")
	if err != nil {
		t.Fatal(err)
	}
	if fail := h.model.toolResults(2)[0]; !strings.Contains(fail, "rcs-app.yaml") {
		t.Fatalf("finish result %q", fail)
	}
	if !res.Changed {
		t.Fatal("not changed")
	}
}

func TestRun_NothingChanged(t *testing.T) {
	h := newHarness(t, finishCall())
	res, err := h.run("what does this app do?")
	if err != nil || res.Changed {
		t.Fatalf("res %+v err %v", res, err)
	}
}
