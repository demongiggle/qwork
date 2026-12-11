package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// ModelLister is implemented by connections with a remote model catalog.
type ModelLister interface {
	ListModels(context.Context) ([]string, error)
}

func (p *OpenAICompatible) ListModels(ctx context.Context) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/models", nil)
	if err != nil {
		return nil, err
	}
	p.setProviderHeaders(req.Header)
	var catalog struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := readModelCatalog(p.client, req, &catalog); err != nil {
		return nil, err
	}
	if catalog.Data == nil {
		return nil, fmt.Errorf("provider response is missing the data list")
	}
	var ids []string
	for _, item := range catalog.Data {
		ids = append(ids, item.ID)
	}
	return ids, nil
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
