package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
)

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestOpenCodeGoDefaultsAndSession(t *testing.T) {
	p, err := NewOpenCodeGo("", "k")
	if err != nil {
		t.Fatal(err)
	}
	if p.inner.baseURL != DefaultOpenCodeGoBaseURL {
		t.Fatalf("baseURL = %q", p.inner.baseURL)
	}
	if !uuidRe.MatchString(p.SessionID()) {
		t.Fatalf("sessionID = %q, want UUIDv4", p.SessionID())
	}
	// Stable for provider lifetime.
	if p.SessionID() != p.SessionID() {
		t.Fatal("sessionID should be stable")
	}
	q, err := NewOpenCodeGo("", "k")
	if err != nil {
		t.Fatal(err)
	}
	if p.SessionID() == q.SessionID() {
		t.Fatal("different providers should have different session IDs")
	}
	if p.Name() != "opencode-go" || p.Kind() != "opencode-go" {
		t.Fatalf("name/kind = %q %q", p.Name(), p.Kind())
	}
}

func TestOpenCodeGoHeaders(t *testing.T) {
	var ua, sess string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.Header.Get("User-Agent")
		sess = r.Header.Get("x-opencode-session")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
	}))
	defer srv.Close()

	p, err := NewOpenCodeGo(srv.URL, "k")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := p.Complete(context.Background(), Request{Model: "kimi-k3", Messages: []Message{{Role: "user", Content: "hi"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Message.Content != "ok" {
		t.Fatalf("content = %q", resp.Message.Content)
	}
	if ua != "qwork" {
		t.Fatalf("User-Agent = %q, want qwork", ua)
	}
	if sess != p.SessionID() {
		t.Fatalf("session header = %q, want %q", sess, p.SessionID())
	}
	// Second call keeps the same session.
	_, _ = p.Complete(context.Background(), Request{Model: "kimi-k3"}, nil)
	if sess != p.SessionID() {
		t.Fatal("session should not rotate between calls")
	}
}

func TestOpenCodeGoRoute(t *testing.T) {
	if OpenCodeGoRoute("kimi-k3") != "chat/completions" {
		t.Fatalf("unknown model should be chat/completions")
	}
	if OpenCodeGoRoute("gpt-5.6-luna") != "responses" {
		t.Fatal("responses route missing")
	}
	if OpenCodeGoRoute("qwen3.8-max") != "messages" {
		t.Fatal("messages route missing")
	}
	_ = json.RawMessage(`{}`)
}

func TestIsOfficialEndpoint(t *testing.T) {
	if !IsOfficialOpenCodeGoEndpoint("") || !IsOfficialOpenCodeGoEndpoint(DefaultOpenCodeGoBaseURL) {
		t.Fatal("empty/default should be official")
	}
	if IsOfficialOpenCodeGoEndpoint("http://127.0.0.1:1") {
		t.Fatal("custom URL should not be official")
	}
}
