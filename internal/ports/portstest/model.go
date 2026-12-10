package portstest

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/dana-team/studio/internal/ports"
)

// Reply is one scripted model answer. Wait, when set, is waited on first
// (or the context, whichever ends first).
type Reply struct {
	Msg  ports.Message
	Err  error
	Wait <-chan struct{}
}

// Model is a scripted ModelProvider. With an empty script it finishes.
type Model struct {
	mu       sync.Mutex
	Script   []Reply
	Requests []ports.ChatRequest
	n        int
}

func (m *Model) Stream(ctx context.Context, req ports.ChatRequest, onDelta func(ports.Delta)) (ports.Message, error) {
	m.mu.Lock()
	m.Requests = append(m.Requests, req)
	var r Reply
	if len(m.Script) > 0 {
		r, m.Script = m.Script[0], m.Script[1:]
	} else {
		r = Reply{Msg: ToolCalls(Call("finish", map[string]string{"summary": "Done."}))}
	}
	m.mu.Unlock()
	if r.Wait != nil {
		select {
		case <-r.Wait:
		case <-ctx.Done():
			return ports.Message{}, ctx.Err()
		}
	}
	if r.Msg.Content != "" {
		onDelta(ports.Delta{Text: r.Msg.Content})
	}
	return r.Msg, r.Err
}

// Add appends replies to the script.
func (m *Model) Add(rs ...Reply) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Script = append(m.Script, rs...)
}

// Calls returns how many requests the model got.
func (m *Model) Calls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.Requests)
}

var callN int
var callMu sync.Mutex

// Call builds a tool call with JSON arguments.
func Call(name string, args any) ports.ToolCall {
	callMu.Lock()
	callN++
	id := fmt.Sprintf("call%d", callN)
	callMu.Unlock()
	b, _ := json.Marshal(args)
	return ports.ToolCall{ID: id, Name: name, Arguments: string(b)}
}

// ToolCalls is an assistant message with the given calls.
func ToolCalls(cs ...ports.ToolCall) ports.Message {
	return ports.Message{Role: "assistant", ToolCalls: cs}
}

// Write is a write_file reply.
func Write(path, content string) Reply {
	return Reply{Msg: ToolCalls(Call("write_file", map[string]string{"path": path, "content": content}))}
}

// Finish is a finish reply.
func Finish(summary string) Reply {
	return Reply{Msg: ToolCalls(Call("finish", map[string]string{"summary": summary}))}
}

// Template is a fake ts-react-hono-like template.
type Template struct{}

func (Template) ID() string      { return "ts-react-hono" }
func (Template) Version() string { return "1" }
func (Template) Skeleton(app string) (ports.FileTree, error) {
	return ports.FileTree{
		"rcs-app.yaml": []byte(Manifest(app)),
		"package.json": []byte(`{"name":"` + app + `"}`),
		"web/App.tsx":  []byte("export default function App() { return null }\n"),
		"Dockerfile":   []byte("FROM node\n"),
	}, nil
}
func (Template) SystemPrompt() string   { return "You build apps." }
func (Template) Checks() []string       { return []string{"typecheck", "test", "build"} }
func (Template) InstallCommand() string { return "install" }
func (Template) GeneratedPaths() []string {
	return []string{"package-lock.json", "functions/*/dist/index.js"}
}
func (Template) CheckContent(string, []byte) error { return nil }
func (Template) Writable(p string) error {
	if p == "Dockerfile" || strings.HasPrefix(p, "scripts/") {
		return fmt.Errorf("%s may not be changed", p)
	}
	return nil
}

// Manifest is a valid rcs-app.yaml for app.
func Manifest(app string) string {
	return `apiVersion: studio.rcs.dana.io/v1alpha1
kind: App
metadata:
  name: ` + app + `
spec:
  template:
    name: ts-react-hono
    version: "1"
`
}

var (
	_ ports.ModelProvider = (*Model)(nil)
	_ ports.Template      = Template{}
)
