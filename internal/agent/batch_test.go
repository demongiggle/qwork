package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DemonGiggle/qwork/internal/llm"
)

type parallelTools struct {
	stubToolset
	started chan string
	release chan struct{}
}

func (p *parallelTools) ParallelRead(name string) bool         { return name == "read" || name == "gated" }
func (p *parallelTools) RequiresToolApproval(name string) bool { return name == "gated" }
func (p *parallelTools) ExecuteDetailed(ctx context.Context, tc llm.ToolCall) (llm.ToolResult, error) {
	p.started <- tc.ID
	if tc.Name == "read" {
		select {
		case <-p.release:
		case <-ctx.Done():
			return llm.ToolResult{}, ctx.Err()
		}
	}
	return llm.ToolResult{Name: tc.Name, ToolCallID: tc.ID, Content: tc.ID}, nil
}

func TestParallelReadsPreserveOrderAndBarriers(t *testing.T) {
	calls := []llm.ToolCall{{ID: "a", Name: "read"}, {ID: "b", Name: "read"}, {ID: "c", Name: "write"}, {ID: "d", Name: "read"}}
	p := &scriptProvider{resps: []llm.Response{{Message: llm.Message{Role: "assistant", ToolCalls: calls}}}}
	ts := &parallelTools{started: make(chan string, 4), release: make(chan struct{})}
	a := New(p, "test", ts, nil, 3, "")
	if a.batchSize([]llm.ToolCall{{Name: "read"}, {Name: "gated"}}) != 1 || a.batchSize([]llm.ToolCall{{Name: "gated"}, {Name: "read"}}) != 1 {
		t.Fatal("approval barrier lost")
	}
	var events strings.Builder
	a.SetToolObserver(func(tc llm.ToolCall) { events.WriteString("+" + tc.ID) }, func(tc llm.ToolCall, _ llm.ToolResult) { events.WriteString("-" + tc.ID) })
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := a.Run(ctx, "go"); done <- err }()
	for range 2 {
		select {
		case id := <-ts.started:
			if id != "a" && id != "b" {
				t.Fatalf("out of order: %s", id)
			}
		case <-ctx.Done():
			t.Fatal("reads did not overlap")
		}
	}
	close(ts.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if events.String() != "+a+b-a-b+c-c+d-d" {
		t.Fatal(events.String())
	}
	for i, tc := range calls {
		if got := p.last.Messages[3+i]; got.ToolCallID != tc.ID || !strings.HasSuffix(got.Content, tc.ID) {
			t.Fatalf("incorrect tool result %+v", got)
		}
	}
}
