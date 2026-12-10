package llm

import (
	"context"
	"testing"
)

func TestEchoBasic(t *testing.T) {
	var got string
	resp, err := EchoProvider{}.Complete(context.Background(),
		Request{Model: "echo", Messages: []Message{{Role: "user", Content: "hello"}}},
		func(d string) { got += d })
	if err != nil {
		t.Fatal(err)
	}
	if resp.Message.Content != "echo: hello" {
		t.Fatalf("content = %q", resp.Message.Content)
	}
	if got != "echo: hello" {
		t.Fatalf("stream = %q", got)
	}
	if (EchoProvider{}).Name() != "echo" {
		t.Fatalf("name = %q", (EchoProvider{}).Name())
	}
}

func TestEchoEmpty(t *testing.T) {
	resp, err := EchoProvider{}.Complete(context.Background(), Request{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Message.Content == "" {
		t.Fatal("empty prompt should still answer")
	}
}

func TestEchoSummarizesToolResult(t *testing.T) {
	resp, err := EchoProvider{}.Complete(context.Background(), Request{Messages: []Message{
		{Role: "user", Content: "read it"},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "1", Name: "read"}}},
		{Role: "tool", Content: "file-data", ToolCallID: "1"},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Message.Content == "" {
		t.Fatal("should summarize tool result")
	}
}
