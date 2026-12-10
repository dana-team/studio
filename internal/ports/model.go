package ports

import (
	"context"
	"encoding/json"
	"errors"
)

// ErrStreamInterrupted: the model's answer stopped before it was complete.
// It is never retried, because part of the answer was already delivered.
var ErrStreamInterrupted = errors.New("model stream interrupted")

// Message is one chat message.
type Message struct {
	Role       string // system, user, assistant, tool
	Content    string
	ToolCalls  []ToolCall
	ToolCallID string
	// Truncated: the model stopped at its output limit (maxTokens), so the
	// last tool call's arguments are likely cut off. Never sent to a model.
	Truncated bool
}

// ToolCall is a tool the model asked to run, with its JSON arguments.
type ToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// ToolDef describes a tool to the model; Parameters is a JSON Schema.
type ToolDef struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

// ChatRequest is one model turn.
type ChatRequest struct {
	Messages []Message
	Tools    []ToolDef
}

// Delta is a piece of a streaming answer: text, or part of a tool call.
type Delta struct {
	Text      string
	ToolIndex int
	ToolID    string
	ToolName  string
	ArgsDelta string
}

// ModelProvider is a chat-completion model with streaming tool calls.
type ModelProvider interface {
	Stream(ctx context.Context, req ChatRequest, onDelta func(Delta)) (Message, error)
}
