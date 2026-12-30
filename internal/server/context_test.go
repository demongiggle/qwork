package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DemonGiggle/qwork/internal/llm"
	"github.com/DemonGiggle/qwork/internal/sessions"
)

type fakeContextProvider struct {
	window int
	usage  *llm.Usage
}

func (f *fakeContextProvider) Name() string { return "fake" }
func (f *fakeContextProvider) ContextWindow(context.Context, string) (int, error) {
	return f.window, nil
}
func (f *fakeContextProvider) Complete(_ context.Context, _ llm.Request, onText llm.StreamCallback) (llm.Response, error) {
	if onText != nil {
		onText("ok")
	}
	return llm.Response{
		Message: llm.Message{Role: "assistant", Content: "ok"},
		Usage:   f.usage,
	}, nil
}

func TestContextEndpointEchoUnknown(t *testing.T) {
	dir := t.TempDir()
	srv, err := NewWithLogger(testConfig(), dir, "test", nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/context", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got contextStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Known || got.ContextWindow != 0 {
		t.Fatalf("echo context = %+v; want known=false window=0", got)
	}
	if got.UsedTokens <= 0 || !got.Estimated {
		t.Fatalf("expected positive estimated used tokens, got %+v", got)
	}
}

func TestContextEndpointKnownSessionAndBranch(t *testing.T) {
	dir := t.TempDir()
	srv, err := NewWithLogger(testConfig(), dir, "test", nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Swap in a provider reporting a 100,000-token context window.
	fake := &fakeContextProvider{
		window: 100000,
		usage: &llm.Usage{
			InputTokens:     llm.IntPtr(24000),
			OutputTokens:    llm.IntPtr(1000),
			CacheReadTokens: llm.IntPtr(20000), // subset of input; must not double-count
		},
	}
	srv.settings.providers[0].client = fake

	sess, err := srv.store.Create("Test chat")
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	sess.Messages = []llm.Message{
		{Role: "user", Content: "first question"},
		{Role: "assistant", Content: "first answer", Usage: &llm.Usage{
			InputTokens:     llm.IntPtr(19000),
			OutputTokens:    llm.IntPtr(1000),
			CacheReadTokens: llm.IntPtr(10000),
		}},
		{Role: "user", Content: "second question"},
		{Role: "assistant", Content: "second answer", Usage: &llm.Usage{
			InputTokens:  llm.IntPtr(74000),
			OutputTokens: llm.IntPtr(1000),
		}},
	}
	if err := srv.store.Save(sess); err != nil {
		t.Fatalf("save session: %v", err)
	}

	// Main chat uses the latest assistant usage (74k + 1k = 75k -> 25% remaining, exact).
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/context?session="+sess.ID, nil))
	if rec.Code != 200 {
		t.Fatalf("main status = %d: %s", rec.Code, rec.Body.String())
	}
	var mainCtx contextStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &mainCtx); err != nil {
		t.Fatalf("decode main: %v", err)
	}
	if !mainCtx.Known || mainCtx.ContextWindow != 100000 || mainCtx.UsedTokens != 75000 || mainCtx.RemainingPercent != 25 || mainCtx.Estimated {
		t.Fatalf("main context = %+v; want known=true window=100000 used=75000 remaining=25 estimated=false", mainCtx)
	}

	// Create a follow-up branch anchored at the first reply (index 1, 20k tokens)
	// with a branch turn reporting 30k total tokens -> 70% remaining.
	branch, err := srv.store.BeginBranchTurn(sess.ID, sessions.Branch{Index: 1}, "branch question")
	if err != nil {
		t.Fatalf("BeginBranchTurn: %v", err)
	}
	branchMsgs := []llm.Message{
		{Role: "user", Content: "branch question"},
		{Role: "assistant", Content: "branch answer", Usage: &llm.Usage{
			InputTokens:  llm.IntPtr(29000),
			OutputTokens: llm.IntPtr(1000),
		}},
	}
	if err := srv.store.FinishBranchTurn(sess.ID, branch.ID, 0, "branch answer", branchMsgs); err != nil {
		t.Fatalf("FinishBranchTurn: %v", err)
	}

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/context?session="+sess.ID+"&branch="+branch.ID, nil))
	if rec.Code != 200 {
		t.Fatalf("branch status = %d: %s", rec.Code, rec.Body.String())
	}
	var branchCtx contextStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &branchCtx); err != nil {
		t.Fatalf("decode branch: %v", err)
	}
	if !branchCtx.Known || branchCtx.UsedTokens != 30000 || branchCtx.RemainingPercent != 70 {
		t.Fatalf("branch context = %+v; want known=true used=30000 remaining=70", branchCtx)
	}

	// Validation error cases.
	for _, tc := range []struct {
		url  string
		want int
	}{
		{"/api/context?branch=abc", 400},
		{"/api/context?session=../bad", 400},
		{"/api/context?session=missing-session", 404},
		{"/api/context?session=" + sess.ID + "&branch=missing-branch", 404},
	} {
		rec = httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.url, nil))
		if rec.Code != tc.want {
			t.Fatalf("GET %s = %d; want %d", tc.url, rec.Code, tc.want)
		}
	}
}

func TestChatSSEEmitsContextEvent(t *testing.T) {
	dir := t.TempDir()
	srv, err := NewWithLogger(testConfig(), dir, "test", nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv.settings.providers[0].client = &fakeContextProvider{
		window: 100000,
		usage: &llm.Usage{
			InputTokens:  llm.IntPtr(19500),
			OutputTokens: llm.IntPtr(500),
		},
	}
	sess, err := srv.store.Create("SSE chat")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	// Warm the server's cached context window just like the web UI does on load.
	warm := httptest.NewRecorder()
	srv.Handler().ServeHTTP(warm, httptest.NewRequest(http.MethodGet, "/api/context?session="+sess.ID, nil))
	if warm.Code != 200 {
		t.Fatalf("warm /api/context = %d: %s", warm.Code, warm.Body.String())
	}

	req := httptest.NewRequest(http.MethodPost, "/api/sessions/"+sess.ID+"/chat", strings.NewReader(`{"prompt":"hello"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "event: context\n") {
		t.Fatalf("expected SSE context event in stream, got:\n%s", body)
	}
	if !strings.Contains(body, `"remaining_percent":80`) {
		t.Fatalf("expected remaining_percent 80 in SSE stream, got:\n%s", body)
	}
}

func TestChatSSEAutoCompactsAndPersists(t *testing.T) {
	dir := t.TempDir()
	srv, err := NewWithLogger(testConfig(), dir, "test", nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv.settings.providers[0].client = &fakeContextProvider{
		window: 16000,
		usage:  nil, // omit new usage so post-compaction estimate is verified directly
	}
	sess, err := srv.store.Create("Compact chat")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	bigTool := strings.Repeat("col1,col2,col3\n", 2500) // ~37.5KB (~9.4k tokens)
	sess.Messages = []llm.Message{
		{Role: "user", Content: "Read big.csv"},
		{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "c1", Name: "read"}}},
		{Role: "tool", ToolCallID: "c1", Name: "read", Content: bigTool},
		{Role: "assistant", Content: "Key finding: Q4 grew 22%.", Usage: &llm.Usage{
			InputTokens:  llm.IntPtr(13500),
			OutputTokens: llm.IntPtr(500),
		}},
		{Role: "user", Content: "Thanks"},
		{Role: "assistant", Content: "Anytime!"},
	}
	if err := srv.store.Save(sess); err != nil {
		t.Fatalf("save: %v", err)
	}

	// Warm cached context window (starts below 20% remaining: 14k/16k = 12%).
	warm := httptest.NewRecorder()
	srv.Handler().ServeHTTP(warm, httptest.NewRequest(http.MethodGet, "/api/context?session="+sess.ID, nil))
	if warm.Code != 200 {
		t.Fatalf("warm /api/context = %d", warm.Code)
	}
	var before contextStatus
	if err := json.Unmarshal(warm.Body.Bytes(), &before); err != nil {
		t.Fatalf("decode before: %v", err)
	}
	if before.RemainingPercent > 20 {
		t.Fatalf("expected initial remaining <= 20%%, got %+v", before)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/sessions/"+sess.ID+"/chat", strings.NewReader(`{"prompt":"Now summarize"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("chat status = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "event: compacted\n") || !strings.Contains(body, `"mode":"prune"`) {
		t.Fatalf("expected SSE compacted prune event, got:\n%s", body)
	}

	// Saved session must persist Compaction while keeping full durable Messages.
	saved, err := srv.store.Get(sess.ID)
	if err != nil {
		t.Fatalf("reload session: %v", err)
	}
	if saved.Compaction == nil || saved.Compaction.PruneUpTo == 0 {
		t.Fatalf("expected persisted Compaction, got %+v", saved.Compaction)
	}
	if len(saved.Messages) != 8 {
		t.Fatalf("expected full durable transcript (8 messages), got %d", len(saved.Messages))
	}

	// Subsequent GET /api/context must reflect reclaimed headroom.
	afterRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(afterRec, httptest.NewRequest(http.MethodGet, "/api/context?session="+sess.ID, nil))
	var after contextStatus
	if err := json.Unmarshal(afterRec.Body.Bytes(), &after); err != nil {
		t.Fatalf("decode after: %v", err)
	}
	if after.RemainingPercent <= 20 || after.RemainingPercent <= before.RemainingPercent {
		t.Fatalf("expected post-compaction remaining > 20%% and > %d%%, got %+v", before.RemainingPercent, after)
	}
}

func TestContextWindowConfigOverride(t *testing.T) {
	dir := t.TempDir()
	cfg := testConfig()
	cfg.Provider.ContextWindow = 64000
	srv, err := NewWithLogger(cfg, dir, "test", nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/context", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var got contextStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !got.Known || got.ContextWindow != 64000 || !got.Estimated {
		t.Fatalf("override context = %+v; want known=true window=64000 estimated=true", got)
	}
	if cached, ok := srv.settings.cachedContextWindow("echo", "echo"); !ok || cached != 64000 {
		t.Fatalf("cachedContextWindow = %d, %v; want 64000, true", cached, ok)
	}
}
