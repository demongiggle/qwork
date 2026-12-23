// Package llm - provider factory for qwork.
//
// Names mirror qcode/internal/llm registry kinds: "openai", "chatgpt", "ollama" and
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
// Thinking level defaults to "" (provider default); use NewProviderWithThinking for more.
func NewProvider(name, model, apiKey, baseURL string) (Provider, string, error) {
	return NewProviderWithThinking(name, model, apiKey, baseURL, "")
}

// NewProviderWithThinking builds a Provider by name with an explicit
// thinking_level default ("" = provider default, off/minimal/low/medium/high/xhigh).
// Echo ignores thinking_level (no reasoning to tune) but still validates it.
func NewProviderWithThinking(name, model, apiKey, baseURL, thinkingLevel string) (Provider, string, error) {
	if _, err := NormalizeThinkingLevel(thinkingLevel); err != nil && !strings.EqualFold(strings.TrimSpace(name), "chatgpt") {
		return nil, "", err
	}
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "echo":
		if strings.TrimSpace(model) == "" || strings.TrimSpace(model) == "echo" {
			model = "echo"
		}
		return EchoProvider{}, model, nil
	case "chatgpt":
		if baseURL != "" || apiKey != "" {
			return nil, "", fmt.Errorf("chatgpt uses a fixed endpoint and qwork login chatgpt")
		}
		if strings.TrimSpace(model) == "" {
			model = DefaultChatGPTModel
		}
		return newChatGPT(thinkingLevel), model, nil
	case "openai":
		if strings.TrimSpace(model) == "" {
			model = DefaultOpenAIModel
		}
		if strings.TrimSpace(apiKey) == "" {
			return nil, "", fmt.Errorf("provider openai needs an api key: [REDACTED] [provider] api_key or api_key_path in qwork.toml or OPENAI_API_KEY env")
		}
		p := NewOpenAI(baseURL, apiKey)
		_ = p.SetThinkingLevel(thinkingLevel)
		return p, model, nil
	case "ollama":
		if strings.TrimSpace(model) == "" {
			model = DefaultOllamaModel
		}
		p := NewOllama(baseURL)
		p.apiKey = strings.TrimSpace(apiKey)
		_ = p.SetThinkingLevel(thinkingLevel)
		return p, model, nil
	case "opencode-go", "opencode_go", "opencode":
		if strings.TrimSpace(model) == "" {
			model = DefaultOpenCodeGoModel
		}
		if strings.TrimSpace(apiKey) == "" {
			return nil, "", fmt.Errorf("provider opencode-go needs an api key: [REDACTED] [provider] api_key or api_key_path in qwork.toml or OPENCODE_API_KEY / QWORK_API_KEY env")
		}
		p, err := NewOpenCodeGo(baseURL, apiKey)
		if err != nil {
			return nil, "", err
		}
		_ = p.SetThinkingLevel(thinkingLevel)
		return p, model, nil
	default:
		return nil, "", fmt.Errorf("unknown provider %q: want one of echo/chatgpt/openai/ollama/opencode-go", name)
	}
}
