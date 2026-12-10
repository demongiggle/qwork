package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Shrink the backoff so retry tests run in milliseconds.
func withFastRetry(t *testing.T) {
	t.Helper()
	oldAttempts, oldBase, oldMax := retryMaxAttempts, retryBaseDelay, retryMaxDelay
	retryMaxAttempts, retryBaseDelay, retryMaxDelay = 4, time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() {
		retryMaxAttempts, retryBaseDelay, retryMaxDelay = oldAttempts, oldBase, oldMax
	})
}

func TestRetryableHTTPStatus(t *testing.T) {
	for _, code := range []int{429, 502, 503, 504} {
		if !isRetryableHTTPStatus(code) {
			t.Fatalf("code %d should be retryable", code)
		}
	}
	for _, code := range []int{200, 400, 401, 403, 404, 422, 500} {
		if isRetryableHTTPStatus(code) {
			t.Fatalf("code %d should NOT be retryable", code)
		}
	}
}

func TestRetryDelayGrowthAndCap(t *testing.T) {
	d1, d2, d3 := retryDelay(1, 0), retryDelay(2, 0), retryDelay(3, 0)
	if !(d1 <= d2 && d2 <= d3) {
		t.Fatalf("backoff should grow: %v %v %v", d1, d2, d3)
	}
	if got := retryDelay(100, 0); got != retryMaxDelay {
		t.Fatalf("backoff should cap at %v, got %v", retryMaxDelay, got)
	}
	if got := retryDelay(1, 2500*time.Millisecond); got != 2500*time.Millisecond {
		t.Fatalf("Retry-After should override backoff, got %v", got)
	}
}

func TestParseRetryAfter(t *testing.T) {
	if got := parseRetryAfter("2"); got != 2*time.Second {
		t.Fatalf("seconds = %v", got)
	}
	if got := parseRetryAfter("garbage"); got != 0 {
		t.Fatalf("garbage should be 0, got %v", got)
	}
	if got := parseRetryAfter(""); got != 0 {
		t.Fatalf("empty should be 0, got %v", got)
	}
}

func TestRetryRespectsCancelledContext(t *testing.T) {
	withFastRetry(t)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(503)
		_, _ = w.Write([]byte(`{"error":"server busy"}`))
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already cancelled: no HTTP call should happen
	_, err := NewOllama(srv.URL).Complete(ctx, Request{Model: "m"}, nil)
	if err == nil {
		t.Fatal("want context error, got nil")
	}
	if calls.Load() != 0 {
		t.Fatalf("cancelled context made %d HTTP calls, want 0", calls.Load())
	}
}

func TestOllamaRetriesBusyThenSucceeds(t *testing.T) {
	withFastRetry(t)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) <= 2 {
			w.WriteHeader(503)
			_, _ = w.Write([]byte(`{"error":"server busy, please try again. maximum pending requests exceeded"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"message":{"role":"assistant","content":"recovered"}}`))
	}))
	defer srv.Close()

	resp, err := NewOllama(srv.URL).Complete(context.Background(), Request{Model: "m"}, nil)
	if err != nil {
		t.Fatalf("want success after retries, got %v", err)
	}
	if resp.Message.Content != "recovered" {
		t.Fatalf("content = %q", resp.Message.Content)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls = %d, want 3 (2 busy + 1 ok)", calls.Load())
	}
}

func TestOllamaNoRetryOnClientError(t *testing.T) {
	withFastRetry(t)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"error":"bad request"}`))
	}))
	defer srv.Close()

	if _, err := NewOllama(srv.URL).Complete(context.Background(), Request{Model: "m"}, nil); err == nil {
		t.Fatal("want error for 400")
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1 (no retry on 400)", calls.Load())
	}
}

func TestOllamaRetryExhaustionMentionsAttempts(t *testing.T) {
	withFastRetry(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(503)
		_, _ = w.Write([]byte(`{"error":"server busy"}`))
	}))
	defer srv.Close()

	_, err := NewOllama(srv.URL).Complete(context.Background(), Request{Model: "m"}, nil)
	if err == nil {
		t.Fatal("want error after exhausting retries")
	}
	if !strings.Contains(err.Error(), "after 4 attempts") {
		t.Fatalf("error should mention attempts, got: %v", err)
	}
}

func TestOpenAIRetries503ThenSucceeds(t *testing.T) {
	withFastRetry(t)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(503)
			_, _ = w.Write([]byte(`{"error":"overloaded"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
	}))
	defer srv.Close()

	resp, err := NewOpenAI(srv.URL, "k").Complete(context.Background(), Request{Model: "m"}, nil)
	if err != nil {
		t.Fatalf("want success after retry, got %v", err)
	}
	if resp.Message.Content != "ok" {
		t.Fatalf("content = %q", resp.Message.Content)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", calls.Load())
	}
}

func TestProviderHTTPClientAllowsLongStreams(t *testing.T) {
	oc, err := NewOpenCodeGo("", "k")
	if err != nil {
		t.Fatal(err)
	}
	clients := map[string]*http.Client{
		"openai":      NewOpenAI("", "k").client,
		"opencode-go": oc.inner.client,
		"ollama":      NewOllama("").client,
	}
	for name, c := range clients {
		if c.Timeout != 0 {
			t.Errorf("%s client.Timeout = %v, want 0 (must not cap long streams)", name, c.Timeout)
		}
		tr, ok := c.Transport.(*http.Transport)
		if !ok || tr.ResponseHeaderTimeout <= 0 {
			t.Errorf("%s transport missing bounded ResponseHeaderTimeout: %#v", name, c.Transport)
		}
	}
}
