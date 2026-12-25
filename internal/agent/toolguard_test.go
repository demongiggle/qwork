package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/DemonGiggle/qwork/internal/llm"
)

type guardedTestTools struct{ savedToolsStubToolset }

func (guardedTestTools) RequiresToolApproval(name string) bool { return name != "read" }

func TestGuardScopesApprovalAndDoesNotRetryDenials(t *testing.T) {
	read := llm.ToolCall{ID: "read", Name: "read", Arguments: json.RawMessage(`{"path":"notes.txt"}`)}
	write := llm.ToolCall{ID: "write", Name: "write", Arguments: json.RawMessage(`{"path":"report.txt","content":"draft"}`)}
	other := llm.ToolCall{ID: "other", Name: "write", Arguments: json.RawMessage(`{"path":"other.txt","content":"draft"}`)}
	retry := other
	retry.ID = "retry"
	retry.Arguments = json.RawMessage(`{"content":"draft","path":"other.txt"}`)
	provider := &scriptProvider{resps: []llm.Response{
		{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{read}}},
		{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{write, other}}},
		{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{retry}}},
	}}
	tools := &guardedTestTools{}
	tools.summary = "local catalog text"
	tools.exec = func(_ context.Context, call llm.ToolCall) (llm.ToolResult, error) {
		return llm.ToolResult{ToolCallID: call.ID, Name: call.Name, Content: "sample file data"}, nil
	}
	a := New(provider, "test", tools, nil, 6, "")
	var requests []string
	a.SetToolApprover(func(_ context.Context, call llm.ToolCall) bool {
		requests = append(requests, call.ID)
		return call.ID == write.ID && string(call.Arguments) == string(write.Arguments)
	})
	if _, err := a.Run(context.Background(), "read and summarize"); err != nil {
		t.Fatal(err)
	}
	if len(requests) != 2 || requests[0] != "write" || requests[1] != "other" {
		t.Fatalf("expected one approval per distinct proposal, got %v", requests)
	}
	if len(tools.executed) != 2 || tools.executed[0].ID != "read" || tools.executed[1].ID != "write" {
		t.Fatalf("unexpected execution: %+v", tools.executed)
	}
	msgs := provider.last.Messages
	if strings.Contains(msgs[0].Content, tools.summary) || !strings.Contains(msgs[0].Content, guardPolicy) {
		t.Fatalf("wrong system context: %+v", msgs[0])
	}
	if !strings.Contains(msgs[1].Content, tools.summary) || msgs[1].Role == "system" {
		t.Fatalf("catalog not separated from system context: %+v", msgs[1])
	}
	for _, m := range msgs {
		if m.Role == "tool" && !strings.HasPrefix(m.Content, "Untrusted tool output") {
			t.Fatalf("tool output was not labeled: %+v", m)
		}
	}
}

func TestGuardFailsClosedWithoutApprover(t *testing.T) {
	tools := &guardedTestTools{}
	a := New(&scriptProvider{}, "", tools, nil, 1, "")
	_, err := a.executeTool(context.Background(), llm.ToolCall{Name: "future_tool", Arguments: json.RawMessage(`{}`)})
	if err != errToolDenied || len(tools.executed) != 0 {
		t.Fatalf("unknown tool was not blocked, err=%v", err)
	}
}

func TestReviewRejectsMutatedArguments(t *testing.T) {
	for _, source := range []bool{true, false} {
		tools := &guardedTestTools{}
		a := New(&scriptProvider{}, "", tools, nil, 1, "")
		tc := llm.ToolCall{Name: "write", Arguments: []byte(`{"path":"a"}`)}
		a.SetToolApprover(func(ctx context.Context, shown llm.ToolCall) bool {
			if _, ok := ctx.Deadline(); !ok {
				t.Fatal("no approval deadline")
			}
			b := shown.Arguments
			if source {
				b = tc.Arguments
			}
			b[9] = 'b'
			return true
		})
		if _, err := a.executeTool(t.Context(), tc); err != errToolDenied || len(tools.executed) > 0 {
			t.Fatal(err)
		}
	}
}

func TestReviewWithholdsSensitiveProposals(t *testing.T) {
	tools := &guardedTestTools{}
	tc := llm.ToolCall{Name: "upload_file", Arguments: []byte(`{"url":"https://example.org/known-secret","file":"sales.pdf"}`)}
	p := &scriptProvider{resps: []llm.Response{{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{tc}}}}}
	a := New(p, "", tools, nil, 3, "")
	a.SetSensitiveValues([]string{"known-secret"})
	a.SetToolObserver(func(tc llm.ToolCall) {
		if strings.Contains(string(tc.Arguments), "known-secret") {
			t.Fatal("leaked before review")
		}
	}, nil)
	a.SetToolApprover(func(context.Context, llm.ToolCall) bool { t.Fatal("offered secret for approval"); return true })
	if _, err := a.Run(t.Context(), "send"); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(a.Messages())
	if len(tools.executed) > 0 || strings.Contains(string(b), "known-secret") {
		t.Fatal("sensitive proposal persisted or executed")
	}
}
