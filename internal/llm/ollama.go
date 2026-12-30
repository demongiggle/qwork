// Package llm — native Ollama /api/chat provider.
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
	"time"
)

// Ollama speaks native /api/chat.
type Ollama struct {
	baseURL       string
	apiKey        string
	client        *http.Client
	thinkingLevel string
}

// NewOllama builds the Ollama backend. Empty baseURL selects
// http://127.0.0.1:11434. A trailing /api suffix (for example
// https://ollama.com/api) is normalized so /api/chat and discovery paths
// never double-prefix /api.
func NewOllama(baseURL string) *Ollama {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = DefaultOllamaBaseURL
	}
	baseURL = strings.TrimSuffix(baseURL, "/api")
	return &Ollama{baseURL: baseURL, client: newProviderHTTPClient(10 * time.Minute)}
}

func (p *Ollama) setProviderHeaders(h http.Header) {
	if p.apiKey != "" {
		h.Set("Authorization", "Bearer "+p.apiKey)
	}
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

// Complete implements llm.Provider via POST /api/chat.
//
// Transient overload (HTTP 429/502/503/504, e.g. ollama's 503 "server busy,
// maximum pending requests exceeded") is retried with exponential backoff
// (see retry.go) so a full queue waits instead of killing the chat.
// Permanent errors (400/401/404, 500, connection refused) fail fast.
func (p *Ollama) Complete(ctx context.Context, req Request, onText StreamCallback) (Response, error) {
	messages := make([]map[string]any, 0, len(req.Messages))
	for _, m := range req.Messages {
		item := map[string]any{"role": m.Role, "content": m.Content}
		if m.Role == "tool" && m.Name != "" {
			item["tool_name"] = m.Name
		}
		if len(m.Images) > 0 {
			images := make([]string, 0, len(m.Images))
			for _, image := range m.Images {
				images = append(images, base64.StdEncoding.EncodeToString(image.Data))
			}
			item["images"] = images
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
	streamSVG := false
	for _, t := range req.Tools {
		if t.Name == "generate_svg" && onText != nil && req.OnToolArguments != nil && len(messages) > 0 && messages[0]["role"] == "system" {
			messages[0]["content"] = req.Messages[0].Content + ollamaSVGInstruction
			streamSVG = true
			continue
		}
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
	// Cache policy: Ollama /api/chat has no prompt-cache surface (matches
	// qcode). Never send prompt_cache_key/cache_control/breakpoint fields.
	body := map[string]any{"model": req.Model, "messages": messages, "stream": onText != nil}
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
	var lastErr error
	for attempt := 1; attempt <= retryMaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return Response{}, err
		}
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/api/chat", bytes.NewReader(payload))
		if err != nil {
			return Response{}, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		p.setProviderHeaders(httpReq.Header)
		resp, err := p.client.Do(httpReq)
		if err != nil {
			lastErr = fmt.Errorf("ollama: %w (is ollama running at %s?)", err, p.baseURL)
			if isRetryableNetError(err) && attempt < retryMaxAttempts {
				if sleepCtx(ctx, retryDelay(attempt, 0)) != nil {
					return Response{}, ctx.Err()
				}
				continue
			}
			return Response{}, lastErr
		}
		retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"))
		status, code := resp.Status, resp.StatusCode
		if code < 200 || code >= 300 {
			data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			lastErr = fmt.Errorf("ollama: provider returned %s: %s", status, strings.TrimSpace(string(data)))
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
		// Some gateways return a single application/json reply even when asked to stream.
		allowSingle := onText == nil || strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json")
		emit := onText
		var svg ollamaSVGStream
		if streamSVG {
			svg = ollamaSVGStream{text: onText, observe: req.OnToolArguments}
			emit = svg.write
		}
		result, busy, err := readOllamaResponse(resp.Body, emit, allowSingle, req.OnThinking)
		if streamSVG && err == nil && busy == "" {
			svg.finish(&result.Message)
		}
		resp.Body.Close()
		if busy != "" {
			lastErr = fmt.Errorf("ollama: %s", busy)
			if attempt < retryMaxAttempts {
				if sleepCtx(ctx, retryDelay(attempt, 0)) != nil {
					return Response{}, ctx.Err()
				}
				continue
			}
			if attempt > 1 {
				return Response{}, fmt.Errorf("%w (after %d attempts)", lastErr, attempt)
			}
			return Response{}, lastErr
		}
		return result, err
	}
	return Response{}, lastErr
}

// ProviderTimings holds optional Ollama durations in nanoseconds.
type ProviderTimings struct {
	Load       *time.Duration `json:"load_duration"`
	Prompt     *time.Duration `json:"prompt_eval_duration"`
	Generation *time.Duration `json:"eval_duration"`
}

func (t ProviderTimings) String() string {
	var out strings.Builder
	if t.Load != nil {
		fmt.Fprintf(&out, " load=%s", *t.Load)
	}
	if t.Prompt != nil {
		fmt.Fprintf(&out, " prompt_eval=%s", *t.Prompt)
	}
	if t.Generation != nil {
		fmt.Fprintf(&out, " generation=%s", *t.Generation)
	}
	return out.String()
}

// A busy error before any output is safe for Complete to retry.
func readOllamaResponse(r io.Reader, onText StreamCallback, allowSingle bool, onThinking func()) (Response, string, error) {
	decoder := json.NewDecoder(r)
	var text strings.Builder
	out := Message{Role: "assistant"}
	for {
		var wire struct {
			ProviderTimings
			Done    *bool `json:"done"`
			Message struct {
				Role      string `json:"role"`
				Content   string `json:"content"`
				Thinking  string `json:"thinking"`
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
		if err := decoder.Decode(&wire); err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return Response{}, "", fmt.Errorf("decode ollama response: %w", err)
		}
		if wire.Error != "" {
			if text.Len() == 0 && isRetryableWireError(wire.Error) {
				return Response{}, wire.Error, nil
			}
			return Response{}, "", fmt.Errorf("ollama: %s", wire.Error)
		}
		if wire.Message.Role != "" {
			out.Role = wire.Message.Role
		}
		if wire.Message.Thinking != "" && onThinking != nil && text.Len() == 0 {
			onThinking()
			onThinking = nil
		}
		if delta := wire.Message.Content; delta != "" {
			text.WriteString(delta)
			if onText != nil {
				onText(delta)
			}
		}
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
		done := allowSingle
		if wire.Done != nil {
			done = *wire.Done
		}
		if !done {
			continue
		}
		out.Content = text.String()
		var usage *Usage
		if wire.PromptEvalCount != nil || wire.EvalCount != nil {
			usage = NormalizeUsage(&Usage{
				InputTokens:  wire.PromptEvalCount,
				OutputTokens: wire.EvalCount,
			})
		}
		return Response{Message: out, Usage: usage, Timings: wire.ProviderTimings}, "", nil
	}
}
