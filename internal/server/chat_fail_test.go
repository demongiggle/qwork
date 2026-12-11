package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DemonGiggle/qwork/internal/llm"
	"github.com/DemonGiggle/qwork/internal/qlog"
)

// failProvider always errors, simulating a down backend.
type failProvider struct{}

func (failProvider) Name() string { return "fail" }

func (failProvider) Complete(_ context.Context, _ llm.Request, _ llm.StreamCallback) (llm.Response, error) {
	return llm.Response{}, errFailBoom
}

var errFailBoom = errBoom()

func errBoom() error { return &boomError{} }

type boomError struct{}

func (e *boomError) Error() string { return "boom: provider down" }

func newFailServer(t *testing.T) (*Server, string) {
	t.Helper()
	srv, err := NewWithLogger(testConfig(), t.TempDir(), "test", qlog.Discard())
	if err != nil {
		t.Fatal(err)
	}
	srv.settings.providers[0].client = failProvider{}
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
	return srv, id
}

func getMessages(t *testing.T, srv *Server, id string) []any {
	t.Helper()
	r := httptest.NewRequest("GET", "/api/sessions/"+id, nil)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("get = %d %s", w.Code, w.Body.String())
	}
	var sess map[string]any
	_ = json.NewDecoder(w.Body).Decode(&sess)
	msgs, _ := sess["messages"].([]any)
	return msgs
}

// JSON chat failure must keep the user prompt in storage.
func TestChatFailureKeepsUserMessageJSON(t *testing.T) {
	srv, id := newFailServer(t)
	h := srv.Handler()

	r := httptest.NewRequest("POST", "/api/sessions/"+id+"/chat", strings.NewReader(`{"prompt":"hello fail"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 500 {
		t.Fatalf("chat fail = %d %s, want 500", w.Code, w.Body.String())
	}

	msgs := getMessages(t, srv, id)
	if len(msgs) != 1 {
		t.Fatalf("messages after failure = %d, want 1 user msg: %v", len(msgs), msgs)
	}
	m, _ := msgs[0].(map[string]any)
	if m["role"] != "user" || m["content"] != "hello fail" {
		t.Fatalf("persisted msg = %v, want user/hello fail", m)
	}
}

// SSE chat failure must emit an error event and still keep the prompt.
func TestChatFailureKeepsUserMessageSSE(t *testing.T) {
	srv, id := newFailServer(t)
	h := srv.Handler()

	r := httptest.NewRequest("POST", "/api/sessions/"+id+"/chat", strings.NewReader(`{"prompt":"hi sse fail"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "text/event-stream")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("chat sse fail = %d %s, want 200 + error event", w.Code, w.Body.String())
	}
	if body := w.Body.String(); !strings.Contains(body, "event: error") {
		t.Fatalf("missing error event: %q", body)
	}

	msgs := getMessages(t, srv, id)
	if len(msgs) != 1 {
		t.Fatalf("messages after SSE failure = %d, want 1: %v", len(msgs), msgs)
	}
	m, _ := msgs[0].(map[string]any)
	if m["role"] != "user" || m["content"] != "hi sse fail" {
		t.Fatalf("persisted msg = %v", m)
	}
}
