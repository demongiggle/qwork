package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DemonGiggle/qwork/internal/chatgptoauth"
)

func setTestModelsDev(t *testing.T, url string, client *http.Client) {
	t.Helper()
	prevURL := modelsDevURL
	prevClient := modelsDevHTTPClient
	modelsDevMu.Lock()
	prevWindows := modelsDevWindows
	prevExpires := modelsDevExpires
	modelsDevWindows = nil
	modelsDevExpires = time.Time{}
	modelsDevMu.Unlock()
	modelsDevURL = url
	if client != nil {
		modelsDevHTTPClient = client
	}
	t.Cleanup(func() {
		modelsDevURL = prevURL
		modelsDevHTTPClient = prevClient
		modelsDevMu.Lock()
		modelsDevWindows = prevWindows
		modelsDevExpires = prevExpires
		modelsDevMu.Unlock()
	})
}

func TestOpenAIContextWindow(t *testing.T) {
	setTestModelsDev(t, "", nil)
	ctx := context.Background()

	// Official OpenAI uses bundled catalog, including modern -YYYY-MM-DD snapshots.
	official := NewOpenAI("", "sk-test")
	if got, err := official.ContextWindow(ctx, "gpt-5-mini"); err != nil || got != 400000 {
		t.Fatalf("official gpt-5-mini = %d, %v; want 400000, nil", got, err)
	}
	if got, err := official.ContextWindow(ctx, "gpt-5-mini-2025-08-07"); err != nil || got != 400000 {
		t.Fatalf("official dated snapshot = %d, %v; want 400000, nil", got, err)
	}
	if got, err := official.ContextWindow(ctx, "gpt-4.1-2025-04-14"); err != nil || got != 1047576 {
		t.Fatalf("official gpt-4.1 dated snapshot = %d, %v; want 1047576, nil", got, err)
	}
	// Legacy 4-digit dated snapshots must not inherit newer base limits.
	if got, err := official.ContextWindow(ctx, "gpt-3.5-turbo-0613"); err != nil || got != 0 {
		t.Fatalf("legacy snapshot = %d, %v; want 0, nil", got, err)
	}
	if got, err := official.ContextWindow(ctx, "unknown-model-xyz"); err != nil || got != 0 {
		t.Fatalf("official unknown = %d, %v; want 0, nil", got, err)
	}

	// Custom OpenAI-compatible endpoint must NOT inherit bundled OpenAI limits,
	// and SHOULD lazily fetch live /models metadata on ContextWindow().
	var listCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			http.NotFound(w, r)
			return
		}
		listCalls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"id": "gpt-5-mini"},
				{"id": "local-llama", "context_length": 65536},
				{"id": "vllm-model", "max_model_len": 32768},
				{"id": "opencode-style", "limit": map[string]any{"context": 1048576, "output": 8192}},
				{"id": "lmstudio-model", "loaded_context_length": 16384, "max_context_length": 131072},
				{"id": "openrouter-fallback", "top_provider": map[string]any{"context_length": 200000}},
				{"id": "llama-server-model", "meta": map[string]any{"n_ctx_train": 131072}},
				{"id": "gemini-gateway", "inputTokenLimit": 524288},
				{"id": "weird-ext", "limit": "not-an-object", "meta": 123, "top_provider": false},
			},
		})
	}))
	defer srv.Close()

	custom := NewOpenAI(srv.URL, "sk-custom")
	// Lazy discovery works without calling ListModels() first.
	for model, want := range map[string]int{
		"gpt-5-mini":          0,
		"local-llama":         65536,
		"vllm-model":          32768,
		"opencode-style":      1048576,
		"lmstudio-model":      16384,
		"openrouter-fallback": 200000,
		"llama-server-model":  131072,
		"gemini-gateway":      524288,
		"weird-ext":           0,
	} {
		if got, err := custom.ContextWindow(ctx, model); err != nil || got != want {
			t.Fatalf("custom %s = %d, %v; want %d, nil", model, got, err, want)
		}
	}
	if calls := listCalls.Load(); calls != 1 {
		t.Fatalf("lazy /models calls = %d; want 1", calls)
	}
}

func TestOpenCodeGoContextWindow(t *testing.T) {
	setTestModelsDev(t, "", nil)
	ctx := context.Background()

	if !IsOfficialOpenCodeGoEndpoint("") || !IsOfficialOpenCodeGoEndpoint(DefaultOpenCodeGoBaseURL) || !IsOfficialOpenCodeGoEndpoint(InferenceOpenCodeGoBaseURL) {
		t.Fatal("official OpenCode Go endpoints must be recognized")
	}

	// Official endpoint with unreachable /models falls back to bundled catalog.
	official, err := NewOpenCodeGo(InferenceOpenCodeGoBaseURL, "oc-test")
	if err != nil {
		t.Fatalf("NewOpenCodeGo: %v", err)
	}
	official.inner.client = &http.Client{Transport: chatGPTTestTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 503, Status: "503 Service Unavailable", Body: http.NoBody}, nil
	})}
	if got, err := official.ContextWindow(ctx, "kimi-k3"); err != nil || got != 1048576 {
		t.Fatalf("official inference kimi-k3 = %d, %v; want 1048576, nil", got, err)
	}

	// Live OpenCode Go /models limit.context is discovered lazily even on custom URLs.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"id": "new-go-model", "limit": map[string]any{"context": 512000, "output": 16384}},
			},
		})
	}))
	defer srv.Close()

	custom, err := NewOpenCodeGo(srv.URL, "oc-test")
	if err != nil {
		t.Fatalf("NewOpenCodeGo custom: %v", err)
	}
	if got, err := custom.ContextWindow(ctx, "new-go-model"); err != nil || got != 512000 {
		t.Fatalf("custom new-go-model = %d, %v; want 512000, nil", got, err)
	}
	if got, err := custom.ContextWindow(ctx, "kimi-k3"); err != nil || got != 0 {
		t.Fatalf("custom unlisted kimi-k3 = %d, %v; want 0, nil", got, err)
	}
}

func TestModelsDevContextWindow(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"openai": map[string]any{
				"models": map[string]any{
					"gpt-7-preview": map[string]any{"limit": map[string]any{"context": 2000000}},
				},
			},
			"opencode-go": map[string]any{
				"models": map[string]any{
					"brand-new-go": map[string]any{"limit": map[string]any{"context": 750000}},
				},
			},
		})
	}))
	defer srv.Close()
	setTestModelsDev(t, srv.URL, srv.Client())
	ctx := context.Background()

	// Official OpenAI discovers new models and their dated snapshots from models.dev.
	official := NewOpenAI("", "sk-test")
	if got, err := official.ContextWindow(ctx, "gpt-7-preview"); err != nil || got != 2000000 {
		t.Fatalf("openai models.dev = %d, %v; want 2000000, nil", got, err)
	}
	if got, err := official.ContextWindow(ctx, "gpt-7-preview-2026-12-30"); err != nil || got != 2000000 {
		t.Fatalf("openai models.dev snapshot = %d, %v; want 2000000, nil", got, err)
	}

	// Official OpenCode Go reuses the same cached models.dev snapshot.
	goProv, err := NewOpenCodeGo("", "oc-test")
	if err != nil {
		t.Fatal(err)
	}
	goProv.inner.client = &http.Client{Transport: chatGPTTestTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 503, Status: "503 Service Unavailable", Body: http.NoBody}, nil
	})}
	if got, err := goProv.ContextWindow(ctx, "brand-new-go"); err != nil || got != 750000 {
		t.Fatalf("opencode-go models.dev = %d, %v; want 750000, nil", got, err)
	}

	// ChatGPT also inherits official OpenAI models.dev limits for unlisted slugs.
	cg := newChatGPT("")
	cg.path = filepath.Join(t.TempDir(), "missing.json")
	if got, err := cg.ContextWindow(ctx, "gpt-7-preview-codex"); err != nil || got != 2000000 {
		t.Fatalf("chatgpt models.dev base = %d, %v; want 2000000, nil", got, err)
	}

	// Custom OpenAI-compatible gateway must NOT consult models.dev.
	custom := NewOpenAI("http://127.0.0.1:1/v1", "sk-custom")
	custom.client = &http.Client{Transport: chatGPTTestTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 404, Status: "404 Not Found", Body: http.NoBody}, nil
	})}
	if got, err := custom.ContextWindow(ctx, "gpt-7-preview"); err != nil || got != 0 {
		t.Fatalf("custom models.dev leak = %d, %v; want 0, nil", got, err)
	}

	if got := hits.Load(); got != 1 {
		t.Fatalf("models.dev fetch count = %d; want 1", got)
	}
}

func TestChatGPTContextWindow(t *testing.T) {
	setTestModelsDev(t, "", nil)
	ctx := context.Background()
	p := newChatGPT("")
	p.path = filepath.Join(t.TempDir(), "missing.json")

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

	// Signed-in ChatGPT lazily queries /v1/models on ContextWindow().
	signed := newTestWSChatGPTProvider(t, "invalid", chatgptoauth.Tokens{AccessToken: "tok", RefreshToken: "ref"})
	var modelCalls atomic.Int32
	signed.client.Transport = chatGPTTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/v1/models" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		modelCalls.Add(1)
		body := `{"models":[{"slug":"brand-new-slug","visibility":"list","context_window":300000}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	if got, err := signed.ContextWindow(ctx, "brand-new-slug"); err != nil || got != 300000 {
		t.Fatalf("lazy chatgpt /models = %d, %v; want 300000, nil", got, err)
	}
	if got, err := signed.ContextWindow(ctx, "brand-new-slug"); err != nil || got != 300000 {
		t.Fatalf("cached chatgpt /models = %d, %v; want 300000, nil", got, err)
	}
	if calls := modelCalls.Load(); calls != 1 {
		t.Fatalf("chatgpt /v1/models calls = %d; want 1", calls)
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

	t.Run("normalizes trailing /api and parses cloud shapes", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/ps":
				http.NotFound(w, r)
			case "/api/show":
				http.NotFound(w, r)
			case "/api/tags":
				_, _ = w.Write([]byte(`{"models":[{"name":"gemma4:31b","context_length":131072,"details":"unexpected"},{"name":"qwen3-cloud","model_info":{"qwen3.context_length":262144,"bad.context_length":"nope"}}]}`))
			default:
				t.Errorf("unexpected path %s", r.URL.Path)
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		p := NewOllama(srv.URL + "/api/")
		if got, err := p.ContextWindow(ctx, "gemma4:31b"); err != nil || got != 131072 {
			t.Fatalf("ollama cloud top-level context_length = %d, %v; want 131072, nil", got, err)
		}
		if got, err := p.ContextWindow(ctx, "qwen3-cloud"); err != nil || got != 262144 {
			t.Fatalf("ollama cloud model_info context_length = %d, %v; want 262144, nil", got, err)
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
