package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOpenAIContextWindow(t *testing.T) {
	ctx := context.Background()

	// Official OpenAI uses bundled catalog.
	official := NewOpenAI("", "sk-test")
	if got, err := official.ContextWindow(ctx, "gpt-5-mini"); err != nil || got != 400000 {
		t.Fatalf("official gpt-5-mini = %d, %v; want 400000, nil", got, err)
	}
	if got, err := official.ContextWindow(ctx, "unknown-model-xyz"); err != nil || got != 0 {
		t.Fatalf("official unknown = %d, %v; want 0, nil", got, err)
	}

	// Custom OpenAI-compatible endpoint must NOT inherit bundled OpenAI limits,
	// but SHOULD use live /models metadata if provided.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"id": "gpt-5-mini"},
				{"id": "local-llama", "context_length": 65536},
				{"id": "vllm-model", "max_model_len": 32768},
			},
		})
	}))
	defer srv.Close()

	custom := NewOpenAI(srv.URL, "sk-custom")
	if got, err := custom.ContextWindow(ctx, "gpt-5-mini"); err != nil || got != 0 {
		t.Fatalf("custom gpt-5-mini before list = %d, %v; want 0, nil", got, err)
	}
	if _, err := custom.ListModels(ctx); err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if got, err := custom.ContextWindow(ctx, "gpt-5-mini"); err != nil || got != 0 {
		t.Fatalf("custom gpt-5-mini without metadata = %d, %v; want 0, nil", got, err)
	}
	if got, err := custom.ContextWindow(ctx, "local-llama"); err != nil || got != 65536 {
		t.Fatalf("custom local-llama = %d, %v; want 65536, nil", got, err)
	}
	if got, err := custom.ContextWindow(ctx, "vllm-model"); err != nil || got != 32768 {
		t.Fatalf("custom vllm-model = %d, %v; want 32768, nil", got, err)
	}
}

func TestOpenCodeGoContextWindow(t *testing.T) {
	ctx := context.Background()

	official, err := NewOpenCodeGo("", "oc-test")
	if err != nil {
		t.Fatalf("NewOpenCodeGo: %v", err)
	}
	if got, err := official.ContextWindow(ctx, "kimi-k3"); err != nil || got != 1048576 {
		t.Fatalf("official kimi-k3 = %d, %v; want 1048576, nil", got, err)
	}

	custom, err := NewOpenCodeGo("http://127.0.0.1:9999/v1", "oc-test")
	if err != nil {
		t.Fatalf("NewOpenCodeGo custom: %v", err)
	}
	if got, err := custom.ContextWindow(ctx, "kimi-k3"); err != nil || got != 0 {
		t.Fatalf("custom kimi-k3 = %d, %v; want 0, nil", got, err)
	}
}

func TestChatGPTContextWindow(t *testing.T) {
	ctx := context.Background()
	p := newChatGPT("")

	// Bundled ChatGPT entry.
	if got, err := p.ContextWindow(ctx, "gpt-5.6-codex"); err != nil || got != 1050000 {
		t.Fatalf("bundled gpt-5.6-codex = %d, %v; want 1050000, nil", got, err)
	}
	// Spark fallback.
	if got, err := p.ContextWindow(ctx, "gpt-9.9-codex-spark"); err != nil || got != 128000 {
		t.Fatalf("spark fallback = %d, %v; want 128000, nil", got, err)
	}
	// Base model fallback for new -codex slug.
	if got, err := p.ContextWindow(ctx, "gpt-6-luna-codex"); err != nil || got != 1050000 {
		t.Fatalf("codex base fallback = %d, %v; want 1050000, nil", got, err)
	}
	// Unlisted codex conservative fallback.
	if got, err := p.ContextWindow(ctx, "gpt-9.9-codex"); err != nil || got != 400000 {
		t.Fatalf("codex conservative fallback = %d, %v; want 400000, nil", got, err)
	}
	// Unknown non-codex model.
	if got, err := p.ContextWindow(ctx, "mystery-model"); err != nil || got != 0 {
		t.Fatalf("unknown model = %d, %v; want 0, nil", got, err)
	}
	// Live account catalog wins over bundled catalog.
	live := map[string]int{"gpt-5.6-codex": 123456}
	p.contextWindows.Store(&live)
	if got, err := p.ContextWindow(ctx, "gpt-5.6-codex"); err != nil || got != 123456 {
		t.Fatalf("live override = %d, %v; want 123456, nil", got, err)
	}
}

func TestOllamaContextWindowPriorityAndFallback(t *testing.T) {
	ctx := context.Background()

	t.Run("prefers /api/ps allocated window", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/ps":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"models": []map[string]any{{"name": "qwen3:latest", "context_length": 16384}},
				})
			case "/api/show":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model_info": map[string]any{"qwen3.context_length": 131072},
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		p := NewOllama(srv.URL)
		if got, err := p.ContextWindow(ctx, "qwen3"); err != nil || got != 16384 {
			t.Fatalf("ollama /api/ps = %d, %v; want 16384, nil", got, err)
		}
	})

	t.Run("falls back to /api/show when unloaded", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/ps":
				_ = json.NewEncoder(w).Encode(map[string]any{"models": []any{}})
			case "/api/show":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model_info": map[string]any{"llama.context_length": 131072},
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		p := NewOllama(srv.URL)
		if got, err := p.ContextWindow(ctx, "llama3.1"); err != nil || got != 131072 {
			t.Fatalf("ollama /api/show = %d, %v; want 131072, nil", got, err)
		}
	})

	t.Run("falls back to /api/tags when /api/show lacks context_length", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/ps":
				_ = json.NewEncoder(w).Encode(map[string]any{"models": []any{}})
			case "/api/show":
				_ = json.NewEncoder(w).Encode(map[string]any{"model_info": map[string]any{}})
			case "/api/tags":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"models": []map[string]any{{
						"name":    "qwen3:8b",
						"details": map[string]any{"context_length": 40960},
					}},
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		p := NewOllama(srv.URL)
		if got, err := p.ContextWindow(ctx, "qwen3:8b"); err != nil || got != 40960 {
			t.Fatalf("ollama /api/tags = %d, %v; want 40960, nil", got, err)
		}
	})
}

func TestUsageTotal(t *testing.T) {
	var nilUsage *Usage
	if nilUsage.Total() != 0 {
		t.Fatalf("nil Usage.Total() = %d; want 0", nilUsage.Total())
	}
	u := &Usage{
		InputTokens:     IntPtr(1000),
		OutputTokens:    IntPtr(250),
		CacheReadTokens: IntPtr(800),
		ReasoningTokens: IntPtr(100),
	}
	if got := u.Total(); got != 1250 {
		t.Fatalf("Usage.Total() = %d; want 1250 (cache/reasoning not double-counted)", got)
	}
}
