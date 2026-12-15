// Package openai is a ModelProvider for any OpenAI-compatible
// /chat/completions endpoint with streaming tool calls (vLLM, Ollama,
// LiteLLM and most model gateways).
package openai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/registry"
)

// APIKeyEnv holds the endpoint's API key; it is optional.
const APIKeyEnv = "STUDIO_MODEL_API_KEY"

// Options are the adapter's settings under model.options.
type Options struct {
	BaseURL     string        `yaml:"baseURL"`
	Model       string        `yaml:"model"`
	MaxTokens   int           `yaml:"maxTokens"`
	Temperature *float64      `yaml:"temperature"`
	Timeout     time.Duration `yaml:"timeout"`
}

// Provider implements ports.ModelProvider.
type Provider struct {
	opts    Options
	key     string
	hc      *http.Client
	backoff []time.Duration
}

func init() {
	registry.Register("model", "openai", func(d registry.Deps, n yaml.Node) (ports.ModelProvider, error) {
		var o Options
		if err := n.Decode(&o); err != nil {
			return nil, fmt.Errorf("model.options: %w", err)
		}
		if o.BaseURL == "" || o.Model == "" {
			return nil, errors.New("model.options.baseURL and model.options.model are required")
		}
		// No client timeout: a long answer streams for minutes; Options.Timeout bounds each call.
		return New(o, d.Config.Env(APIKeyEnv), &http.Client{}), nil
	})
}

// New applies the defaults: maxTokens 8192, temperature 0.2, timeout 10m.
func New(o Options, key string, hc *http.Client) *Provider {
	o.BaseURL = strings.TrimRight(o.BaseURL, "/")
	if o.MaxTokens == 0 {
		o.MaxTokens = 8192
	}
	if o.Temperature == nil {
		t := 0.2
		o.Temperature = &t
	}
	if o.Timeout == 0 {
		o.Timeout = 10 * time.Minute
	}
	if hc == nil {
		hc = &http.Client{}
	}
	return &Provider{opts: o, key: key, hc: hc, backoff: []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}}
}

type wireFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
	Arguments   *string         `json:"arguments,omitempty"`
}

type wireToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function wireFunction `json:"function"`
}

type wireMessage struct {
	Role       string         `json:"role"`
	Content    *string        `json:"content"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

type wireTool struct {
	Type     string       `json:"type"`
	Function wireFunction `json:"function"`
}

type wireRequest struct {
	Model       string        `json:"model"`
	Messages    []wireMessage `json:"messages"`
	Tools       []wireTool    `json:"tools,omitempty"`
	ToolChoice  string        `json:"tool_choice,omitempty"`
	Stream      bool          `json:"stream"`
	MaxTokens   int           `json:"max_tokens"`
	Temperature float64       `json:"temperature"`
}

type wireError struct {
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type chunk struct {
	wireError
	Choices []struct {
		Delta struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
}

func (p *Provider) body(req ports.ChatRequest) ([]byte, error) {
	w := wireRequest{Model: p.opts.Model, Stream: true, MaxTokens: p.opts.MaxTokens, Temperature: *p.opts.Temperature}
	for _, m := range req.Messages {
		wm := wireMessage{Role: m.Role, ToolCallID: m.ToolCallID}
		if m.Content != "" || len(m.ToolCalls) == 0 {
			c := m.Content
			wm.Content = &c
		}
		for _, tc := range m.ToolCalls {
			args := tc.Arguments
			wm.ToolCalls = append(wm.ToolCalls, wireToolCall{ID: tc.ID, Type: "function", Function: wireFunction{Name: tc.Name, Arguments: &args}})
		}
		w.Messages = append(w.Messages, wm)
	}
	for _, t := range req.Tools {
		w.Tools = append(w.Tools, wireTool{Type: "function", Function: wireFunction{Name: t.Name, Description: t.Description, Parameters: t.Parameters}})
	}
	if len(w.Tools) > 0 {
		w.ToolChoice = "auto"
	}
	return json.Marshal(w)
}

// open posts the request, retrying 429, 5xx and connection failures before
// any of the answer has arrived.
func (p *Provider) open(ctx context.Context, body []byte) (*http.Response, error) {
	var last error
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.opts.BaseURL+"/chat/completions", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		if p.key != "" {
			req.Header.Set("Authorization", "Bearer "+p.key)
		}
		resp, err := p.hc.Do(req)
		retry := err != nil && ctx.Err() == nil
		if err == nil {
			if resp.StatusCode == http.StatusOK {
				return resp, nil
			}
			last = statusError(resp)
			retry = resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		} else {
			last = fmt.Errorf("model: %w", err)
		}
		if !retry || attempt >= len(p.backoff) {
			return nil, last
		}
		select {
		case <-time.After(p.backoff[attempt]):
		case <-ctx.Done():
			return nil, last
		}
	}
}

func statusError(resp *http.Response) error {
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var we wireError
	msg := strings.TrimSpace(string(b))
	if json.Unmarshal(b, &we) == nil && we.Error != nil && we.Error.Message != "" {
		msg = we.Error.Message
	}
	if len(msg) > 512 {
		msg = msg[:512]
	}
	return fmt.Errorf("model: HTTP %d: %s", resp.StatusCode, msg)
}

type partialCall struct {
	id, name string
	args     strings.Builder
}

// Stream sends one turn and streams the answer to onDelta.
func (p *Provider) Stream(ctx context.Context, req ports.ChatRequest, onDelta func(ports.Delta)) (ports.Message, error) {
	ctx, cancel := context.WithTimeout(ctx, p.opts.Timeout)
	defer cancel()
	body, err := p.body(req)
	if err != nil {
		return ports.Message{}, err
	}
	resp, err := p.open(ctx, body)
	if err != nil {
		return ports.Message{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	var text strings.Builder
	calls := map[int]*partialCall{}
	finished, truncated := false, false
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			finished = true
			break
		}
		var c chunk
		if err := json.Unmarshal([]byte(data), &c); err != nil {
			return ports.Message{}, fmt.Errorf("model: bad stream event: %w", err)
		}
		if c.Error != nil {
			return ports.Message{}, fmt.Errorf("model: %s", c.Error.Message)
		}
		for _, ch := range c.Choices {
			if ch.Delta.Content != "" {
				text.WriteString(ch.Delta.Content)
				onDelta(ports.Delta{Text: ch.Delta.Content})
			}
			for _, tc := range ch.Delta.ToolCalls {
				pc := calls[tc.Index]
				if pc == nil {
					pc = &partialCall{}
					calls[tc.Index] = pc
				}
				if tc.ID != "" {
					pc.id = tc.ID
				}
				if tc.Function.Name != "" {
					pc.name = tc.Function.Name
				}
				pc.args.WriteString(tc.Function.Arguments)
				onDelta(ports.Delta{ToolIndex: tc.Index, ToolID: tc.ID, ToolName: tc.Function.Name, ArgsDelta: tc.Function.Arguments})
			}
			if ch.FinishReason != nil && *ch.FinishReason != "" {
				finished = true
				truncated = *ch.FinishReason == "length"
			}
		}
	}
	if err := sc.Err(); err != nil && !finished {
		return ports.Message{}, fmt.Errorf("%w: %w", ports.ErrStreamInterrupted, err)
	}
	if !finished {
		return ports.Message{}, ports.ErrStreamInterrupted
	}
	msg := ports.Message{Role: "assistant", Content: text.String(), Truncated: truncated}
	idx := make([]int, 0, len(calls))
	for i := range calls {
		idx = append(idx, i)
	}
	slices.Sort(idx)
	for _, i := range idx {
		c := calls[i]
		msg.ToolCalls = append(msg.ToolCalls, ports.ToolCall{ID: c.id, Name: c.name, Arguments: c.args.String()})
	}
	return msg, nil
}

var _ ports.ModelProvider = (*Provider)(nil)
