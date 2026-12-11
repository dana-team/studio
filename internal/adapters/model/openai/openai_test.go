package openai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dana-team/studio/internal/ports"
)

var ctx = context.Background()

const twoToolCalls = `data: {"choices":[{"delta":{"role":"assistant","content":"Let me "}}]}

data: {"choices":[{"delta":{"content":"look."}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read_file","arguments":""}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":"}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"web/a.ts\"}"}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_2","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"b.ts\","}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":"\"content\":\"x\"}"}}]}}]}

data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}

data: [DONE]

`

func server(t *testing.T, h http.HandlerFunc) *Provider {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	p := New(Options{BaseURL: srv.URL + "/v1", Model: "coder"}, "sk-test", srv.Client())
	p.backoff = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	return p
}

func sse(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(w, body)
}

func TestStream_TextAndToolCalls(t *testing.T) {
	p := server(t, func(w http.ResponseWriter, r *http.Request) { sse(w, twoToolCalls) })
	var text strings.Builder
	var args [2]strings.Builder
	msg, err := p.Stream(ctx, ports.ChatRequest{Messages: []ports.Message{{Role: "user", Content: "hi"}}}, func(d ports.Delta) {
		text.WriteString(d.Text)
		args[d.ToolIndex].WriteString(d.ArgsDelta)
	})
	if err != nil {
		t.Fatal(err)
	}
	if msg.Role != "assistant" || msg.Content != "Let me look." || text.String() != msg.Content {
		t.Fatalf("msg %+v text %q", msg, text.String())
	}
	want := []ports.ToolCall{{ID: "call_1", Name: "read_file", Arguments: `{"path":"web/a.ts"}`}, {ID: "call_2", Name: "write_file", Arguments: `{"path":"b.ts","content":"x"}`}}
	if len(msg.ToolCalls) != 2 || msg.ToolCalls[0] != want[0] || msg.ToolCalls[1] != want[1] {
		t.Fatalf("calls %+v", msg.ToolCalls)
	}
	if args[1].String() != want[1].Arguments {
		t.Fatalf("streamed args %q", args[1].String())
	}
}

func TestStream_SendsToolsAndAuth(t *testing.T) {
	var got map[string]any
	var auth, path string
	p := server(t, func(w http.ResponseWriter, r *http.Request) {
		auth, path = r.Header.Get("Authorization"), r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&got)
		sse(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	})
	req := ports.ChatRequest{
		Messages: []ports.Message{
			{Role: "system", Content: "rules"},
			{Role: "assistant", ToolCalls: []ports.ToolCall{{ID: "c1", Name: "read_file", Arguments: `{"path":"a"}`}}},
			{Role: "tool", ToolCallID: "c1", Content: "file"},
		},
		Tools: []ports.ToolDef{{Name: "read_file", Description: "Read a file", Parameters: json.RawMessage(`{"type":"object"}`)}},
	}
	if _, err := p.Stream(ctx, req, func(ports.Delta) {}); err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer sk-test" || path != "/v1/chat/completions" {
		t.Fatalf("auth %q path %q", auth, path)
	}
	if got["model"] != "coder" || got["stream"] != true || got["tool_choice"] != "auto" || got["max_tokens"] != float64(8192) || got["temperature"] != 0.2 {
		t.Fatalf("body %v", got)
	}
	tools := as[[]any](got["tools"])
	if len(tools) == 0 {
		t.Fatalf("no tools in %v", got)
	}
	tool0 := as[map[string]any](tools[0])
	fn := as[map[string]any](tool0["function"])
	if tool0["type"] != "function" || fn["name"] != "read_file" || as[map[string]any](fn["parameters"])["type"] != "object" {
		t.Fatalf("tools %v", tools)
	}
	msgs := as[[]any](got["messages"])
	if len(msgs) < 3 {
		t.Fatalf("messages %v", msgs)
	}
	asst, tool := as[map[string]any](msgs[1]), as[map[string]any](msgs[2])
	calls := as[[]any](asst["tool_calls"])
	if len(calls) == 0 {
		t.Fatalf("no tool calls in %v", asst)
	}
	tc := as[map[string]any](calls[0])
	if tc["id"] != "c1" || tc["type"] != "function" || as[map[string]any](tc["function"])["arguments"] != `{"path":"a"}` || tool["tool_call_id"] != "c1" || tool["role"] != "tool" {
		t.Fatalf("messages %v", msgs)
	}
}

func TestStream_NoKeyNoAuthHeader(t *testing.T) {
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		sse(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	p := New(Options{BaseURL: srv.URL, Model: "m"}, "", srv.Client())
	if _, err := p.Stream(ctx, ports.ChatRequest{}, func(ports.Delta) {}); err != nil || auth != "" {
		t.Fatalf("auth %q err %v", auth, err)
	}
}

func TestStream_RetriesBeforeFirstByte(t *testing.T) {
	var n atomic.Int32
	p := server(t, func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) < 3 {
			w.WriteHeader(500)
			return
		}
		sse(w, twoToolCalls)
	})
	if _, err := p.Stream(ctx, ports.ChatRequest{}, func(ports.Delta) {}); err != nil || n.Load() != 3 {
		t.Fatalf("err %v requests %d", err, n.Load())
	}
}

func TestStream_GivesUpAfterThreeRetries(t *testing.T) {
	var n atomic.Int32
	p := server(t, func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.WriteHeader(429)
		_, _ = io.WriteString(w, `{"error":{"message":"slow down"}}`)
	})
	_, err := p.Stream(ctx, ports.ChatRequest{}, func(ports.Delta) {})
	if err == nil || !strings.Contains(err.Error(), "429") || !strings.Contains(err.Error(), "slow down") || n.Load() != 4 {
		t.Fatalf("err %v requests %d", err, n.Load())
	}
}

func TestStream_ClientErrorNotRetried(t *testing.T) {
	var n atomic.Int32
	p := server(t, func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.WriteHeader(400)
		_, _ = io.WriteString(w, `{"error":{"message":"model does not support tools"}}`)
	})
	_, err := p.Stream(ctx, ports.ChatRequest{}, func(ports.Delta) {})
	if err == nil || !strings.Contains(err.Error(), "model does not support tools") || n.Load() != 1 {
		t.Fatalf("err %v requests %d", err, n.Load())
	}
}

func TestStream_NoRetryAfterFirstByte(t *testing.T) {
	var n atomic.Int32
	p := server(t, func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		sse(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hel\"}}]}\n\n")
	})
	_, err := p.Stream(ctx, ports.ChatRequest{}, func(ports.Delta) {})
	if !errors.Is(err, ports.ErrStreamInterrupted) || n.Load() != 1 {
		t.Fatalf("err %v requests %d", err, n.Load())
	}
}

func TestStream_CutMidToolCall(t *testing.T) {
	cut, _, _ := strings.Cut(twoToolCalls, `"content\":\"x\"`)
	cut = cut[:strings.LastIndex(cut, "data:")]
	p := server(t, func(w http.ResponseWriter, r *http.Request) { sse(w, cut) })
	_, err := p.Stream(ctx, ports.ChatRequest{}, func(ports.Delta) {})
	if !errors.Is(err, ports.ErrStreamInterrupted) {
		t.Fatalf("err %v", err)
	}
}

func TestStream_ErrorEventInStream(t *testing.T) {
	p := server(t, func(w http.ResponseWriter, r *http.Request) {
		sse(w, "data: {\"error\":{\"message\":\"context length exceeded\"}}\n\n")
	})
	_, err := p.Stream(ctx, ports.ChatRequest{}, func(ports.Delta) {})
	if err == nil || !strings.Contains(err.Error(), "context length exceeded") {
		t.Fatalf("err %v", err)
	}
}

func TestNew_Defaults(t *testing.T) {
	p := New(Options{BaseURL: "http://x/v1/", Model: "m"}, "", nil)
	if p.opts.MaxTokens != 8192 || p.opts.Temperature == nil || *p.opts.Temperature != 0.2 || p.opts.Timeout != 10*time.Minute || p.opts.BaseURL != "http://x/v1" {
		t.Fatalf("%+v", p.opts)
	}
}

func TestStream_LengthFinishMarksTruncated(t *testing.T) {
	cut := `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"a\",\"content\":\"xx"}}]}}]}

data: {"choices":[{"delta":{},"finish_reason":"length"}]}

data: [DONE]

`
	p := server(t, func(w http.ResponseWriter, r *http.Request) { sse(w, cut) })
	msg, err := p.Stream(ctx, ports.ChatRequest{Messages: []ports.Message{{Role: "user", Content: "hi"}}}, func(ports.Delta) {})
	if err != nil || !msg.Truncated || len(msg.ToolCalls) != 1 {
		t.Fatalf("msg %+v err %v", msg, err)
	}
	p = server(t, func(w http.ResponseWriter, r *http.Request) { sse(w, twoToolCalls) })
	if msg, _ := p.Stream(ctx, ports.ChatRequest{}, func(ports.Delta) {}); msg.Truncated {
		t.Fatal("a tool_calls finish is not truncated")
	}
}

// as returns v as a T, or T's zero value when v is not one, so the check that
// reads it fails instead of the test panicking.
func as[T any](v any) T {
	x, _ := v.(T)
	return x
}
