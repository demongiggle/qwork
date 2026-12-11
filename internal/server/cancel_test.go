package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DemonGiggle/qwork/internal/llm"
)

// blockProvider hangs until ctx is cancelled, proving /cancel reaches the agent.
type blockProvider struct {
	started chan struct{}
	calls   atomic.Int32
}

func (b *blockProvider) Name() string { return "block" }

func (b *blockProvider) Complete(ctx context.Context, _ llm.Request, _ llm.StreamCallback) (llm.Response, error) {
	b.calls.Add(1)
	// Signal once.
	select {
	case <-b.started:
	default:
		close(b.started)
	}
	<-ctx.Done()
	return llm.Response{}, ctx.Err()
}

func createSessionForCancel(t *testing.T, srv *Server) string {
	t.Helper()
	h := srv.Handler()
	r := httptest.NewRequest("POST", "/api/sessions", strings.NewReader(`{}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
	var created map[string]any
	_ = json.NewDecoder(w.Body).Decode(&created)
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("no id: %v", created)
	}
	return id
}

func TestCancelIdle404(t *testing.T) {
	srv, err := New(testConfig(), t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	id := createSessionForCancel(t, srv)
	r := httptest.NewRequest("POST", "/api/sessions/"+id+"/cancel", nil)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, r)
	if w.Code != 404 {
		t.Fatalf("cancel idle = %d %s, want 404", w.Code, w.Body.String())
	}
}

func TestChatBusy409AndCancel(t *testing.T) {
	srv, err := New(testConfig(), t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	bp := &blockProvider{started: make(chan struct{})}
	srv.settings.providers[0].client = bp
	h := srv.Handler()
	id := createSessionForCancel(t, srv)

	// Start a blocking SSE chat in background.
	type chatResult struct {
		code int
		body string
	}
	done := make(chan chatResult, 1)
	go func() {
		r := httptest.NewRequest("POST", "/api/sessions/"+id+"/chat", strings.NewReader(`{"prompt":"long please"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "text/event-stream")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		res := w.Result()
		b, _ := io.ReadAll(res.Body)
		done <- chatResult{code: w.Code, body: string(b)}
	}()

	// Wait until provider is inside Complete.
	select {
	case <-bp.started:
	case <-time.After(3 * time.Second):
		t.Fatalf("provider never started")
	}
	// Give handleChat a moment to register active.
	time.Sleep(50 * time.Millisecond)

	// Second chat while busy must 409, not queue.
	r2 := httptest.NewRequest("POST", "/api/sessions/"+id+"/chat", strings.NewReader(`{"prompt":"second"}`))
	r2.Header.Set("Content-Type", "application/json")
	r2.Header.Set("Accept", "application/json")
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, r2)
	if w2.Code != 409 {
		t.Fatalf("second chat while busy = %d %s, want 409", w2.Code, w2.Body.String())
	}

	// Deleting a session while its chat is running must 409 so workspace/tmp are not wiped mid-run.
	rd := httptest.NewRequest("DELETE", "/api/sessions/"+id, nil)
	wd := httptest.NewRecorder()
	h.ServeHTTP(wd, rd)
	if wd.Code != 409 {
		t.Fatalf("delete while busy = %d %s, want 409", wd.Code, wd.Body.String())
	}

	// Cancel it.
	rc := httptest.NewRequest("POST", "/api/sessions/"+id+"/cancel", nil)
	wc := httptest.NewRecorder()
	h.ServeHTTP(wc, rc)
	if wc.Code != 200 {
		t.Fatalf("cancel = %d %s, want 200", wc.Code, wc.Body.String())
	}

	// Blocking chat should finish with a cancelled event.
	select {
	case r := <-done:
		if r.code != 200 {
			t.Fatalf("cancelled chat http = %d %s", r.code, r.body)
		}
		if !strings.Contains(r.body, "event: cancelled") {
			t.Fatalf("want cancelled event, got %q", r.body)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("cancelled chat never returned")
	}

	// After finish, cancel is idle again.
	r3 := httptest.NewRequest("POST", "/api/sessions/"+id+"/cancel", nil)
	w3 := httptest.NewRecorder()
	h.ServeHTTP(w3, r3)
	if w3.Code != 404 {
		t.Fatalf("cancel after done = %d, want 404", w3.Code)
	}

	// Partial transcript kept the user prompt.
	msgs := getMessages(t, srv, id)
	if len(msgs) == 0 {
		t.Fatalf("no messages after cancel")
	}
	m0, _ := msgs[0].(map[string]any)
	if m0["role"] != "user" {
		t.Fatalf("first msg after cancel = %v, want user", m0)
	}
}

func TestChatSSEFlushesHeadersBeforeModelReplies(t *testing.T) {
	srv, err := New(testConfig(), t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	bp := &blockProvider{started: make(chan struct{})}
	srv.settings.providers[0].client = bp
	id := createSessionForCancel(t, srv)

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/sessions/"+id+"/chat", strings.NewReader(`{"prompt":"think"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")

	respCh := make(chan *http.Response, 1)
	errCh := make(chan error, 1)
	go func() {
		resp, err := ts.Client().Do(req)
		if err != nil {
			errCh <- err
			return
		}
		respCh <- resp
	}()

	// Response headers must arrive while the provider is still blocked thinking.
	select {
	case err := <-errCh:
		t.Fatalf("SSE request failed: %v", err)
	case resp := <-respCh:
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
			t.Fatalf("unexpected SSE headers: status=%d ct=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("SSE headers did not flush before model replied")
	}

	// Unblock provider by cancelling the run.
	srv.cancelRun(id)
}

type timeoutProvider struct{}

func (timeoutProvider) Name() string { return "timeout" }
func (timeoutProvider) Complete(_ context.Context, _ llm.Request, _ llm.StreamCallback) (llm.Response, error) {
	return llm.Response{}, context.DeadlineExceeded
}

func TestProviderTimeoutIsErrorNotCancel(t *testing.T) {
	srv, err := New(testConfig(), t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	srv.settings.providers[0].client = timeoutProvider{}
	h := srv.Handler()
	id := createSessionForCancel(t, srv)

	// SSE: provider timeout must surface as event: error, not event: cancelled.
	r := httptest.NewRequest(http.MethodPost, "/api/sessions/"+id+"/chat", strings.NewReader(`{"prompt":"slow"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "text/event-stream")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body := w.Body.String()
	if strings.Contains(body, "event: cancelled") {
		t.Fatalf("provider timeout misclassified as cancelled: %q", body)
	}
	if !strings.Contains(body, "event: error") {
		t.Fatalf("expected event: error for provider timeout, got: %q", body)
	}

	// JSON: provider timeout must surface as 500, not 409 cancelled.
	r2 := httptest.NewRequest(http.MethodPost, "/api/sessions/"+id+"/chat?stream=0", strings.NewReader(`{"prompt":"slow2"}`))
	r2.Header.Set("Content-Type", "application/json")
	r2.Header.Set("Accept", "application/json")
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, r2)
	if w2.Code != http.StatusInternalServerError {
		t.Fatalf("JSON provider timeout status = %d, want 500 (%s)", w2.Code, w2.Body.String())
	}
}

type slowProvider struct {
	delay time.Duration
}

func (p slowProvider) Name() string { return "slow" }
func (p slowProvider) Complete(ctx context.Context, _ llm.Request, onText llm.StreamCallback) (llm.Response, error) {
	select {
	case <-time.After(p.delay):
	case <-ctx.Done():
		return llm.Response{}, ctx.Err()
	}
	if onText != nil {
		onText("finished")
	}
	return llm.Response{Message: llm.Message{Role: "assistant", Content: "finished"}}, nil
}

func TestChatSSEEmitsKeepaliveDuringLongRun(t *testing.T) {
	old := sseKeepaliveInterval
	sseKeepaliveInterval = 20 * time.Millisecond
	t.Cleanup(func() { sseKeepaliveInterval = old })

	srv, err := New(testConfig(), t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	srv.settings.providers[0].client = slowProvider{delay: 90 * time.Millisecond}
	id := createSessionForCancel(t, srv)

	r := httptest.NewRequest(http.MethodPost, "/api/sessions/"+id+"/chat", strings.NewReader(`{"prompt":"wait"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "text/event-stream")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, r)

	body := w.Body.String()
	if !strings.Contains(body, ": keepalive\n\n") {
		t.Fatalf("expected SSE keepalive comment in long run, got: %q", body)
	}
	if !strings.Contains(body, "event: done") {
		t.Fatalf("expected event: done, got: %q", body)
	}
}
