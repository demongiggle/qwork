package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/DemonGiggle/qwork/internal/llm"
)

func TestModelBoundaryRedactsCredentialsAcrossTurns(t *testing.T) {
	const known = "opaque-configured-credential"
	p := &scriptProvider{resps: []llm.Response{{
		Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{{
			ID: "c1", Name: "read", Arguments: json.RawMessage(`{"nested":{"access_token":"escaped\u002dcredential"},"path":"test.txt","n":9007199254740993}`),
		}}},
	}}}
	tools := &stubToolset{exec: func(_ context.Context, tc llm.ToolCall) (llm.ToolResult, error) {
		return llm.ToolResult{ToolCallID: tc.ID, Name: tc.Name, Content: "normal result\nAuthorization: Bearer tool-secret\n-----BEGIN OPENSSH PRIVATE KEY-----\nkey-content\n-----END OPENSSH PRIVATE KEY-----"}, nil
	}}
	a := New(p, "test", tools, nil, 4, "system "+known)
	a.SetSensitiveValues([]string{"", known})
	a.SetHistory([]llm.Message{{Role: "user", Content: "password = \"old password\""}})
	if _, err := a.Run(context.Background(), "hello\nAPI_KEY="+known); err != nil {
		t.Fatal(err)
	}
	if p.calls != 2 {
		t.Fatalf("expected 2 calls, got %d", p.calls)
	}
	wire, err := json.Marshal(p.last.Messages)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{known, "old password", "escaped-credential", `escaped\u002dcredential`, "tool-secret", "key-content"} {
		if strings.Contains(string(wire), forbidden) {
			t.Errorf("credential reached provider: %q", forbidden)
		}
	}
	for _, wanted := range []string{"hello", "normal result", redacted, "test.txt", "9007199254740993", "c1"} {
		if !strings.Contains(string(wire), wanted) {
			t.Errorf("non-sensitive context lost: %q", wanted)
		}
	}
	if !strings.Contains(a.Messages()[2].Content, known) {
		t.Error("local transcript unexpectedly changed")
	}
}

func TestRedactText(t *testing.T) {
	a := &Agent{}
	tests := []struct{ input, secret string }{
		{`{"client_secret": "json-secret", "name": "retained"}`, "json-secret"},
		{"-----BEGIN RSA PRIVATE KEY-----\ntruncated-secret", "truncated-secret"},
		{"key ghp_abcdefghijklmnopqrstuvwxyz0123456789", "ghp_abcdefghijklmnopqrstuvwxyz0123456789"},
		{"Authorization: Basic Zm9vOmJhcg==", "Zm9vOmJhcg=="},
	}
	for _, tc := range tests {
		got := a.redactText(tc.input)
		if strings.Contains(got, tc.secret) || !strings.Contains(got, redacted) {
			t.Errorf("redaction failed for %q", tc.input)
		}
	}
	if got := a.redactText("ordinary input: path=/tmp/report.csv"); got != "ordinary input: path=/tmp/report.csv" {
		t.Errorf("normal text changed: %q", got)
	}
}

func TestCachedRequestTracksCredentialsAndContent(t *testing.T) {
	a := New(&scriptProvider{}, "m", &stubToolset{}, nil, 2, "system")
	a.SetHistory([]llm.Message{{Role: "user", Content: "first opaque", ToolCalls: []llm.ToolCall{{Name: "read", Arguments: json.RawMessage(`{"path":"opaque"}`)}}}})
	var cache redactionCache
	first := a.buildRequest(&cache)
	first.Messages[1].ToolCalls[0].Arguments[0] = '!'
	if !json.Valid(a.buildRequest(&cache).Messages[1].ToolCalls[0].Arguments) {
		t.Fatal("cache aliased provider arguments")
	}
	a.SetSensitiveValues([]string{"opaque"})
	m := a.buildRequest(&cache).Messages[1]
	if strings.Contains(m.Content, "opaque") || strings.Contains(string(m.ToolCalls[0].Arguments), "opaque") {
		t.Fatal("stale redaction after credential change")
	}
	a.messages[1].Content = "second opaque"
	if got := a.buildRequest(&cache).Messages[1].Content; got != "second "+redacted {
		t.Fatal(got)
	}
}
