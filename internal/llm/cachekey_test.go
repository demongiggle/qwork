package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNamespacedCacheKeyStableAndBounded(t *testing.T) {
	base, err := NewCacheSessionID()
	if err != nil {
		t.Fatal(err)
	}
	if !IsValidCacheSessionID(base) {
		t.Fatalf("generated id invalid: %q", base)
	}
	first := NamespacedCacheKey(base, "openai", "gpt-5-mini", CachePurposeChat)
	second := NamespacedCacheKey(base, "openai", "gpt-5-mini", CachePurposeChat)
	if first == "" || first != second {
		t.Fatalf("chat key unstable: %q vs %q", first, second)
	}
	if len(first) != 64 {
		t.Fatalf("transmitted key length = %d, want fixed 64-char digest", len(first))
	}
	if got := NamespacedCacheKey(base, "other", "gpt-5-mini", CachePurposeChat); got == first {
		t.Fatal("provider switch did not change namespace")
	}
	if got := NamespacedCacheKey(base, "openai", "other-model", CachePurposeChat); got == first {
		t.Fatal("model switch did not change namespace")
	}
	if got := NamespacedCacheKey("", "openai", "gpt-5-mini", CachePurposeChat); got != "" {
		t.Fatalf("empty base key = %q, want empty", got)
	}
	if IsValidCacheSessionID("not-a-uuid") || IsValidCacheSessionID("") {
		t.Fatal("malformed identity validates")
	}
}

func TestChatRoutesOmitCacheKey(t *testing.T) {
	for _, tc := range []struct {
		name string
		make func(url string) (Provider, error)
	}{
		{"openai", func(url string) (Provider, error) { return NewOpenAI(url, "k"), nil }},
		{"opencode-go", func(url string) (Provider, error) { return NewOpenCodeGo(url, "k") }},
		{"ollama", func(url string) (Provider, error) { return NewOllama(url), nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewDecoder(r.Body).Decode(&body)
				if strings.HasSuffix(r.URL.Path, "/api/chat") {
					w.Header().Set("Content-Type", "application/json")
					io.WriteString(w, `{"message":{"role":"assistant","content":"hi"},"done":true,"prompt_eval_count":3,"eval_count":1}`)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"hi"}}],"usage":{"prompt_tokens":5,"completion_tokens":1}}`)
			}))
			defer srv.Close()
			p, err := tc.make(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			key := NamespacedCacheKey("11111111-2222-4333-8444-555555555555", tc.name, "m", CachePurposeChat)
			req := Request{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}, PromptCacheKey: key}
			if _, err := p.Complete(context.Background(), req, nil); err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{"prompt_cache_key", "cache_control", "prompt_cache_breakpoint", "prompt_cache_retention", "prompt_cache_options"} {
				if _, ok := body[field]; ok {
					t.Errorf("%s must not receive %s (frozen policy: implicit prefix only)", tc.name, field)
				}
			}
		})
	}
}

func TestOpenAIChatParsesCacheReadAndReasoning(t *testing.T) {
	srv := openAITestServer(t, nil, `{"choices":[{"message":{"role":"assistant","content":"hi"}}],"usage":{"prompt_tokens":1200,"completion_tokens":100,"prompt_tokens_details":{"cached_tokens":800},"completion_tokens_details":{"reasoning_tokens":20}}}`, 0)
	defer srv.Close()
	resp, err := NewOpenAI(srv.URL, "k").Complete(context.Background(), Request{Model: "m"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if in, ok := resp.Usage.KnownInput(); !ok || in != 1200 {
		t.Fatalf("input = %+v", resp.Usage)
	}
	if cr, ok := resp.Usage.KnownCacheRead(); !ok || cr != 800 {
		t.Fatalf("cache read = %+v", resp.Usage)
	}
	if r, ok := resp.Usage.KnownReasoning(); !ok || r != 20 {
		t.Fatalf("reasoning = %+v", resp.Usage)
	}
}

func TestOpenAIChatAbsentUsageStaysNil(t *testing.T) {
	srv := openAITestServer(t, nil, `{"choices":[{"message":{"role":"assistant","content":"hi"}}]}`, 0)
	defer srv.Close()
	resp, err := NewOpenAI(srv.URL, "k").Complete(context.Background(), Request{Model: "m"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Usage != nil {
		t.Fatalf("absent usage should be nil, got %+v", resp.Usage)
	}
}

func TestOpenAIStreamMergesCacheByPresence(t *testing.T) {
	sse := "data: " + `{"choices":[{"delta":{"content":"hi"}}],"usage":{"prompt_tokens":100,"completion_tokens":10,"prompt_tokens_details":{"cached_tokens":40}}}` + "\n\n" +
		"data: " + `{"choices":[{"delta":{}}],"usage":{"prompt_tokens":100,"completion_tokens":12}}` + "\n\n" +
		"data: [DONE]\n\n"
	// Use a raw SSE server.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, sse)
	}))
	defer srv2.Close()
	resp, err := NewOpenAI(srv2.URL, "k").Complete(context.Background(), Request{Model: "m"}, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	// Second snapshot lacks cached_tokens; earlier value must survive.
	if cr, ok := resp.Usage.KnownCacheRead(); !ok || cr != 40 {
		t.Fatalf("cache read should survive missing-field snapshot, got %+v", resp.Usage)
	}
	if out, ok := resp.Usage.KnownOutput(); !ok || out != 12 {
		t.Fatalf("output should take latest, got %+v", resp.Usage)
	}
}

func TestNormalizeUsageRejectsInconsistent(t *testing.T) {
	// Cache read exceeding input is dropped; the valid input total is retained.
	got := NormalizeUsage(&Usage{InputTokens: IntPtr(100), CacheReadTokens: IntPtr(200)})
	if got == nil {
		t.Fatal("inconsistent cache read should retain input total, got nil")
	}
	if in, ok := got.KnownInput(); !ok || in != 100 {
		t.Fatalf("input should be retained = %+v", got)
	}
	if _, ok := got.KnownCacheRead(); ok {
		t.Fatalf("cache read exceeding input should be dropped: %+v", got)
	}
	// Breakdown sum exceeding input (write+uncached, read unknown) clears both.
	got = NormalizeUsage(&Usage{InputTokens: IntPtr(100), CacheWriteTokens: IntPtr(60), UncachedInputTokens: IntPtr(60)})
	if got == nil {
		t.Fatal("inconsistent breakdown should retain input total, got nil")
	}
	if _, ok := got.KnownCacheWrite(); ok {
		t.Fatalf("cache write in over-sum breakdown should be dropped: %+v", got)
	}
	if _, ok := got.KnownUncached(); ok {
		t.Fatalf("uncached in over-sum breakdown should be dropped: %+v", got)
	}
	// Reasoning exceeding output is dropped; output total is retained.
	got = NormalizeUsage(&Usage{OutputTokens: IntPtr(10), ReasoningTokens: IntPtr(20)})
	if got == nil {
		t.Fatal("inconsistent reasoning should retain output total, got nil")
	}
	if out, ok := got.KnownOutput(); !ok || out != 10 {
		t.Fatalf("output should be retained = %+v", got)
	}
	if _, ok := got.KnownReasoning(); ok {
		t.Fatalf("reasoning exceeding output should be dropped: %+v", got)
	}
	// Negative-only usage is absent (nil), never an explicit zero.
	if got := NormalizeUsage(&Usage{InputTokens: IntPtr(-1)}); got != nil {
		t.Fatalf("negative input should be unknown (nil usage): %+v", got)
	}
	if got := NormalizeUsage(nil); got != nil {
		t.Fatalf("nil usage should normalize to nil: %+v", got)
	}
}
