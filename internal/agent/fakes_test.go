package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dana-team/studio/internal/ports"
)

// turn is one scripted model answer: deltas to stream, then the message or err.
type turn struct {
	deltas []ports.Delta
	msg    ports.Message
	err    error
	// block waits for the round's context to end and returns its error.
	block bool
}

type fakeModel struct {
	t        *testing.T
	turns    []turn
	requests []ports.ChatRequest
}

func (m *fakeModel) Stream(ctx context.Context, req ports.ChatRequest, onDelta func(ports.Delta)) (ports.Message, error) {
	m.requests = append(m.requests, ports.ChatRequest{Messages: slices.Clone(req.Messages), Tools: req.Tools})
	if len(m.turns) == 0 {
		m.t.Fatalf("model called %d times, script has no more turns", len(m.requests))
	}
	tr := m.turns[0]
	m.turns = m.turns[1:]
	for _, d := range tr.deltas {
		onDelta(d)
	}
	if tr.block {
		<-ctx.Done()
		return ports.Message{}, ctx.Err()
	}
	return tr.msg, tr.err
}

// lastToolResults returns the tool messages sent with the n-th request.
func (m *fakeModel) toolResults(n int) []string {
	var out []string
	msgs := m.requests[n].Messages
	for i := len(msgs) - 1; i >= 0 && msgs[i].Role == "tool"; i-- {
		out = append([]string{msgs[i].Content}, out...)
	}
	return out
}

var callSeq int

func call(name string, args any) ports.ToolCall {
	callSeq++
	b, _ := json.Marshal(args)
	return ports.ToolCall{ID: fmt.Sprintf("c%d", callSeq), Name: name, Arguments: string(b)}
}

func calls(cs ...ports.ToolCall) turn {
	return turn{msg: ports.Message{Role: "assistant", ToolCalls: cs}}
}

type fakeAgent struct {
	mu    sync.Mutex
	files map[string][]byte
	puts  []string
	dels  []string
	execs []string
	// results per command, consumed in order; the last one repeats.
	results map[string][]ports.ExecResult
	onExec  func(cmd string)
}

func newFakeAgent() *fakeAgent {
	return &fakeAgent{files: map[string][]byte{}, results: map[string][]ports.ExecResult{}}
}

func (a *fakeAgent) PutTree(ctx context.Context, tree ports.FileTree) error { return nil }
func (a *fakeAgent) PutFile(ctx context.Context, p string, data []byte) error {
	a.puts = append(a.puts, p)
	a.files[p] = data
	return nil
}
func (a *fakeAgent) DeleteFile(ctx context.Context, p string) error {
	a.dels = append(a.dels, p)
	delete(a.files, p)
	return nil
}
func (a *fakeAgent) GetFile(ctx context.Context, p string) ([]byte, error) {
	if b, ok := a.files[p]; ok {
		return b, nil
	}
	return nil, ports.ErrNotFound
}
func (a *fakeAgent) ListFiles(ctx context.Context) ([]string, error) {
	return slices.Sorted(maps.Keys(a.files)), nil
}
func (a *fakeAgent) Exec(ctx context.Context, cmd string) (ports.ExecResult, error) {
	a.execs = append(a.execs, cmd)
	if a.onExec != nil {
		a.onExec(cmd)
	}
	rs := a.results[cmd]
	if len(rs) == 0 {
		return ports.ExecResult{Output: cmd + " ok"}, nil
	}
	r := rs[0]
	if len(rs) > 1 {
		a.results[cmd] = rs[1:]
	}
	return r, nil
}
func (a *fakeAgent) Restart(ctx context.Context) error               { return nil }
func (a *fakeAgent) PreviewLink(ctx context.Context) (string, error) { return "", nil }
func (a *fakeAgent) Logs(ctx context.Context, f func(string)) error  { return nil }

type fakeTemplate struct{}

func (fakeTemplate) ID() string                              { return "fake" }
func (fakeTemplate) Version() string                         { return "1" }
func (fakeTemplate) Skeleton(string) (ports.FileTree, error) { return nil, nil }
func (fakeTemplate) SystemPrompt() string                    { return "TEMPLATE PROMPT" }
func (fakeTemplate) Checks() []string                        { return []string{"typecheck", "test", "build"} }
func (fakeTemplate) InstallCommand() string                  { return "install" }
func (fakeTemplate) GeneratedPaths() []string {
	return []string{"package-lock.json", "functions/*/dist/index.js"}
}
func (fakeTemplate) CheckContent(p string, data []byte) error {
	if p == "package.json" && strings.Contains(string(data), `"test":"true"`) {
		return fmt.Errorf("package.json scripts are the template's checks and may not be changed")
	}
	return nil
}
func (fakeTemplate) Writable(p string) error {
	if p == "Dockerfile" || p == "package-lock.json" || strings.HasPrefix(p, "scripts/") {
		return fmt.Errorf("%s may not be changed", p)
	}
	if parts := strings.Split(p, "/"); len(parts) >= 3 && parts[0] == "functions" && parts[2] == "dist" {
		return fmt.Errorf("%s is written by the build", p)
	}
	return nil
}

type memFiles struct {
	tree   ports.FileTree
	writes []string
	dels   []string
}

func (f *memFiles) Tree() ports.FileTree { return maps.Clone(f.tree) }
func (f *memFiles) Write(p string, data []byte) error {
	f.writes = append(f.writes, p)
	f.tree[p] = data
	return nil
}
func (f *memFiles) Delete(p string) error {
	f.dels = append(f.dels, p)
	delete(f.tree, p)
	return nil
}

const testManifest = `apiVersion: studio.rcs.dana.io/v1alpha1
kind: App
metadata:
  name: shop
spec:
  template:
    name: ts-react-hono
    version: "1"
  entities:
    - name: Note
      fields:
        title: { type: string, required: true }
`

func newFiles() *memFiles {
	return &memFiles{tree: ports.FileTree{
		"rcs-app.yaml": []byte(testManifest),
		"package.json": []byte(`{"name":"shop"}`),
		"web/app.tsx":  []byte("export {}\n"),
	}}
}

type event struct {
	typ     string
	data    any
	persist bool
}

type harness struct {
	model  *fakeModel
	ws     *fakeAgent
	files  *memFiles
	events []event
}

func newHarness(t *testing.T, turns ...turn) *harness {
	return &harness{model: &fakeModel{t: t, turns: turns}, ws: newFakeAgent(), files: newFiles()}
}

func (h *harness) deps() Deps {
	return Deps{Model: h.model, Workspace: h.ws, Template: fakeTemplate{}, Limits: Limits{MaxSteps: 20, MaxCheckAttempts: 3, HistoryRounds: 2}}
}

func (h *harness) run(req string) (Result, error) {
	return Run(context.Background(), h.deps(), Round{Request: req}, h.files, func(typ string, data any, persist bool) {
		h.events = append(h.events, event{typ, data, persist})
	})
}

func (h *harness) eventTypes() []string {
	var out []string
	for _, e := range h.events {
		out = append(out, e.typ)
	}
	return out
}
