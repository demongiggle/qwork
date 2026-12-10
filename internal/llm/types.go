// Package llm defines the minimal provider-neutral types ported from
// qcode/internal/llm (commit a0ec122).
//
// Only the surface needed by the core agent loop is kept:
// Message / Tool / ToolCall / ToolResult / Request / Response / Provider.
package llm

import (
	"context"
	"encoding/json"
)

// ToolCall is one function call requested by the model.
type ToolCall struct {
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// Image is provider-neutral binary image input attached to a message.
type Image struct {
	MediaType string
	Data      []byte
}

// Message is a single conversation turn. ToolCallID/ToolCalls follow the
// same pairing convention as qcode: an assistant message carries ToolCalls,
// each result comes back as a message with Role "tool" + ToolCallID.
type Message struct {
	Role        string     `json:"role"`
	Attachments []string   `json:"attachments,omitempty"`
	Content     string     `json:"content,omitempty"`
	Name        string     `json:"name,omitempty"`
	ToolCallID  string     `json:"tool_call_id,omitempty"`
	ToolCalls   []ToolCall `json:"tool_calls,omitempty"`
	Images      []Image    `json:"-"`
}

// Tool is a JSON-schema style function declaration exposed to the model.
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// Request is what the agent sends to the model each turn.
type Request struct {
	Model    string
	Messages []Message
	Tools    []Tool
	// ThinkingLevel optionally overrides the provider default for this turn.
	// Empty = use provider default. Values: off/minimal/low/medium/high/xhigh.
	ThinkingLevel string
}

// Usage is optional token accounting returned by providers.
type Usage struct {
	InputTokens  int `json:"input_tokens,omitempty"`
	OutputTokens int `json:"output_tokens,omitempty"`
}

// Response is what the provider returns for one turn.
type Response struct {
	Message    Message `json:"message"`
	Usage      *Usage  `json:"usage,omitempty"`
	ResponseID string  `json:"response_id,omitempty"`
}

// ToolResult is one tool execution result fed back to the model.
type ToolResult struct {
	ToolCallID string  `json:"tool_call_id"`
	Name       string  `json:"name"`
	Content    string  `json:"content"`
	IsError    bool    `json:"is_error,omitempty"`
	Images     []Image `json:"-"`
}

// StreamCallback receives streamed text deltas (may be nil = ignore).
type StreamCallback func(delta string)

// Provider is the only thing the agent loop needs from an LLM backend.
// This mirrors qcode's llm.Provider minimum: Name + Complete.
type Provider interface {
	Name() string
	Complete(ctx context.Context, req Request, onText StreamCallback) (Response, error)
}

// ModelValidator optionally validates the model name before a run,
// same hook qcode's runWithInput checks.
type ModelValidator interface {
	ValidateModel(model string) error
}
