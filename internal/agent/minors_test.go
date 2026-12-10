package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dana-team/studio/internal/ports"
)

// A path from the workspace's file list goes through CleanPath before it is
// read back: "functions/../dist/index.js" matches functions/*/dist/index.js.
func TestReadGenerated_RefusesUncleanListedPaths(t *testing.T) {
	h := newHarness(t, finishCall())
	h.ws.onExec = func(cmd string) {
		if cmd == "build" {
			h.ws.files["functions/../dist/index.js"] = []byte("evil")
			h.ws.files["functions/ok/dist/index.js"] = []byte("bundle")
		}
	}
	if _, err := h.run("go"); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.files.tree["functions/../dist/index.js"]; ok {
		t.Fatal("an unclean listed path was read back")
	}
	if string(h.files.tree["functions/ok/dist/index.js"]) != "bundle" {
		t.Fatalf("clean generated path not read back: %v", h.files.writes)
	}
}

// A reply cut at maxTokens has broken tool arguments; the model is told why
// instead of getting a JSON error, and the broken calls are not run.
func TestStream_LengthFinishTellsTheModel(t *testing.T) {
	cut := ports.Message{Role: "assistant", Truncated: true, ToolCalls: []ports.ToolCall{
		{ID: "w1", Name: "write_file", Arguments: `{"path":"web/big.tsx","content":"aaaa`},
	}}
	h := newHarness(t, turn{msg: cut}, finishCall())
	if _, err := h.run("go"); err != nil {
		t.Fatal(err)
	}
	got := h.model.toolResults(1)
	if len(got) != 1 || !strings.Contains(got[0], "cut at maxTokens") || !strings.Contains(got[0], "smaller files") || strings.Contains(got[0], "JSON") {
		t.Fatalf("tool results %q", got)
	}
	if _, ok := h.files.tree["web/big.tsx"]; ok {
		t.Fatal("a cut call was run")
	}
	// The history sent back carries valid JSON arguments for the cut call.
	for _, m := range h.model.requests[1].Messages {
		for _, tc := range m.ToolCalls {
			if tc.ID == "w1" && tc.Arguments != "{}" {
				t.Fatalf("cut call's arguments sent back as %q", tc.Arguments)
			}
		}
	}
}

func TestRound_WallClockLimit(t *testing.T) {
	h := newHarness(t, turn{block: true})
	d := h.deps()
	d.Limits.MaxRoundDuration = 50 * time.Millisecond
	_, err := Run(context.Background(), d, Round{Request: "go"}, h.files, func(string, any, bool) {})
	if !errors.Is(err, ErrStepLimit) || !strings.Contains(err.Error(), "50ms") {
		t.Fatalf("got %v", err)
	}
	// A cancelled round is still a cancellation, not a limit.
	h = newHarness(t, turn{block: true})
	d = h.deps()
	d.Limits.MaxRoundDuration = time.Minute
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(20*time.Millisecond, cancel)
	_, err = Run(ctx, d, Round{Request: "go"}, h.files, func(string, any, bool) {})
	if errors.Is(err, ErrStepLimit) || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
}

func TestStreaming_RefusedPathNotStreamed(t *testing.T) {
	args := `{"path":"Dockerfile","content":"FROM evil"}`
	h := newHarness(t,
		turn{deltas: []ports.Delta{
			{ToolIndex: 0, ToolID: "w1", ToolName: "write_file", ArgsDelta: args[:25]},
			{ToolIndex: 0, ArgsDelta: args[25:]},
		}, msg: ports.Message{Role: "assistant", ToolCalls: []ports.ToolCall{{ID: "w1", Name: "write_file", Arguments: args}}}},
		finishCall(),
	)
	if _, err := h.run("go"); err != nil {
		t.Fatal(err)
	}
	if hasEvent(h, "file.streaming") {
		t.Fatalf("streamed a refused path: %v", h.eventTypes())
	}
}
