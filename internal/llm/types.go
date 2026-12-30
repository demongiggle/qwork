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

// ToolImagePrompt accompanies tool images sent under the provider's user role.
const ToolImagePrompt = "Image data loaded by the requested tool calls."

// WebPreview is UI-only. Binary data and remote playback URLs stay in the server.
type WebPreview struct {
	Type        string `json:"type"`
	Size        int64  `json:"size"`
	Token       string `json:"token,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Mode        string `json:"mode"`
}

// Message is a single conversation turn. ToolCallID/ToolCalls follow the
// same pairing convention as qcode: an assistant message carries ToolCalls,
// each result comes back as a message with Role "tool" + ToolCallID.
type Message struct {
	WebPreview    *WebPreview       `json:"web_preview,omitempty"`
	Usage         *Usage            `json:"usage,omitempty"` // Local completion metadata, excluded from provider requests.
	ResponseItems []json.RawMessage `json:"response_items,omitempty"`
	Snapshot      string            `json:"snapshot,omitempty"`
	Internal      bool              `json:"internal,omitempty"` // Keep in history, omit from chat bubbles.
	Role          string            `json:"role"`
	Attachments   []string          `json:"attachments,omitempty"`
	Selection     string            `json:"selection,omitempty"`
	Content       string            `json:"content,omitempty"`
	Name          string            `json:"name,omitempty"`
	ToolCallID    string            `json:"tool_call_id,omitempty"`
	ToolCalls     []ToolCall        `json:"tool_calls,omitempty"`
	Images        []Image           `json:"-"`
}

// Tool is a JSON-schema style function declaration exposed to the model.
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// Request is what the agent sends to the model each turn.
type Request struct {
	OnToolArguments ToolArgumentsCallback `json:"-"`
	OnThinking      func()                `json:"-"` // Status only, never reasoning text.
	Model           string
	Messages        []Message
	Tools           []Tool
	// ThinkingLevel optionally overrides the provider default for this turn.
	// Empty = use provider default. Values: off/minimal/low/medium/high/xhigh.
	ThinkingLevel string
	// PromptCacheKey carries a session-stable namespaced cache identity
	// (see cachekey.go). Ported from qcode's ResponsesOptions.PromptCacheKey.
	// Chat-route adapters deliberately omit it on the wire (frozen policy:
	// implicit prefix caching only), while ChatGPT also uses it to isolate
	// connection-local Responses continuations.
	PromptCacheKey string
}

// Usage is optional token accounting returned by providers.
//
// Every field is optional: nil means unknown (unreported), while a pointer
// to zero is an explicitly reported zero. Ported from qcode/internal/llm
// usage.go. InputTokens is the complete logical input, inclusive of cache
// reads/writes exactly once; cache and reasoning counters are subset
// breakdowns and are never added to totals.
type Usage struct {
	InputTokens         *int `json:"prompt_tokens"`
	OutputTokens        *int `json:"completion_tokens"`
	CacheReadTokens     *int `json:"cache_read_tokens"`
	CacheWriteTokens    *int `json:"cache_write_tokens"`
	UncachedInputTokens *int `json:"uncached_input_tokens"`
	ReasoningTokens     *int `json:"reasoning_tokens"`
}

// IntPtr returns a pointer to n for explicit reported counts in adapters and
// tests. Use nil for unknown/unreported.
func IntPtr(n int) *int { return &n }

// Known accessors avoid dereferencing unknown fields.
func (u *Usage) KnownInput() (int, bool) {
	return knownToken(u, func(v *Usage) *int { return v.InputTokens })
}
func (u *Usage) KnownOutput() (int, bool) {
	return knownToken(u, func(v *Usage) *int { return v.OutputTokens })
}
func (u *Usage) KnownCacheRead() (int, bool) {
	return knownToken(u, func(v *Usage) *int { return v.CacheReadTokens })
}
func (u *Usage) KnownCacheWrite() (int, bool) {
	return knownToken(u, func(v *Usage) *int { return v.CacheWriteTokens })
}
func (u *Usage) KnownUncached() (int, bool) {
	return knownToken(u, func(v *Usage) *int { return v.UncachedInputTokens })
}
func (u *Usage) KnownReasoning() (int, bool) {
	return knownToken(u, func(v *Usage) *int { return v.ReasoningTokens })
}

func knownToken(u *Usage, pick func(*Usage) *int) (int, bool) {
	if u == nil {
		return 0, false
	}
	p := pick(u)
	if p == nil {
		return 0, false
	}
	return *p, true
}

// IsAbsent reports nil/all-unknown usage: no usable fields.
func (u *Usage) IsAbsent() bool {
	if u == nil {
		return true
	}
	return u.InputTokens == nil && u.OutputTokens == nil &&
		u.CacheReadTokens == nil && u.CacheWriteTokens == nil &&
		u.UncachedInputTokens == nil && u.ReasoningTokens == nil
}

// Total returns the known input + output tokens for context occupancy.
// Cache reads/writes and reasoning tokens are subsets of input/output and are
// never added to the total. Unknown fields contribute zero.
func (u *Usage) Total() int {
	if u == nil {
		return 0
	}
	total := 0
	if in, ok := u.KnownInput(); ok {
		total += in
	}
	if out, ok := u.KnownOutput(); ok {
		total += out
	}
	return total
}

// Response is what the provider returns for one turn.
type Response struct {
	Timings    ProviderTimings `json:"-"`
	Message    Message         `json:"message"`
	Usage      *Usage          `json:"usage,omitempty"`
	ResponseID string          `json:"response_id,omitempty"`
}

// ToolResult is one tool execution result fed back to the model.
type ToolResult struct {
	WebPreview   *WebPreview `json:"-"`
	InvalidInput bool        `json:"-"` // Deterministic validation failure before any mutation.
	Snapshot     string      `json:"-"`
	ToolCallID   string      `json:"tool_call_id"`
	Name         string      `json:"name"`
	Content      string      `json:"content"`
	IsError      bool        `json:"is_error,omitempty"`
	Images       []Image     `json:"-"`
}

// ToolArgumentsCallback receives cumulative, possibly incomplete JSON during generation.
// It must never be used to execute a tool.
type ToolArgumentsCallback func(id, name, arguments string)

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

// Compaction records a non-destructive context compaction checkpoint for a
// conversation. Full messages remain intact for UI display and follow-up
// branch anchors; earlier messages are compacted when building model requests.
//   - messages[:SummaryUpTo] are replaced by Summary (Stage 2 fallback).
//   - messages[SummaryUpTo:PruneUpTo] have intermediate tool calls/results and
//     opaque replay blobs removed while keeping user and assistant text (Stage 1).
//   - messages[max(SummaryUpTo, PruneUpTo):] are sent verbatim.
//   - AtCount records the non-system message count when compaction ran so
//     pre-compaction Usage values are not treated as current occupancy.
type Compaction struct {
	SummaryUpTo int    `json:"summary_up_to,omitempty"`
	Summary     string `json:"summary,omitempty"`
	PruneUpTo   int    `json:"prune_up_to,omitempty"`
	AtCount     int    `json:"at_count"`
}

// Clone returns a deep copy of c (or nil when c is nil).
func (c *Compaction) Clone() *Compaction {
	if c == nil {
		return nil
	}
	cp := *c
	return &cp
}

// ContextWindowProvider reports the active model's context capacity in tokens,
// or zero when unknown.
type ContextWindowProvider interface {
	ContextWindow(context.Context, string) (int, error)
}
