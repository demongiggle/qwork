package agent

import (
	"context"
	"testing"

	"github.com/DemonGiggle/qwork/internal/llm"
)

func TestCacheSessionStableAndNamespaced(t *testing.T) {
	a := New(&scriptProvider{}, "m", &stubToolset{}, nil, 5, "")
	base := a.CacheSessionID()
	if !llm.IsValidCacheSessionID(base) {
		t.Fatalf("base id invalid: %q", base)
	}
	k1 := a.chatCacheKey("script", "m")
	k2 := a.chatCacheKey("script", "m")
	if k1 == "" || k1 != k2 {
		t.Fatalf("chat key unstable: %q vs %q", k1, k2)
	}
	if k := a.chatCacheKey("script", "other"); k == k1 {
		t.Fatal("model switch did not change namespace")
	}
	// buildRequest carries the key even though chat adapters omit it on wire.
	req := a.buildRequest(&redactionCache{})
	if req.PromptCacheKey == "" {
		t.Fatal("buildRequest should carry PromptCacheKey")
	}
	if req.PromptCacheKey != k1 {
		t.Fatalf("request key = %q, want %q", req.PromptCacheKey, k1)
	}
}

func TestCacheSessionRestoreAndRotate(t *testing.T) {
	a := New(&scriptProvider{}, "m", &stubToolset{}, nil, 5, "")
	a.SetCacheSessionID("not-a-uuid")
	if !llm.IsValidCacheSessionID(a.CacheSessionID()) {
		t.Fatal("malformed restore should generate lazily")
	}
	a.SetCacheSessionID("11111111-2222-4333-8444-555555555555")
	if got := a.CacheSessionID(); got != "11111111-2222-4333-8444-555555555555" {
		t.Fatalf("restore = %q", got)
	}
	before := a.CacheSessionID()
	a.Reset()
	after := a.CacheSessionID()
	if !llm.IsValidCacheSessionID(after) {
		t.Fatalf("rotated id invalid: %q", after)
	}
	if after == before {
		t.Fatal("Reset should rotate cache session")
	}
}

func TestUsageStaysInTranscript(t *testing.T) {
	p := &scriptProvider{resps: []llm.Response{{
		Message: llm.Message{Role: "assistant", Content: "first"},
		Usage:   &llm.Usage{InputTokens: llm.IntPtr(100), CacheReadTokens: llm.IntPtr(0)},
	}}}
	a := New(p, "m", &stubToolset{}, nil, 5, "")
	for _, prompt := range []string{"one", "two"} {
		if _, err := a.Run(context.Background(), prompt); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range p.last.Messages {
		if m.Usage != nil {
			t.Fatal("usage leaked into the next model request")
		}
	}
	msgs := a.Messages()
	if n, ok := msgs[2].Usage.KnownCacheRead(); !ok || n != 0 || msgs[4].Usage != nil {
		t.Fatal("expected a reported zero followed by missing usage")
	}
}
