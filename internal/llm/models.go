package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ModelLister is implemented by connections with a remote model catalog.
type ModelLister interface {
	ListModels(context.Context) ([]string, error)
}

func (p *OpenAICompatible) ListModels(ctx context.Context) ([]string, error) {
	return p.fetchModels(ctx)
}

func (p *OpenAICompatible) fetchModels(ctx context.Context) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/models", nil)
	if err != nil {
		return nil, err
	}
	p.setProviderHeaders(req.Header)
	var catalog struct {
		Data []struct {
			ID                  string          `json:"id"`
			LoadedContextLength int             `json:"loaded_context_length"`
			ContextWindow       int             `json:"context_window"`
			ContextLength       int             `json:"context_length"`
			MaxContextLength    int             `json:"max_context_length"`
			MaxModelLen         int             `json:"max_model_len"`
			InputTokenLimit     int             `json:"inputTokenLimit"`
			Limit               json.RawMessage `json:"limit"`
			TopProvider         json.RawMessage `json:"top_provider"`
			Meta                json.RawMessage `json:"meta"`
		} `json:"data"`
	}
	if err := readModelCatalog(p.client, req, &catalog); err != nil {
		return nil, err
	}
	if catalog.Data == nil {
		return nil, fmt.Errorf("provider response is missing the data list")
	}
	var ids []string
	windows := make(map[string]int)
	for _, item := range catalog.Data {
		ids = append(ids, item.ID)
		if item.ID == "" {
			continue
		}
		limit := extractOpenAIModelContext(
			item.LoadedContextLength,
			item.ContextWindow,
			item.Limit,
			item.ContextLength,
			item.MaxContextLength,
			item.MaxModelLen,
			item.TopProvider,
			item.InputTokenLimit,
			item.Meta,
		)
		if limit > 0 {
			windows[item.ID] = limit
		}
	}
	p.contextWindows.Store(&windows)
	p.catalogMu.Lock()
	p.catalogExpires = time.Now().Add(time.Hour)
	p.catalogMu.Unlock()
	return ids, nil
}

func extractOpenAIModelContext(loaded, window int, rawLimit json.RawMessage, length, maxCtx, maxModelLen int, rawTopProvider json.RawMessage, inputTokenLimit int, rawMeta json.RawMessage) int {
	if loaded > 0 {
		return loaded
	}
	if window > 0 {
		return window
	}
	if len(rawLimit) > 0 {
		var lim struct {
			Context int `json:"context"`
		}
		if json.Unmarshal(rawLimit, &lim) == nil && lim.Context > 0 {
			return lim.Context
		}
	}
	if length > 0 {
		return length
	}
	if maxCtx > 0 {
		return maxCtx
	}
	if maxModelLen > 0 {
		return maxModelLen
	}
	if len(rawTopProvider) > 0 {
		var top struct {
			ContextLength int `json:"context_length"`
		}
		if json.Unmarshal(rawTopProvider, &top) == nil && top.ContextLength > 0 {
			return top.ContextLength
		}
	}
	if inputTokenLimit > 0 {
		return inputTokenLimit
	}
	if len(rawMeta) > 0 {
		var meta struct {
			NCtxTrain int `json:"n_ctx_train"`
		}
		if json.Unmarshal(rawMeta, &meta) == nil && meta.NCtxTrain > 0 {
			return meta.NCtxTrain
		}
	}
	return 0
}

func (p *OpenCodeGo) ListModels(ctx context.Context) ([]string, error) {
	return p.inner.ListModels(ctx)
}

func (p *Ollama) ListModels(ctx context.Context) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/api/tags", nil)
	if err != nil {
		return nil, err
	}
	p.setProviderHeaders(req.Header)
	var catalog struct {
		Models []struct {
			Name  string `json:"name"`
			Model string `json:"model"`
		} `json:"models"`
	}
	if err := readModelCatalog(p.client, req, &catalog); err != nil {
		return nil, err
	}
	if catalog.Models == nil {
		return nil, fmt.Errorf("provider response is missing the models list")
	}
	var ids []string
	for _, item := range catalog.Models {
		id := item.Name
		if strings.TrimSpace(id) == "" {
			id = item.Model
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func readModelCatalog(client *http.Client, req *http.Request, catalog any) error {
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("model list returned HTTP %d", resp.StatusCode)
	}
	const limit = 8 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return err
	}
	if len(data) > limit {
		return fmt.Errorf("provider model list exceeds %d bytes", limit)
	}
	return json.Unmarshal(data, catalog)
}
