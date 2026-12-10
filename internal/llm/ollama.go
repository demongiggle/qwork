// Package llm — native Ollama provider ported from
// qcode/internal/llm/ollama.go (completeOllama, stream:false variant).
//
// qcode streams NDJSON from /api/chat; qwork asks for a single JSON
// object (stream:false) to keep the loop small. Tool shape mirrors
// qcode: {"type":"function","function":tool} and assistant tool_calls
// as {"function":{"name":...,"arguments":{...}}}.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Ollama speaks native /api/chat.
type Ollama struct {
	baseURL       string
	client        *http.Client
	thinkingLevel string
}

// NewOllama builds the Ollama backend. Empty baseURL selects
// http://127.0.0.1:11434.
func NewOllama(baseURL string) *Ollama {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = "http://127.0.0.1:11434"
	}
	return &Ollama{baseURL: baseURL, client: &http.Client{Timeout: 180 * time.Second}}
}

func (p *Ollama) Name() string { return "ollama" }
func (p *Ollama) Kind() string { return "ollama" }

// SetThinkingLevel sets the provider-default think level.
// Empty = provider default (omit); off = think:false;
// low/medium/high (+ minimal->low, xhigh->high) send think:<level>.
func (p *Ollama) SetThinkingLevel(level string) error {
	n, err := NormalizeThinkingLevel(level)
	if err != nil {
		return err
	}
	p.thinkingLevel = n
	return nil
}

// ThinkingLevel returns the provider-default thinking level ("" = default).
func (p *Ollama) ThinkingLevel() string { return p.thinkingLevel }

// Complete implements llm.Provider via POST /api/chat, stream:false.
func (p *Ollama) Complete(ctx context.Context, req Request, onText StreamCallback) (Response, error) {
	messages := make([]map[string]any, 0, len(req.Messages))
	for _, m := range req.Messages {
		item := map[string]any{"role": m.Role, "content": m.Content}
		if m.Role == "tool" && m.Name != "" {
			item["tool_name"] = m.Name
		}
		if len(m.ToolCalls) > 0 {
			calls := make([]map[string]any, 0, len(m.ToolCalls))
			for _, tc := range m.ToolCalls {
				var args any = map[string]any{}
				if len(bytes.TrimSpace(tc.Arguments)) > 0 {
					_ = json.Unmarshal(tc.Arguments, &args)
				}
				calls = append(calls, map[string]any{
					"function": map[string]any{"name": tc.Name, "arguments": args},
				})
			}
			item["tool_calls"] = calls
		}
		messages = append(messages, item)
	}
	tools := make([]map[string]any, 0, len(req.Tools))
	for _, t := range req.Tools {
		params := t.Parameters
		if params == nil {
			params = map[string]any{"type": "object"}
		}
		tools = append(tools, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name": t.Name, "description": t.Description, "parameters": params,
			},
		})
	}
	body := map[string]any{"model": req.Model, "messages": messages, "stream": false}
	if len(tools) > 0 {
		body["tools"] = tools
	}
	// Thinking level: per-request overrides provider default.
	if lvl, err := EffectiveThinkingLevel(req.ThinkingLevel, p.thinkingLevel); err != nil {
		return Response{}, err
	} else if thinkVal, ok := OllamaThinkValue(lvl); ok {
		body["think"] = thinkVal
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return Response{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/api/chat", bytes.NewReader(payload))
	if err != nil {
		return Response{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return Response{}, fmt.Errorf("ollama: %w (is ollama running at %s?)", err, p.baseURL)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return Response{}, fmt.Errorf("ollama: provider returned %s: %s", resp.Status, strings.TrimSpace(string(data)))
	}
	var wire struct {
		Message struct {
			Role      string `json:"role"`
			Content   string `json:"content"`
			ToolCalls []struct {
				Function struct {
					Name      string          `json:"name"`
					Arguments json.RawMessage `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
		PromptEvalCount *int   `json:"prompt_eval_count"`
		EvalCount       *int   `json:"eval_count"`
		Error           string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&wire); err != nil {
		return Response{}, fmt.Errorf("decode ollama response: %w", err)
	}
	if wire.Error != "" {
		return Response{}, fmt.Errorf("ollama: %s", wire.Error)
	}
	out := Message{Role: "assistant"}
	if wire.Message.Role != "" {
		out.Role = wire.Message.Role
	}
	out.Content = wire.Message.Content
	for _, tc := range wire.Message.ToolCalls {
		args := tc.Function.Arguments
		if len(bytes.TrimSpace(args)) == 0 {
			args = json.RawMessage(`{}`)
		} else if strings.HasPrefix(strings.TrimSpace(string(args)), `"`) {
			// Some models return arguments as a JSON-encoded string.
			var s string
			if err := json.Unmarshal(args, &s); err == nil {
				if strings.TrimSpace(s) == "" {
					args = json.RawMessage(`{}`)
				} else {
					var v any
					if err := json.Unmarshal([]byte(s), &v); err == nil {
						args = json.RawMessage(s)
					} else {
						args = json.RawMessage(`{}`)
					}
				}
			}
		}
		out.ToolCalls = append(out.ToolCalls, ToolCall{Name: tc.Function.Name, Arguments: args})
	}
	var usage *Usage
	if wire.PromptEvalCount != nil || wire.EvalCount != nil {
		usage = &Usage{}
		if wire.PromptEvalCount != nil {
			usage.InputTokens = *wire.PromptEvalCount
		}
		if wire.EvalCount != nil {
			usage.OutputTokens = *wire.EvalCount
		}
	}
	if onText != nil && out.Content != "" {
		onText(out.Content)
	}
	return Response{Message: out, Usage: usage}, nil
}
