package llm

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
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

const (
	modelsDevDefaultURL = "https://models.dev/api.json"
	modelsDevMaxBytes   = 16 << 20
	modelsDevTTL        = 24 * time.Hour
	modelsDevRetryTTL   = 5 * time.Minute
)

// Package hooks for unit tests. Production uses modelsDevDefaultURL and an
// in-memory 24-hour cache (no writes outside the working directory).
var (
	modelsDevURL        = modelsDevDefaultURL
	modelsDevHTTPClient = newProviderHTTPClient(10 * time.Second)
	modelsDevFetchMu    sync.Mutex
	modelsDevMu         sync.RWMutex
	modelsDevWindows    map[string]map[string]int
	modelsDevExpires    time.Time
)

func lookupModelsDevContext(ctx context.Context, provider, model string) int {
	if modelsDevURL == "" || strings.TrimSpace(model) == "" {
		return 0
	}
	if limit := cachedModelsDevWindow(provider, model); limit > 0 {
		return limit
	}
	modelsDevMu.RLock()
	fresh := time.Now().Before(modelsDevExpires)
	modelsDevMu.RUnlock()
	if fresh || ctx.Err() != nil {
		return 0
	}
	modelsDevFetchMu.Lock()
	defer modelsDevFetchMu.Unlock()
	modelsDevMu.RLock()
	fresh = time.Now().Before(modelsDevExpires)
	modelsDevMu.RUnlock()
	if fresh {
		return cachedModelsDevWindow(provider, model)
	}
	if ctx.Err() != nil {
		return 0
	}
	fetched, err := fetchModelsDevWindows(ctx)
	if err != nil {
		if ctx.Err() == nil {
			modelsDevMu.Lock()
			if time.Now().After(modelsDevExpires) {
				modelsDevExpires = time.Now().Add(modelsDevRetryTTL)
			}
			modelsDevMu.Unlock()
		}
		return cachedModelsDevWindow(provider, model)
	}
	modelsDevMu.Lock()
	modelsDevWindows = fetched
	modelsDevExpires = time.Now().Add(modelsDevTTL)
	modelsDevMu.Unlock()
	return lookupProviderWindow(fetched[provider], model, provider == "openai")
}

func cachedModelsDevWindow(provider, model string) int {
	modelsDevMu.RLock()
	defer modelsDevMu.RUnlock()
	if modelsDevWindows == nil {
		return 0
	}
	return lookupProviderWindow(modelsDevWindows[provider], model, provider == "openai")
}

func fetchModelsDevWindows(ctx context.Context) (map[string]map[string]int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsDevURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := modelsDevHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("models.dev returned %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, modelsDevMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > modelsDevMaxBytes {
		return nil, fmt.Errorf("models.dev catalog exceeds %d bytes", modelsDevMaxBytes)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	result := make(map[string]map[string]int, 2)
	for _, provider := range []string{"openai", "opencode-go"} {
		body, ok := raw[provider]
		if !ok {
			continue
		}
		var entry struct {
			Models map[string]struct {
				Limit struct {
					Context int `json:"context"`
				} `json:"limit"`
			} `json:"models"`
		}
		if err := json.Unmarshal(body, &entry); err != nil || len(entry.Models) == 0 {
			continue
		}
		windows := make(map[string]int, len(entry.Models))
		for id, m := range entry.Models {
			if id != "" && m.Limit.Context > 0 {
				windows[id] = m.Limit.Context
			}
		}
		if len(windows) > 0 {
			result[provider] = windows
		}
	}
	return result, nil
}

// stripDatedSnapshot trims a modern OpenAI dated snapshot suffix (-YYYY-MM-DD,
// year >= 2024) so official snapshot IDs like gpt-5-mini-2025-08-07 resolve to
// their base model's context limit without matching legacy 4-digit suffixes.
func stripDatedSnapshot(model string) (string, bool) {
	if len(model) <= 11 || model[len(model)-11] != '-' {
		return "", false
	}
	suffix := model[len(model)-10:]
	if suffix[4] != '-' || suffix[7] != '-' {
		return "", false
	}
	year, errY := strconv.Atoi(suffix[0:4])
	month, errM := strconv.Atoi(suffix[5:7])
	day, errD := strconv.Atoi(suffix[8:10])
	if errY != nil || errM != nil || errD != nil || year < 2024 || month < 1 || month > 12 || day < 1 || day > 31 {
		return "", false
	}
	return model[:len(model)-11], true
}

func lookupProviderWindow(table map[string]int, model string, allowDatedSnapshot bool) int {
	if len(table) == 0 || model == "" {
		return 0
	}
	if limit := table[model]; limit > 0 {
		return limit
	}
	if allowDatedSnapshot {
		if base, ok := stripDatedSnapshot(model); ok {
			if limit := table[base]; limit > 0 {
				return limit
			}
		}
	}
	return 0
}

var (
	_ ContextWindowProvider = (*OpenAICompatible)(nil)
	_ ContextWindowProvider = (*OpenCodeGo)(nil)
	_ ContextWindowProvider = (*chatGPTProvider)(nil)
	_ ContextWindowProvider = (*Ollama)(nil)
)

func (p *OpenAICompatible) ensureCatalog(ctx context.Context) {
	p.catalogMu.Lock()
	fresh := time.Now().Before(p.catalogExpires)
	p.catalogMu.Unlock()
	if fresh || ctx.Err() != nil {
		return
	}
	p.catalogFetchMu.Lock()
	defer p.catalogFetchMu.Unlock()
	p.catalogMu.Lock()
	fresh = time.Now().Before(p.catalogExpires)
	p.catalogMu.Unlock()
	if fresh || ctx.Err() != nil {
		return
	}
	if _, err := p.fetchModels(ctx); err != nil && ctx.Err() == nil {
		p.catalogMu.Lock()
		if time.Now().After(p.catalogExpires) {
			p.catalogExpires = time.Now().Add(time.Minute)
		}
		p.catalogMu.Unlock()
	}
}

// ContextWindow reports the model's context capacity for OpenAI and
// OpenAI-compatible providers. Live catalog metadata wins when available
// (lazily fetched on first lookup for endpoints that expose limits); bundled
// and Models.dev limits apply only to official OpenAI and OpenCode Go endpoints.
func (p *OpenAICompatible) ContextWindow(ctx context.Context, model string) (int, error) {
	if windows := p.contextWindows.Load(); windows != nil {
		if limit := (*windows)[model]; limit > 0 {
			return limit, nil
		}
	}
	// Official OpenAI /v1/models never includes context lengths; skip the
	// redundant round-trip there, while lazily fetching /models for OpenCode Go
	// and custom OpenAI-compatible gateways.
	if !(p.kind == "openai" && p.baseURL == DefaultOpenAIBaseURL) {
		p.ensureCatalog(ctx)
		if windows := p.contextWindows.Load(); windows != nil {
			if limit := (*windows)[model]; limit > 0 {
				return limit, nil
			}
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
	if limit := lookupProviderWindow(catalog[p.kind], model, p.kind == "openai"); limit > 0 {
		return limit, nil
	}
	return lookupModelsDevContext(ctx, p.kind, model), nil
}

// ContextWindow delegates to the underlying OpenAICompatible client.
func (p *OpenCodeGo) ContextWindow(ctx context.Context, model string) (int, error) {
	return p.inner.ContextWindow(ctx, model)
}

func (p *chatGPTProvider) ensureCatalog(ctx context.Context) {
	p.catalogMu.Lock()
	fresh := time.Now().Before(p.catalogExpires)
	p.catalogMu.Unlock()
	if fresh || ctx.Err() != nil {
		return
	}
	p.catalogFetchMu.Lock()
	defer p.catalogFetchMu.Unlock()
	p.catalogMu.Lock()
	fresh = time.Now().Before(p.catalogExpires)
	p.catalogMu.Unlock()
	if fresh || ctx.Err() != nil {
		return
	}
	if _, err := p.ListModels(ctx); err != nil && ctx.Err() == nil {
		p.catalogMu.Lock()
		if time.Now().After(p.catalogExpires) {
			p.catalogExpires = time.Now().Add(time.Minute)
		}
		p.catalogMu.Unlock()
	}
}

// ContextWindow prefers live account limits from /models (lazily fetched when
// signed in) and then bundled ChatGPT/OpenAI limits, matching qcode's ChatGPT
// context discovery.
func (p *chatGPTProvider) ContextWindow(ctx context.Context, model string) (int, error) {
	if windows := p.contextWindows.Load(); windows != nil {
		if limit := (*windows)[model]; limit > 0 {
			return limit, nil
		}
	}
	p.ensureCatalog(ctx)
	if windows := p.contextWindows.Load(); windows != nil {
		if limit := (*windows)[model]; limit > 0 {
			return limit, nil
		}
	}
	catalog, err := loadContextCatalog()
	if err != nil {
		return 0, err
	}
	if limit := lookupProviderWindow(catalog["chatgpt"], model, true); limit > 0 {
		return limit, nil
	}
	if limit := lookupProviderWindow(catalog["openai"], model, true); limit > 0 {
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
		if limit := lookupProviderWindow(catalog["chatgpt"], base, true); limit > 0 {
			return limit, nil
		}
		if limit := lookupProviderWindow(catalog["openai"], base, true); limit > 0 {
			return limit, nil
		}
	}
	if limit := lookupModelsDevContext(ctx, "openai", model); limit > 0 {
		return limit, nil
	}
	if base != model {
		if limit := lookupModelsDevContext(ctx, "openai", base); limit > 0 {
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
//  2. /api/show (native maximum from model_info.*.context_length, context_length, or details.context_length)
//  3. /api/tags (context_length, details.context_length, or model_info.*.context_length)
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

func parsePositiveJSONInt(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	var value int
	if json.Unmarshal(raw, &value) == nil && value > 0 {
		return value
	}
	var f float64
	if json.Unmarshal(raw, &f) == nil && f > 0 {
		return int(f)
	}
	return 0
}

func extractOllamaContextLength(rawContext, rawDetails, rawModelInfo json.RawMessage) int {
	if n := parsePositiveJSONInt(rawContext); n > 0 {
		return n
	}
	if len(rawDetails) > 0 {
		var details struct {
			ContextLength json.RawMessage `json:"context_length"`
		}
		if json.Unmarshal(rawDetails, &details) == nil {
			if n := parsePositiveJSONInt(details.ContextLength); n > 0 {
				return n
			}
		}
	}
	if len(rawModelInfo) > 0 {
		var info map[string]json.RawMessage
		if json.Unmarshal(rawModelInfo, &info) == nil {
			best := 0
			for key, raw := range info {
				if !strings.HasSuffix(key, "context_length") {
					continue
				}
				if n := parsePositiveJSONInt(raw); n > best {
					best = n
				}
			}
			if best > 0 {
				return best
			}
		}
	}
	return 0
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
		ContextLength json.RawMessage `json:"context_length"`
		Details       json.RawMessage `json:"details"`
		ModelInfo     json.RawMessage `json:"model_info"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&result); err != nil {
		return 0, err
	}
	return extractOllamaContextLength(result.ContextLength, result.Details, result.ModelInfo), nil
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
			Name          string          `json:"name"`
			Model         string          `json:"model"`
			ContextLength json.RawMessage `json:"context_length"`
			Details       json.RawMessage `json:"details"`
			ModelInfo     json.RawMessage `json:"model_info"`
		} `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&payload); err != nil {
		return 0, err
	}
	want := ollamaNormalizeModel(model)
	for _, item := range payload.Models {
		if ollamaNormalizeModel(item.Name) == want || ollamaNormalizeModel(item.Model) == want {
			return extractOllamaContextLength(item.ContextLength, item.Details, item.ModelInfo), nil
		}
	}
	return 0, nil
}
