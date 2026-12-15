package agent

import (
	"context"
	"testing"

	"github.com/DemonGiggle/qwork/internal/llm"
)

func TestSteerDuringToolBatch(t *testing.T) {
	p := &scriptProvider{resps: []llm.Response{{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{
		{ID: "one", Name: "read"}, {ID: "two", Name: "write"},
	}}}}}
	tools := &stubToolset{}
	a := NewWithDefaultSystem(p, "test", tools, nil, 2)
	var applied string
	queue := a.EnableSteering(func(prompt string) { applied = prompt })
	tools.exec = func(_ context.Context, tc llm.ToolCall) (llm.ToolResult, error) {
		if !queue.Queue("change course") {
			t.Fatal("instruction rejected")
		}
		return llm.ToolResult{ToolCallID: tc.ID, Name: tc.Name, Content: "ok"}, nil
	}
	if _, err := a.Run(context.Background(), "start"); err != nil {
		t.Fatal(err)
	}
	if len(tools.executed) != 1 || applied != "change course" || queue.Queue("too late") {
		t.Fatal(tools.executed, applied)
	}
	msgs := p.last.Messages
	tail := msgs[len(msgs)-3:]
	if tail[0].ToolCallID != "one" || tail[1].ToolCallID != "two" || tail[1].Role != "tool" || tail[2].Role != "user" || tail[2].Content != applied {
		t.Fatal(tail)
	}
}

func TestSteerDismissesPendingApproval(t *testing.T) {
	call := llm.ToolCall{ID: "one", Name: "write", Arguments: []byte(`{}`)}
	p := &scriptProvider{resps: []llm.Response{{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{call}}}}}
	tools := &guardedTestTools{}
	a := NewWithDefaultSystem(p, "test", tools, nil, 3)
	applied := false
	queue := a.EnableSteering(func(string) { applied = true })
	a.SetToolApprover(func(ctx context.Context, _ llm.ToolCall) bool {
		if !queue.Queue("only summarize") || ctx.Err() == nil {
			t.Fatal("approval still active")
		}
		return true // Even a concurrent approval cannot revive the proposal.
	})
	if _, err := a.Run(context.Background(), "start"); err != nil {
		t.Fatal(err)
	}
	if len(tools.executed) != 0 || !applied {
		t.Fatal(tools.executed, applied)
	}
}
