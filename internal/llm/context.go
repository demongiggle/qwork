package llm

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
)

// Context limits ported from qcode/internal/llm/context_windows.json.
// Exact IDs only: unknown models must not inherit a possibly incorrect limit.
//
//go:embed context_windows.json
var contextCatalogJSON []byte

var (
	contextCatalogOnce sync.Once
	contextCatalogMap  map[string]map[string]int
	contextCatalogErr  error
)

func loadContextCatalog() (map[string]map[string]int, error) {
	contextCatalogOnce.Do(func() {
		contextCatalogErr = json.Unmarshal(contextCatalogJSON, &contextCatalogMap)
	})
	return contextCatalogMap, contextCatalogErr
}

var (
	_ ContextWindowProvider = (*OpenAICompatible)(nil)
	_ ContextWindowProvider = (*OpenCodeGo)(nil)
	_ ContextWindowProvider = (*chatGPTProvider)(nil)
	_ ContextWindowProvider = (*Ollama)(nil)
)

// ContextWindow reports the model's context capacity for OpenAI and
// OpenAI-compatible providers. Live catalog metadata wins when available;
// bundled limits apply only to official OpenAI and OpenCode Go endpoints.
func (p *OpenAICompatible) ContextWindow(_ context.Context, model string) (int, error) {
	if windows := p.contextWindows.Load(); windows != nil {
		if limit := (*windows)[model]; limit > 0 {
			return limit, nil
		}
	}
	// A custom endpoint may impose different limits even for familiar model IDs.
	switch p.kind {
	case "openai":
		if p.baseURL != DefaultOpenAIBaseURL {
			return 0, nil
		}
	case "opencode-go":
		if !IsOfficialOpenCodeGoEndpoint(p.baseURL) {
			return 0, nil
		}
	default:
		return 0, nil
	}
	catalog, err := loadContextCatalog()
	if err != nil {
		return 0, err
	}
	return catalog[p.kind][model], nil
}

// ContextWindow delegates to the underlying OpenAICompatible client.
func (p *OpenCodeGo) ContextWindow(ctx context.Context, model string) (int, error) {
	return p.inner.ContextWindow(ctx, model)
}

// ContextWindow prefers live account limits from /models and then bundled
// ChatGPT/OpenAI limits, matching qcode's ChatGPT context discovery.
func (p *chatGPTProvider) ContextWindow(_ context.Context, model string) (int, error) {
	if windows := p.contextWindows.Load(); windows != nil {
		if limit := (*windows)[model]; limit > 0 {
			return limit, nil
		}
	}
	catalog, err := loadContextCatalog()
	if err != nil {
		return 0, err
	}
	if limit := catalog["chatgpt"][model]; limit > 0 {
		return limit, nil
	}
	if limit := catalog["openai"][model]; limit > 0 {
		return limit, nil
	}
	// Spark snapshots are lightweight chat variants (128k), regardless of base.
	if strings.Contains(strings.ToLower(model), "spark") {
		return 128000, nil
	}
	base := model
	for _, suffix := range []string{"-codex-spark", "-codex", "-spark"} {
		if strings.HasSuffix(base, suffix) {
			base = strings.TrimSuffix(base, suffix)
			break
		}
	}
	if base != model {
		if limit := catalog["chatgpt"][base]; limit > 0 {
			return limit, nil
		}
		if limit := catalog["openai"][base]; limit > 0 {
			return limit, nil
		}
	}
	// Future Codex slugs without a catalog entry report a conservative estimate.
	if strings.Contains(strings.ToLower(model), "codex") {
		return 400000, nil
	}
	return 0, nil
}

// ContextWindow discovers the active Ollama model's context window:
//  1. /api/ps (allocated runtime window when loaded)
//  2. /api/show (native maximum from model_info.*.context_length)
//  3. /api/tags (details.context_length)
func (p *Ollama) ContextWindow(ctx context.Context, model string) (int, error) {
	psLimit, psErr := p.ollamaContextFromPS(ctx, model)
	if psErr == nil && psLimit > 0 {
		return psLimit, nil
	}
	if showLimit, showErr := p.ollamaContextFromShow(ctx, model); showErr == nil && showLimit > 0 {
		return showLimit, nil
	}
	if tagsLimit, tagsErr := p.ollamaContextFromTags(ctx, model); tagsErr == nil && tagsLimit > 0 {
		return tagsLimit, nil
	}
	if psErr != nil {
		return 0, psErr
	}
	return 0, nil
}

func ollamaNormalizeModel(s string) string {
	if !strings.Contains(s, ":") {
		return s + ":latest"
	}
	return s
}

func (p *Ollama) ollamaContextFromPS(ctx context.Context, model string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/api/ps", nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/json")
	p.setProviderHeaders(req.Header)
	resp, err := p.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, fmt.Errorf("context discovery: %s", resp.Status)
	}
	var payload struct {
		Models []struct {
			Name          string `json:"name"`
			Model         string `json:"model"`
			ContextLength int    `json:"context_length"`
		} `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&payload); err != nil {
		return 0, err
	}
	want := ollamaNormalizeModel(model)
	for _, item := range payload.Models {
		if ollamaNormalizeModel(item.Name) == want || ollamaNormalizeModel(item.Model) == want {
			return item.ContextLength, nil
		}
	}
	return 0, nil
}

func (p *Ollama) ollamaContextFromShow(ctx context.Context, model string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	body, err := json.Marshal(map[string]string{"model": model})
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/api/show", bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	p.setProviderHeaders(req.Header)
	resp, err := p.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, fmt.Errorf("context discovery: %s", resp.Status)
	}
	var result struct {
		ModelInfo map[string]any `json:"model_info"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&result); err != nil {
		return 0, err
	}
	best := 0
	for key, value := range result.ModelInfo {
		if !strings.HasSuffix(key, "context_length") {
			continue
		}
		switch v := value.(type) {
		case float64:
			if int(v) > best {
				best = int(v)
			}
		case int:
			if v > best {
				best = v
			}
		case int64:
			if int(v) > best {
				best = int(v)
			}
		case json.Number:
			if n, err := v.Int64(); err == nil && int(n) > best {
				best = int(n)
			}
		}
	}
	return best, nil
}

func (p *Ollama) ollamaContextFromTags(ctx context.Context, model string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/api/tags", nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/json")
	p.setProviderHeaders(req.Header)
	resp, err := p.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, fmt.Errorf("context discovery: %s", resp.Status)
	}
	var payload struct {
		Models []struct {
			Name    string `json:"name"`
			Model   string `json:"model"`
			Details struct {
				ContextLength int `json:"context_length"`
			} `json:"details"`
		} `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&payload); err != nil {
		return 0, err
	}
	want := ollamaNormalizeModel(model)
	for _, item := range payload.Models {
		if ollamaNormalizeModel(item.Name) == want || ollamaNormalizeModel(item.Model) == want {
			return item.Details.ContextLength, nil
		}
	}
	return 0, nil
}
