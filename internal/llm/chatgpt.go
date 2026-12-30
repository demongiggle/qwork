package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DemonGiggle/qwork/internal/chatgptoauth"
)

const chatGPTBaseURL = "https://api.openai.com/v1"

// splitChatGPTMessages lifts system messages into durable instructions text,
// sent as the leading developer message in input. The SIWC Responses route
// rejects system roles inside input, so they must not be sent there.
func splitChatGPTMessages(messages []Message) (string, []Message) {
	var systems []string
	rest := make([]Message, 0, len(messages))
	for _, m := range messages {
		if m.Role == "system" {
			if strings.TrimSpace(m.Content) != "" {
				systems = append(systems, m.Content)
			}
			continue
		}
		rest = append(rest, m)
	}
	return strings.Join(systems, "\n\n"), rest
}

func gptModelAtLeast(model string, wantMajor, wantMinor uint64) bool {
	version, ok := strings.CutPrefix(strings.ToLower(strings.TrimSpace(model)), "gpt-")
	if !ok {
		return false
	}
	version, _, _ = strings.Cut(version, "-")
	majorText, minorText, hasMinor := strings.Cut(version, ".")
	major, err := strconv.ParseUint(majorText, 10, 32)
	if err != nil {
		return false
	}
	minor := uint64(0)
	if hasMinor {
		minor, err = strconv.ParseUint(minorText, 10, 32)
		if err != nil {
			return false
		}
	}
	return major > wantMajor || (major == wantMajor && minor >= wantMinor)
}

// GPT-5.6+, OpenAI handles cache routing automatically and recommends omitting
// prompt_cache_key unless separate per-customer accounting is needed; rotating
// a per-session key across sessions prevents cross-session prefix reuse.
func usesAutomaticCacheRouting(model string) bool {
	return gptModelAtLeast(model, 5, 6)
}

// isResponsesCacheFieldRejection reports whether a non-2xx Responses body is a
// cache-control rejection (for example, "prompt_cache_key is not supported
// on this model"). A 400 means the request was rejected before execution,
// so retrying once without any prompt_cache_* fields is safe and cannot
// double-bill.
func isResponsesCacheFieldRejection(statusCode int, body string) bool {
	if statusCode != http.StatusBadRequest {
		return false
	}
	lower := strings.ToLower(body)
	if strings.Contains(lower, "prompt_cache") || strings.Contains(lower, "comparison_response") {
		return true
	}
	// Generic historical shape used in fixtures (no param name).
	if strings.Contains(lower, "cache") && (strings.Contains(lower, "unsupported") || strings.Contains(lower, "not supported") || strings.Contains(lower, "invalid_parameter")) {
		return true
	}
	return false
}

// chatGPTStatusError preserves the HTTP status for retry decisions while
// keeping the user-facing "provider returned ..." message unchanged.
type chatGPTStatusError struct {
	statusCode int
	status     string
	body       string
	retryAfter string
}

const DefaultChatGPTModel = "gpt-5.6-codex"

type chatGPTProvider struct {
	client         *http.Client
	ws             *chatGPTWSTransport
	thinking       string
	path           string
	efforts        atomic.Pointer[map[string][]string]
	contextWindows atomic.Pointer[map[string]int]
	catalogFetchMu sync.Mutex
	catalogMu      sync.Mutex
	catalogExpires time.Time
}

func newChatGPT(level string) *chatGPTProvider {
	client := newProviderHTTPClient(2 * time.Minute)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &chatGPTProvider{client: client, ws: newChatGPTWSTransport(chatGPTBaseURL, nil), thinking: level}
}
func (p *chatGPTProvider) Name() string { return "chatgpt" }
func (p *chatGPTProvider) Close() error { return p.ws.Close() }
func (e *chatGPTStatusError) Error() string {
	return fmt.Sprintf("ChatGPT returned HTTP %d", e.statusCode)
}

func (p *chatGPTProvider) authorized(ctx context.Context, send func(chatgptoauth.Tokens) error) error {
	creds, err := chatgptoauth.GetValidTokens(ctx, p.client, p.path)
	if err != nil {
		return err
	}
	if !creds.HasPlanScope() {
		return errors.New("ChatGPT plan access required. Run qwork login chatgpt")
	}
	err = send(creds)
	var status *chatGPTStatusError
	if !errors.As(err, &status) || status.statusCode != 401 {
		return err
	}
	creds, err = chatgptoauth.RefreshAndSaveWithStale(ctx, p.client, p.path, creds.AccessToken)
	if err != nil {
		return err
	}
	return send(creds)
}

func (p *chatGPTProvider) request(ctx context.Context, token, method, path string, payload []byte) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, method, chatGPTBaseURL+path, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode/100 != 2 {
		defer res.Body.Close()
		data, _ := io.ReadAll(io.LimitReader(res.Body, 65536))
		return nil, &chatGPTStatusError{statusCode: res.StatusCode, body: string(data)}
	}
	return res.Body, nil
}

// ThinkingLevels returns the immutable snapshot from the latest successful lookup.
func (p *chatGPTProvider) ThinkingLevels() map[string][]string {
	if levels := p.efforts.Load(); levels != nil {
		return *levels
	}
	return nil
}

func (p *chatGPTProvider) ListModels(ctx context.Context) ([]string, error) {
	levels := make(map[string][]string)
	windows := make(map[string]int)
	var ids []string
	err := p.authorized(ctx, func(creds chatgptoauth.Tokens) error {
		r, err := p.request(ctx, creds.AccessToken, "GET", "/models", nil)
		if err != nil {
			return err
		}
		defer r.Close()
		type model struct {
			ID, Slug, Visibility string
			ContextWindow        int                       `json:"context_window"`
			Levels               []struct{ Effort string } `json:"supported_reasoning_levels"`
		}
		var catalog struct{ Data, Models []model }
		if err = json.NewDecoder(io.LimitReader(r, 4<<20)).Decode(&catalog); err != nil {
			return err
		}
		models := catalog.Models
		if len(models) == 0 {
			models = catalog.Data
		}
		for _, m := range models {
			if m.Visibility != "" && m.Visibility != "list" {
				continue
			}
			id := m.Slug
			if id == "" {
				id = m.ID
			}
			if id != "" {
				ids = append(ids, id)
				if m.ContextWindow > 0 {
					windows[id] = m.ContextWindow
				}
				for _, level := range m.Levels {
					if level.Effort != "" && !slices.Contains(levels[id], level.Effort) {
						levels[id] = append(levels[id], level.Effort)
					}
				}
			}
		}
		if len(ids) == 0 {
			return errors.New("ChatGPT returned no available models")
		}
		return nil
	})
	if err == nil {
		p.efforts.Store(&levels)
		p.contextWindows.Store(&windows)
		p.catalogMu.Lock()
		p.catalogExpires = time.Now().Add(time.Hour)
		p.catalogMu.Unlock()
	}
	return ids, err
}

func (p *chatGPTProvider) Complete(ctx context.Context, input Request, onText StreamCallback) (Response, error) {
	level := strings.TrimSpace(input.ThinkingLevel)
	if level == "" {
		level = strings.TrimSpace(p.thinking)
	}
	instructions, rest := splitChatGPTMessages(input.Messages)
	items := responsesInput(rest)
	if instructions != "" {
		items = append([]any{responsesMessage("developer", instructions, nil)}, items...)
	}
	body := map[string]any{"model": input.Model, "input": items, "store": false, "stream": true, "include": []string{"reasoning.encrypted_content"}}
	// A restored selection or CLI request may precede the first picker lookup.
	// Fall back to the model default if no matching capability is available.
	if level != "" {
		if p.ThinkingLevels() == nil {
			lookup, cancel := context.WithTimeout(ctx, 12*time.Second)
			_, _ = p.ListModels(lookup)
			cancel()
		}
		if slices.Contains(p.ThinkingLevels()[input.Model], level) {
			body["reasoning"] = map[string]string{"effort": level}
		}
	}
	if input.PromptCacheKey != "" && !usesAutomaticCacheRouting(input.Model) {
		body["prompt_cache_key"] = input.PromptCacheKey
	}
	var tools []map[string]any
	for _, tool := range input.Tools {
		tools = append(tools, map[string]any{"type": "function", "name": tool.Name, "description": tool.Description, "parameters": tool.Parameters, "strict": false})
	}
	if len(tools) > 0 {
		body["tools"] = tools
	}
	var result Response
	err := p.authorized(ctx, func(creds chatgptoauth.Tokens) error {
		var sendErr error
		result, sendErr = p.send(ctx, creds, body, input.PromptCacheKey, onText, input.OnToolArguments)
		var status *chatGPTStatusError
		if body["prompt_cache_key"] != nil && errors.As(sendErr, &status) && isResponsesCacheFieldRejection(status.statusCode, status.body) {
			delete(body, "prompt_cache_key")
			result, sendErr = p.send(ctx, creds, body, input.PromptCacheKey, onText, input.OnToolArguments)
		}
		return sendErr
	})
	return result, err
}

func (p *chatGPTProvider) send(ctx context.Context, creds chatgptoauth.Tokens, body map[string]any, key string, onText StreamCallback, onArgs ToolArgumentsCallback) (Response, error) {
	if p.ws != nil {
		resp, err := p.ws.complete(ctx, creds, body, key, onText, onArgs)
		if !errors.Is(err, errWSUnavailable) {
			return resp, err
		}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return Response{}, err
	}
	r, err := p.request(ctx, creds.AccessToken, "POST", "/responses", payload)
	if err != nil {
		return Response{}, err
	}
	defer r.Close()
	return parseResponsesStream(r, onText, onArgs)
}
