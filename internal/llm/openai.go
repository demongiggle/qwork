// Package llm — OpenAI-compatible chat provider ported from
// qcode/internal/llm/openai.go (chat-completions route only).
//
// qcode speaks Responses for "openai" proper; qwork starts simpler:
// POST {baseURL}/chat/completions with optional SSE streaming. This same wire
// works for OpenAI plus any OpenAI-compatible gateway (vLLM, Ollama
// /v1, self-hosted). Native Ollama /api/chat lives in ollama.go.
//
// Wire shape mirrors qcode's openAITool/openAIMessage/openAIToolCall.
package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// OpenAICompatible is a minimal /chat/completions client.
type OpenAICompatible struct {
	baseURL        string
	apiKey         string
	client         *http.Client
	kind           string
	userAgent      string
	sessionID      string
	thinkingLevel  string
	contextWindows atomic.Pointer[map[string]int]
	catalogFetchMu sync.Mutex
	catalogMu      sync.Mutex
	catalogExpires time.Time
}

// NewOpenAI builds the OpenAI backend. Empty baseURL selects
// https://api.openai.com/v1.
func NewOpenAI(baseURL, apiKey string) *OpenAICompatible {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	return &OpenAICompatible{
		baseURL: baseURL,
		apiKey:  strings.TrimSpace(apiKey),
		client:  newProviderHTTPClient(10 * time.Minute),
		kind:    "openai",
	}
}

// NewOpenAICompatible builds the same client under a custom kind name
// (used by tests / compatible gateways).
func NewOpenAICompatible(kind, baseURL, apiKey string) *OpenAICompatible {
	p := NewOpenAI(baseURL, apiKey)
	if kind != "" {
		p.kind = kind
	}
	return p
}

func (p *OpenAICompatible) Name() string { return p.kind }
func (p *OpenAICompatible) Kind() string { return p.kind }

func (p *OpenAICompatible) setProviderHeaders(h http.Header) {
	if p.apiKey != "" {
		h.Set("Authorization", "Bearer "+p.apiKey)
	}
	if p.userAgent != "" {
		h.Set("User-Agent", p.userAgent)
	}
	if p.sessionID != "" {
		h.Set("x-opencode-session", p.sessionID)
	}
}

// SetThinkingLevel sets the provider-default reasoning effort.
// Empty = provider default (omit); off/minimal/low/medium/high/xhigh.
// Invalid values return an error and leave the previous value unchanged.
func (p *OpenAICompatible) SetThinkingLevel(level string) error {
	n, err := NormalizeThinkingLevel(level)
	if err != nil {
		return err
	}
	p.thinkingLevel = n
	return nil
}

// ThinkingLevel returns the provider-default thinking level ("" = default).
func (p *OpenAICompatible) ThinkingLevel() string { return p.thinkingLevel }

type openAIToolWire struct {
	Type     string `json:"type"`
	Function Tool   `json:"function"`
}

type openAIToolCallWire struct {
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Function struct {
		Name      string `json:"name,omitempty"`
		Arguments string `json:"arguments,omitempty"`
	} `json:"function"`
}

type openAIMessageWire struct {
	Role       string               `json:"role"`
	Content    any                  `json:"content,omitempty"`
	Name       string               `json:"name,omitempty"`
	ToolCallID string               `json:"tool_call_id,omitempty"`
	ToolCalls  []openAIToolCallWire `json:"tool_calls,omitempty"`
}

type openAIResponseMessageWire struct {
	Role      string               `json:"role"`
	Content   string               `json:"content"`
	ToolCalls []openAIToolCallWire `json:"tool_calls"`
}

// Complete implements llm.Provider: one chat turn.
//
// Transient overload (HTTP 429/502/503/504) is retried with exponential
// backoff (see retry.go); permanent errors (400/401/404, 500) fail fast.
// OpenCodeGo delegates here, so it inherits the same behavior.
func (p *OpenAICompatible) Complete(ctx context.Context, req Request, onText StreamCallback) (Response, error) {
	messages := make([]openAIMessageWire, 0, len(req.Messages))
	for _, m := range req.Messages {
		w := openAIMessageWire{
			Role: m.Role, Content: openAIContent(m), Name: m.Name, ToolCallID: m.ToolCallID,
		}
		for _, tc := range m.ToolCalls {
			var item openAIToolCallWire
			item.ID = tc.ID
			item.Type = "function"
			item.Function.Name = tc.Name
			item.Function.Arguments = string(tc.Arguments)
			if item.Function.Arguments == "" {
				item.Function.Arguments = "{}"
			}
			w.ToolCalls = append(w.ToolCalls, item)
		}
		messages = append(messages, w)
	}
	tools := make([]openAIToolWire, 0, len(req.Tools))
	for _, t := range req.Tools {
		params := t.Parameters
		if params == nil {
			params = map[string]any{"type": "object"}
		}
		tools = append(tools, openAIToolWire{Type: "function", Function: Tool{
			Name: t.Name, Description: t.Description, Parameters: params,
		}})
	}
	// Cache policy (ported from qcode frozen policy): this Chat Completions
	// route never sends prompt_cache_key, prompt_cache_options, cache_control,
	// or breakpoint/retention fields, even when Request carries PromptCacheKey.
	// Implicit prefix caching only; the key is carried for a future Responses
	// route and for omission tests.
	//
	// Always stream (qcode pattern): a nil onText only skips fan-out; the
	// transport still streams so usage (incl. cached_tokens) arrives on
	// stream events for CLI/non-streaming callers too.
	body := map[string]any{
		"model":          req.Model,
		"messages":       messages,
		"stream":         true,
		"stream_options": map[string]bool{"include_usage": true},
	}
	if len(tools) > 0 {
		body["tools"] = tools
		body["tool_choice"] = "auto"
	}
	// Thinking level: per-request overrides provider default.
	if lvl, err := EffectiveThinkingLevel(req.ThinkingLevel, p.thinkingLevel); err != nil {
		return Response{}, err
	} else if effort, ok := OpenAIReasoningEffort(lvl); ok {
		body["reasoning_effort"] = effort
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return Response{}, err
	}
	var lastErr error
	for attempt := 1; attempt <= retryMaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return Response{}, err
		}
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/chat/completions", bytes.NewReader(payload))
		if err != nil {
			return Response{}, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		p.setProviderHeaders(httpReq.Header)
		resp, err := p.client.Do(httpReq)
		if err != nil {
			lastErr = err
			if isRetryableNetError(err) && attempt < retryMaxAttempts {
				if sleepCtx(ctx, retryDelay(attempt, 0)) != nil {
					return Response{}, ctx.Err()
				}
				continue
			}
			return Response{}, lastErr
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 && strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
			defer resp.Body.Close()
			return readOpenAIStream(resp.Body, onText, req.OnToolArguments)
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"))
		status, code := resp.Status, resp.StatusCode
		resp.Body.Close()
		if code < 200 || code >= 300 {
			lastErr = fmt.Errorf("%s: provider returned %s: %s", p.kind, status, strings.TrimSpace(string(data)))
			if isRetryableHTTPStatus(code) && attempt < retryMaxAttempts {
				if sleepCtx(ctx, retryDelay(attempt, retryAfter)) != nil {
					return Response{}, ctx.Err()
				}
				continue
			}
			if attempt > 1 {
				return Response{}, fmt.Errorf("%w (after %d attempts)", lastErr, attempt)
			}
			return Response{}, lastErr
		}
		if readErr != nil {
			return Response{}, readErr
		}
		var wire struct {
			Choices []struct {
				Message openAIResponseMessageWire `json:"message"`
			} `json:"choices"`
			Usage json.RawMessage `json:"usage"`
		}
		if err := json.Unmarshal(data, &wire); err != nil {
			return Response{}, fmt.Errorf("decode %s response: %w", p.kind, err)
		}
		if len(wire.Choices) == 0 {
			return Response{}, fmt.Errorf("%s: empty choices", p.kind)
		}
		choice := wire.Choices[0].Message
		out := Message{Role: "assistant"}
		if choice.Role != "" {
			out.Role = choice.Role
		}
		out.Content = choice.Content
		for _, tc := range choice.ToolCalls {
			out.ToolCalls = append(out.ToolCalls, tc.toolCall())
		}
		if onText != nil && out.Content != "" {
			onText(out.Content)
		}
		var usage *Usage
		if len(wire.Usage) != 0 {
			var uw openAIUsageWire
			if err := json.Unmarshal(wire.Usage, &uw); err == nil {
				acc := &Usage{}
				uw.mergeInto(acc)
				usage = NormalizeUsage(acc)
			}
		}
		return Response{Message: out, Usage: usage}, nil
	}
	return Response{}, lastErr
}

// openAIContent emits the multimodal chat-completions content shape when a
// message carries images; plain text messages stay plain strings.
func openAIContent(message Message) any {
	if len(message.Images) == 0 {
		return message.Content
	}
	parts := make([]map[string]any, 0, len(message.Images)+1)
	if message.Content != "" {
		parts = append(parts, map[string]any{"type": "text", "text": message.Content})
	}
	for _, image := range message.Images {
		dataURL := "data:" + image.MediaType + ";base64," + base64.StdEncoding.EncodeToString(image.Data)
		parts = append(parts, map[string]any{
			"type":      "image_url",
			"image_url": map[string]any{"url": dataURL},
		})
	}
	return parts
}

func (tc openAIToolCallWire) toolCall() ToolCall {
	args := json.RawMessage(tc.Function.Arguments)
	if !json.Valid(args) {
		args = json.RawMessage(`{}`)
	}
	return ToolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: args}
}
