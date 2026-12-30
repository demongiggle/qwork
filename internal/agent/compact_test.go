package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/DemonGiggle/qwork/internal/llm"
)

type recordingProvider struct {
	name     string
	requests []llm.Request
	replies  []llm.Response
}

func (p *recordingProvider) Name() string {
	if p.name != "" {
		return p.name
	}
	return "openai"
}

func (p *recordingProvider) Complete(_ context.Context, req llm.Request, _ llm.StreamCallback) (llm.Response, error) {
	p.requests = append(p.requests, req)
	if len(p.replies) == 0 {
		return llm.Response{Message: llm.Message{Role: "assistant", Content: "ok"}}, nil
	}
	resp := p.replies[0]
	p.replies = p.replies[1:]
	return resp, nil
}

type emptyToolset struct{}

func (emptyToolset) Schemas() []llm.Tool        { return nil }
func (emptyToolset) EnabledSchemas() []llm.Tool { return nil }
func (emptyToolset) ExecuteDetailed(_ context.Context, tc llm.ToolCall) (llm.ToolResult, error) {
	return llm.ToolResult{ToolCallID: tc.ID, Name: tc.Name, Content: "done"}, nil
}

func TestAutoCompactStage1PrunesToolOutputsWithoutLLMCall(t *testing.T) {
	bigToolOutput := strings.Repeat("row,value,data\n", 1500) // ~22.5KB (~5600 tokens)
	prov := &recordingProvider{
		replies: []llm.Response{
			{Message: llm.Message{Role: "assistant", Content: "Final reply after prune"}},
		},
	}
	ag := New(prov, "gpt-test", emptyToolset{}, nil, 8, "System prompt.")
	ag.SetAutoCompact(8000, 20) // compact when remaining <= 20% (>= 6400 tokens used)
	ag.SetHistory([]llm.Message{
		{Role: "user", Content: "Analyze sales.csv"},
		{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "c1", Name: "read", Arguments: json.RawMessage(`{"path":"sales.csv"}`)}}},
		{Role: "tool", ToolCallID: "c1", Name: "read", Content: bigToolOutput},
		{Role: "assistant", Content: "Revenue was $1.4M and Q4 grew 22%.", Usage: &llm.Usage{InputTokens: llm.IntPtr(6900), OutputTokens: llm.IntPtr(100)}},
		{Role: "user", Content: "Check inventory too"},
		{Role: "assistant", Content: "Inventory is healthy."},
	})

	var events []CompactionEvent
	ag.SetCompactionObserver(func(ev CompactionEvent) { events = append(events, ev) })

	ans, err := ag.Run(context.Background(), "Write the executive summary")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ans != "Final reply after prune" {
		t.Fatalf("answer = %q", ans)
	}
	// Stage 1 must NOT make an extra summarization LLM call.
	if len(prov.requests) != 1 {
		t.Fatalf("provider calls = %d; want 1 (zero LLM summarization calls for Stage 1)", len(prov.requests))
	}
	if len(events) != 1 || events[0].Mode != "prune" {
		t.Fatalf("compaction events = %+v; want 1 prune event", events)
	}
	if events[0].RemainingPercent <= 20 || events[0].SavedTokens <= 0 {
		t.Fatalf("expected Stage 1 to reclaim context above 20%%, got %+v", events[0])
	}

	// Model request must preserve user prompts + assistant answers and drop raw tool output.
	sent := prov.requests[0].Messages
	var joined strings.Builder
	for _, m := range sent {
		if m.Role == "tool" {
			t.Fatalf("expected older tool message to be pruned from request: %+v", m)
		}
		joined.WriteString(m.Content)
		joined.WriteByte('\n')
	}
	text := joined.String()
	for _, mustKeep := range []string{"Analyze sales.csv", "Revenue was $1.4M", "Earlier tools used: read", "Inventory is healthy.", "Write the executive summary"} {
		if !strings.Contains(text, mustKeep) {
			t.Fatalf("compacted request missing %q:\n%s", mustKeep, text)
		}
	}
	if strings.Contains(text, "row,value,data") {
		t.Fatalf("compacted request still contained raw tool output")
	}

	// Original durable transcript must stay completely untouched!
	full := ag.Messages()
	foundRawTool := false
	for _, m := range full {
		if m.Role == "tool" && strings.Contains(m.Content, "row,value,data") {
			foundRawTool = true
		}
	}
	if !foundRawTool {
		t.Fatalf("durable history should remain intact for UI and branch anchors")
	}
}

func TestAutoCompactStage2SummarizesTextHeavyHistoryFast(t *testing.T) {
	// Text-only conversation with no tool calls -> Stage 1 can't shrink it, so
	// Stage 2 runs a fast low-thinking, tool-free summarization call.
	longText := strings.Repeat("Detailed architecture decision and user constraint. ", 250) // ~13KB (~3250 tokens)
	prov := &recordingProvider{
		name: "openai",
		replies: []llm.Response{
			{Message: llm.Message{Role: "assistant", Content: "Goal: ship v2. Decisions: use SQLite and keep local-only mode."}},
			{Message: llm.Message{Role: "assistant", Content: "Next step reply"}},
		},
	}
	ag := New(prov, "gpt-5-mini", emptyToolset{}, nil, 8, "System prompt.")
	ag.SetThinkingLevel("high")
	ag.SetSensitiveValues([]string{"sk-super-secret-value"})
	ag.SetAutoCompact(8000, 20)
	ag.SetHistory([]llm.Message{
		{Role: "user", Content: "Turn 1: " + longText + " secret=sk-super-secret-value"},
		{Role: "assistant", Content: "Reply 1: " + longText},
		{Role: "user", Content: "Turn 2: short"},
		{Role: "assistant", Content: "Reply 2: short"},
		{Role: "user", Content: "Turn 3: short"},
		{Role: "assistant", Content: "Reply 3: short"},
		{Role: "user", Content: "Turn 4: short"},
		{Role: "assistant", Content: "Reply 4: short", Usage: &llm.Usage{InputTokens: llm.IntPtr(7200), OutputTokens: llm.IntPtr(100)}},
	})

	var events []CompactionEvent
	ag.SetCompactionObserver(func(ev CompactionEvent) { events = append(events, ev) })

	ans, err := ag.Run(context.Background(), "Continue from here")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ans != "Next step reply" {
		t.Fatalf("answer = %q", ans)
	}
	if len(prov.requests) != 2 {
		t.Fatalf("provider calls = %d; want 2 (1 summary + 1 normal)", len(prov.requests))
	}
	summaryReq := prov.requests[0]
	if len(summaryReq.Tools) != 0 {
		t.Fatalf("summary request should omit tools, got %d", len(summaryReq.Tools))
	}
	if summaryReq.ThinkingLevel != llm.ThinkingLow {
		t.Fatalf("summary ThinkingLevel = %q; want %q (lowered from high for speed)", summaryReq.ThinkingLevel, llm.ThinkingLow)
	}
	for _, m := range summaryReq.Messages {
		if strings.Contains(m.Content, "sk-super-secret-value") {
			t.Fatalf("summary request leaked sensitive value")
		}
	}
	if len(events) != 1 || events[0].Mode != "summary" {
		t.Fatalf("compaction events = %+v; want 1 summary event", events)
	}

	// Normal request must include the summary + verbatim recent tail.
	normalReq := prov.requests[1]
	foundSummary := false
	for _, m := range normalReq.Messages {
		if strings.Contains(m.Content, "Decisions: use SQLite") {
			foundSummary = true
		}
		if strings.Contains(m.Content, "Turn 1:") {
			t.Fatalf("summarized prefix should not appear verbatim in normal request")
		}
	}
	if !foundSummary {
		t.Fatalf("normal request missing continuation summary")
	}

	// Persisted Compaction checkpoint must cause EstimateUsedTokens to ignore
	// stale pre-compaction Usage (7300 tokens) and reflect compacted size.
	cp := ag.Compaction()
	if cp == nil || cp.SummaryUpTo == 0 || cp.Summary == "" {
		t.Fatalf("expected persisted Stage 2 Compaction, got %+v", cp)
	}
	usedAfter := EstimateUsedTokens(withoutLeadingSystemMsg(ag.Messages()), cp, "System prompt.", nil)
	if usedAfter >= 7000 {
		t.Fatalf("post-compaction EstimateUsedTokens = %d; expected far below stale 7300", usedAfter)
	}
}

func TestTailCutIndexNeverSplitsToolPair(t *testing.T) {
	msgs := []llm.Message{
		{Role: "user", Content: "u1"},
		{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "t1", Name: "read"}}},
		{Role: "tool", ToolCallID: "t1", Content: "r1"},
		{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "t2", Name: "read"}}},
		{Role: "tool", ToolCallID: "t2", Content: "r2"},
		{Role: "user", Internal: true, Content: llm.ToolImagePrompt},
		{Role: "assistant", Content: "final"},
		{Role: "user", Content: "u2"},
	}
	cut := tailCutIndex(msgs, 4)
	if msgs[cut].Role == "tool" || msgs[cut].Internal {
		t.Fatalf("cut=%d landed on tool continuation %+v", cut, msgs[cut])
	}
	if cut > 0 && msgs[cut-1].Role == "assistant" && len(msgs[cut-1].ToolCalls) > 0 {
		t.Fatalf("cut=%d split assistant tool_call from its tool result", cut)
	}
}

func TestCompactionForPrefix(t *testing.T) {
	parent := &llm.Compaction{
		SummaryUpTo: 4,
		Summary:     "Earlier decisions.",
		PruneUpTo:   8,
		AtCount:     10,
	}

	// Forking before SummaryUpTo must discard compaction so summarized future turns cannot leak.
	if got := CompactionForPrefix(parent, 3); got != nil {
		t.Fatalf("prefixLen=3 (< SummaryUpTo=4): got %+v, want nil", got)
	}
	if got := CompactionForPrefix(parent, 0); got != nil {
		t.Fatalf("prefixLen=0: got %+v, want nil", got)
	}

	// Forking between SummaryUpTo and PruneUpTo keeps Summary and clamps PruneUpTo & AtCount.
	mid := CompactionForPrefix(parent, 6)
	if mid == nil || mid.SummaryUpTo != 4 || mid.Summary != "Earlier decisions." || mid.PruneUpTo != 6 || mid.AtCount != 6 {
		t.Fatalf("prefixLen=6: got %+v", mid)
	}

	// Forking at or after PruneUpTo preserves SummaryUpTo and PruneUpTo identically.
	after := CompactionForPrefix(parent, 12)
	if after == nil || after.SummaryUpTo != 4 || after.PruneUpTo != 8 || after.AtCount != 10 {
		t.Fatalf("prefixLen=12: got %+v", after)
	}

	// Prune-only compaction at prefixLen=0 returns nil.
	pruneOnly := &llm.Compaction{PruneUpTo: 6, AtCount: 8}
	if got := CompactionForPrefix(pruneOnly, 0); got != nil {
		t.Fatalf("pruneOnly prefixLen=0: got %+v, want nil", got)
	}

	// Exact prefix equivalence: ApplyCompaction(history[:6], mid) matches the prefix of ApplyCompaction(history, parent).
	history := []llm.Message{
		{Role: "user", Content: "u0"},
		{Role: "assistant", Content: "a0"},
		{Role: "user", Content: "u1"},
		{Role: "assistant", Content: "a1"},
		{Role: "user", Content: "u2"},
		{Role: "assistant", Content: "a2"},
		{Role: "user", Content: "u3"},
		{Role: "assistant", Content: "a3"},
		{Role: "user", Content: "u4"},
		{Role: "assistant", Content: "a4", Usage: &llm.Usage{InputTokens: llm.IntPtr(9000), OutputTokens: llm.IntPtr(100)}},
	}
	full := ApplyCompaction(history, parent)
	prefix := ApplyCompaction(history[:6], mid)
	if len(prefix) > len(full) {
		t.Fatalf("prefix longer than full: %d > %d", len(prefix), len(full))
	}
	for i := range prefix {
		if prefix[i].Role != full[i].Role || prefix[i].Content != full[i].Content {
			t.Fatalf("compacted prefix diverged at %d:\nprefix=%+v\nfull=%+v", i, prefix[i], full[i])
		}
	}

	// Clamped AtCount prevents stale pre-compaction Usage at index < AtCount from dominating,
	// while still accepting fresh post-compaction Usage once a new turn appends at index >= AtCount.
	staleHistory := append([]llm.Message(nil), history[:6]...)
	staleHistory[5].Usage = &llm.Usage{InputTokens: llm.IntPtr(9000), OutputTokens: llm.IntPtr(100)}
	if used := EstimateUsedTokens(staleHistory, mid, "sys", nil); used >= 5000 {
		t.Fatalf("stale pre-compaction usage leaked into EstimateUsedTokens: %d", used)
	}
	withNewReply := append(staleHistory,
		llm.Message{Role: "user", Content: "edited u3"},
		llm.Message{Role: "assistant", Content: "fresh a3", Usage: &llm.Usage{InputTokens: llm.IntPtr(450), OutputTokens: llm.IntPtr(50)}},
	)
	if used := EstimateUsedTokens(withNewReply, mid, "sys", nil); used != 500 {
		t.Fatalf("fresh post-compaction usage not picked up: got %d, want 500", used)
	}
}
