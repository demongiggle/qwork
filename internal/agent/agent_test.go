package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/DemonGiggle/qwork/internal/llm"
)

// scriptProvider replays queued responses.
type scriptProvider struct {
	resps []llm.Response
	err   error
	calls int
	last  llm.Request
}

func (s *scriptProvider) Name() string { return "script" }
func (s *scriptProvider) Complete(_ context.Context, req llm.Request, onText llm.StreamCallback) (llm.Response, error) {
	s.calls++
	s.last = req
	if s.err != nil {
		return llm.Response{}, s.err
	}
	if len(s.resps) == 0 {
		return llm.Response{Message: llm.Message{Role: "assistant", Content: "done"}}, nil
	}
	r := s.resps[0]
	s.resps = s.resps[1:]
	if onText != nil && r.Message.Content != "" {
		onText(r.Message.Content)
	}
	return r, nil
}

type validProvider struct {
	scriptProvider
	validateErr error
}

func (v *validProvider) ValidateModel(model string) error { return v.validateErr }

// stubToolset is a configurable Toolset for loop tests.
type stubToolset struct {
	schemas  []llm.Tool
	exec     func(ctx context.Context, tc llm.ToolCall) (llm.ToolResult, error)
	executed []llm.ToolCall
}

func (s *stubToolset) Schemas() []llm.Tool        { return s.schemas }
func (s *stubToolset) EnabledSchemas() []llm.Tool { return s.schemas }
func (s *stubToolset) ExecuteDetailed(ctx context.Context, tc llm.ToolCall) (llm.ToolResult, error) {
	s.executed = append(s.executed, tc)
	if s.exec != nil {
		return s.exec(ctx, tc)
	}
	return llm.ToolResult{ToolCallID: tc.ID, Name: tc.Name, Content: "ok"}, nil
}

func testTool(name string) llm.Tool {
	return llm.Tool{Name: name, Description: "test", Parameters: map[string]any{"type": "object"}}
}

func TestNewDefaults(t *testing.T) {
	a := New(&scriptProvider{}, "", &stubToolset{}, nil, 0, "")
	if a.MaxSteps() != 32 {
		t.Fatalf("MaxSteps = %d", a.MaxSteps())
	}
	msgs := a.Messages()
	if len(msgs) != 1 || msgs[0].Role != "system" || msgs[0].Content == "" {
		t.Fatalf("initial messages = %+v", msgs)
	}
}

func TestSetMaxSteps(t *testing.T) {
	a := New(&scriptProvider{}, "m", &stubToolset{}, nil, 5, "sys")
	a.SetMaxSteps(7)
	if a.MaxSteps() != 7 {
		t.Fatalf("MaxSteps = %d", a.MaxSteps())
	}
	a.SetMaxSteps(0) // ignored
	if a.MaxSteps() != 7 {
		t.Fatalf("SetMaxSteps(0) should be ignored, got %d", a.MaxSteps())
	}
}

func TestResetKeepsSettings(t *testing.T) {
	p := &scriptProvider{resps: []llm.Response{{Message: llm.Message{Role: "assistant", Content: "hi"}}}}
	ts := &stubToolset{}
	a := New(p, "m", ts, nil, 5, "custom sys")
	if _, err := a.Run(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if a.LastResponse() != "hi" {
		t.Fatalf("LastResponse = %q", a.LastResponse())
	}
	a.Reset()
	if a.LastResponse() != "" {
		t.Fatalf("Reset should clear LastResponse")
	}
	msgs := a.Messages()
	if len(msgs) != 1 || msgs[0].Content != "custom sys" {
		t.Fatalf("Reset messages = %+v", msgs)
	}
}

func TestMessagesReturnsCopy(t *testing.T) {
	a := New(&scriptProvider{}, "m", &stubToolset{}, nil, 5, "")
	msgs := a.Messages()
	msgs[0].Content = "mutated"
	if a.Messages()[0].Content == "mutated" {
		t.Fatal("Messages should return a copy")
	}
}

func TestRunEchoNoTools(t *testing.T) {
	p := &scriptProvider{resps: []llm.Response{{Message: llm.Message{Role: "assistant", Content: "hello back"}}}}
	a := New(p, "m", &stubToolset{schemas: []llm.Tool{testTool("read")}}, io.Discard, 5, "")
	out, err := a.Run(context.Background(), "hi")
	if err != nil || out != "hello back" {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if len(p.last.Tools) != 1 {
		t.Fatalf("tools not passed: %+v", p.last)
	}
}

func TestRunToolLoop(t *testing.T) {
	p := &scriptProvider{resps: []llm.Response{
		{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{
			{ID: "c1", Name: "read", Arguments: json.RawMessage(`{"path":"a.txt"}`)},
		}}},
		{Message: llm.Message{Role: "assistant", Content: "final answer"}},
	}}
	ts := &stubToolset{schemas: []llm.Tool{testTool("read")}}
	ts.exec = func(_ context.Context, tc llm.ToolCall) (llm.ToolResult, error) {
		return llm.ToolResult{ToolCallID: tc.ID, Name: tc.Name, Content: "file-content"}, nil
	}
	a := New(p, "m", ts, io.Discard, 5, "")
	out, err := a.Run(context.Background(), "read it")
	if err != nil || out != "final answer" {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if len(ts.executed) != 1 {
		t.Fatalf("executed = %d", len(ts.executed))
	}
	foundTool := false
	for _, m := range a.Messages() {
		if m.Role == "tool" && m.Content == "file-content" {
			foundTool = true
		}
	}
	if !foundTool {
		t.Fatal("tool result message missing")
	}
}

func TestRunBackfillsEmptyToolID(t *testing.T) {
	p := &scriptProvider{resps: []llm.Response{
		{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{
			{Name: "read", Arguments: json.RawMessage(`{}`)},
		}}},
		{Message: llm.Message{Role: "assistant", Content: "done"}},
	}}
	ts := &stubToolset{schemas: []llm.Tool{testTool("read")}}
	a := New(p, "m", ts, io.Discard, 5, "")
	if _, err := a.Run(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
	if ts.executed[0].ID == "" {
		t.Fatal("empty tool ID should be backfilled")
	}
	if !strings.HasPrefix(ts.executed[0].ID, "call_") {
		t.Fatalf("backfilled ID = %q", ts.executed[0].ID)
	}
}

func TestRunIdenticalGuard(t *testing.T) {
	mk := func() llm.Response {
		return llm.Response{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{
			{ID: "", Name: "read", Arguments: json.RawMessage(`{"path":"same.txt"}`)},
		}}}
	}
	// More turns than the guard allows; loop must abort, not run forever.
	p := &scriptProvider{resps: []llm.Response{mk(), mk(), mk(), mk(), mk(), mk()}}
	ts := &stubToolset{schemas: []llm.Tool{testTool("read")}}
	a := New(p, "m", ts, io.Discard, 10, "")
	_, err := a.Run(context.Background(), "loop")
	if err == nil || !strings.Contains(err.Error(), "identical") {
		t.Fatalf("want identical-guard error, got %v", err)
	}
	if len(ts.executed) != 3 {
		t.Fatalf("guard should stop after 3 identical calls, got %d", len(ts.executed))
	}
}

func TestRunIdenticalGuardKeyOrderInsensitive(t *testing.T) {
	p := &scriptProvider{resps: []llm.Response{
		{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{
			{ID: "1", Name: "read", Arguments: json.RawMessage(`{"b":2,"a":1}`)},
		}}},
		{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{
			{ID: "2", Name: "read", Arguments: json.RawMessage(`{"a":1,"b":2}`)},
		}}},
		{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{
			{ID: "3", Name: "read", Arguments: json.RawMessage(`{"a":1,"b":2}`)},
		}}},
		{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{
			{ID: "4", Name: "read", Arguments: json.RawMessage(`{"b":2,"a":1}`)},
		}}},
		{Message: llm.Message{Role: "assistant", Content: "unreached"}},
	}}
	ts := &stubToolset{schemas: []llm.Tool{testTool("read")}}
	a := New(p, "m", ts, io.Discard, 10, "")
	_, err := a.Run(context.Background(), "x")
	if err == nil || !strings.Contains(err.Error(), "identical") {
		t.Fatalf("key order should not bypass guard, got %v", err)
	}
}

func TestRunMaxStepsExceeded(t *testing.T) {
	p := &scriptProvider{resps: []llm.Response{
		{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{
			{ID: "1", Name: "read", Arguments: json.RawMessage(`{"path":"1"}`)},
		}}},
		{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{
			{ID: "2", Name: "read", Arguments: json.RawMessage(`{"path":"2"}`)},
		}}},
	}}
	ts := &stubToolset{schemas: []llm.Tool{testTool("read")}}
	a := New(p, "m", ts, io.Discard, 2, "")
	_, err := a.Run(context.Background(), "x")
	if err == nil || !strings.Contains(err.Error(), "max 2") {
		t.Fatalf("want max-steps error, got %v", err)
	}
}

func TestRunContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a := New(&scriptProvider{}, "m", &stubToolset{}, io.Discard, 5, "")
	if _, err := a.Run(ctx, "x"); !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}

func TestRunProviderError(t *testing.T) {
	p := &scriptProvider{err: fmt.Errorf("boom")}
	a := New(p, "m", &stubToolset{}, io.Discard, 5, "")
	if _, err := a.Run(context.Background(), "x"); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("want boom, got %v", err)
	}
}

func TestRunModelValidator(t *testing.T) {
	p := &validProvider{validateErr: fmt.Errorf("bad model")}
	a := New(p, "nope", &stubToolset{}, io.Discard, 5, "")
	if _, err := a.Run(context.Background(), "x"); err == nil || !strings.Contains(err.Error(), "bad model") {
		t.Fatalf("want validator error, got %v", err)
	}
}

func TestRunToolErrorBecomesToolMessage(t *testing.T) {
	p := &scriptProvider{resps: []llm.Response{
		{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{
			{ID: "c1", Name: "read", Arguments: json.RawMessage(`{}`)},
		}}},
		{Message: llm.Message{Role: "assistant", Content: "recovered"}},
	}}
	ts := &stubToolset{schemas: []llm.Tool{testTool("read")}}
	ts.exec = func(_ context.Context, tc llm.ToolCall) (llm.ToolResult, error) {
		return llm.ToolResult{}, fmt.Errorf("disk fail")
	}
	a := New(p, "m", ts, io.Discard, 5, "")
	out, err := a.Run(context.Background(), "x")
	if err != nil || out != "recovered" {
		t.Fatalf("out=%q err=%v", out, err)
	}
	msgs := a.Messages()
	found := false
	for _, m := range msgs {
		if m.Role == "tool" && strings.Contains(m.Content, "disk fail") {
			found = true
		}
	}
	if !found {
		t.Fatalf("tool error not fed back: %+v", msgs)
	}
}
