// Package llm - provider factory for qwork.
//
// Names mirror qcode/internal/llm registry kinds: "openai", "ollama" and
// "opencode-go". "echo" stays for offline smoke tests.
package llm

import (
	"fmt"
	"strings"
)

// Defaults when config omits model/base_url.
const (
	DefaultOpenAIBaseURL = "https://api.openai.com/v1"
	DefaultOpenAIModel   = "gpt-5-mini"
	DefaultOllamaBaseURL = "http://127.0.0.1:11434"
	DefaultOllamaModel   = "llama3.1"
)

// NewProvider builds a Provider by name.
// Empty baseURL selects the backend default; empty model selects the
// backend default model. apiKey is required for openai and opencode-go.
func NewProvider(name, model, apiKey, baseURL string) (Provider, string, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "echo":
		if strings.TrimSpace(model) == "" || strings.TrimSpace(model) == "echo" {
			model = "echo"
		}
		return EchoProvider{}, model, nil
	case "openai":
		if strings.TrimSpace(model) == "" {
			model = DefaultOpenAIModel
		}
		if strings.TrimSpace(apiKey) == "" {
			return nil, "", fmt.Errorf("provider openai needs an api key: [REDACTED] [provider] api_key in qwork.toml or OPENAI_API_KEY env")
		}
		return NewOpenAI(baseURL, apiKey), model, nil
	case "ollama":
		if strings.TrimSpace(model) == "" {
			model = DefaultOllamaModel
		}
		return NewOllama(baseURL), model, nil
	case "opencode-go", "opencode_go", "opencode":
		if strings.TrimSpace(model) == "" {
			model = DefaultOpenCodeGoModel
		}
		if strings.TrimSpace(apiKey) == "" {
			return nil, "", fmt.Errorf("provider opencode-go needs an api key: [REDACTED] [provider] api_key in qwork.toml or OPENCODE_API_KEY / QWORK_API_KEY env")
		}
		p, err := NewOpenCodeGo(baseURL, apiKey)
		if err != nil {
			return nil, "", err
		}
		return p, model, nil
	default:
		return nil, "", fmt.Errorf("unknown provider %q: want one of echo/openai/ollama/opencode-go", name)
	}
}
