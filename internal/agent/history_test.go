package agent

import (
	"context"
	"encoding/json"
	"io"
	"testing"

	"github.com/DemonGiggle/qwork/internal/llm"
)

func TestSetHistoryPrependsSystem(t *testing.T) {
	p := &scriptProvider{resps: []llm.Response{{Message: llm.Message{Role: "assistant", Content: "hi"}}}}
	a := New(p, "m", &stubToolset{}, io.Discard, 5, "sys-x")
	a.SetHistory([]llm.Message{{Role: "user", Content: "hello"}})
	msgs := a.Messages()
	if len(msgs) != 2 || msgs[0].Role != "system" || msgs[0].Content != "sys-x" {
		t.Fatalf("msgs = %+v", msgs)
	}
	if _, err := a.Run(context.Background(), "again"); err != nil {
		t.Fatal(err)
	}
	// history + new user + assistant = 4 (system + old user + new user + reply).
	if got := len(a.Messages()); got != 4 {
		t.Fatalf("len = %d, msgs=%+v", got, a.Messages())
	}
}

func TestSetHistoryKeepsGivenSystem(t *testing.T) {
	a := New(&scriptProvider{}, "m", &stubToolset{}, nil, 5, "default")
	a.SetHistory([]llm.Message{
		{Role: "system", Content: "custom"},
		{Role: "user", Content: "hi"},
	})
	if got := a.Messages()[0].Content; got != "custom" {
		t.Fatalf("system = %q", got)
	}
}

func TestSetHistoryEmpty(t *testing.T) {
	a := New(&scriptProvider{}, "m", &stubToolset{}, nil, 5, "s")
	a.SetHistory(nil)
	if msgs := a.Messages(); len(msgs) != 1 || msgs[0].Role != "system" {
		t.Fatalf("msgs = %+v", msgs)
	}
}

func TestToolObserverCalled(t *testing.T) {
	p := &scriptProvider{resps: []llm.Response{
		{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{
			{ID: "c1", Name: "read", Arguments: json.RawMessage(`{"path":"a"}`)},
		}}},
		{Message: llm.Message{Role: "assistant", Content: "done"}},
	}}
	ts := &stubToolset{schemas: []llm.Tool{testTool("read")}}
	a := New(p, "m", ts, io.Discard, 5, "")
	var started, ended int
	a.SetToolObserver(
		func(tc llm.ToolCall) { started++ },
		func(tc llm.ToolCall, res llm.ToolResult) { ended++ },
	)
	if _, err := a.Run(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
	if started != 1 || ended != 1 {
		t.Fatalf("started=%d ended=%d", started, ended)
	}
}
