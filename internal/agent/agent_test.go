package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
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

func TestRunCarriesToolImagesToNextModelTurn(t *testing.T) {
	p := &scriptProvider{resps: []llm.Response{
		{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{
			{ID: "c1", Name: "view_image", Arguments: json.RawMessage(`{"path":"pixel.png"}`)},
		}}},
		{Message: llm.Message{Role: "assistant", Content: "seen"}},
	}}
	ts := &stubToolset{schemas: []llm.Tool{testTool("view_image")}}
	ts.exec = func(_ context.Context, tc llm.ToolCall) (llm.ToolResult, error) {
		return llm.ToolResult{ToolCallID: tc.ID, Name: tc.Name, Content: "Loaded image", Images: []llm.Image{{MediaType: "image/png", Data: []byte{1, 2, 3}}}}, nil
	}
	a := New(p, "m", ts, io.Discard, 5, "")
	if _, err := a.Run(context.Background(), "look"); err != nil {
		t.Fatal(err)
	}
	var carried *llm.Message
	for i := range p.last.Messages {
		if p.last.Messages[i].Role == "user" && len(p.last.Messages[i].Images) > 0 {
			carried = &p.last.Messages[i]
		}
	}
	if carried == nil || !carried.Internal || carried.Content != "Image data loaded by the requested tool calls." || carried.Images[0].MediaType != "image/png" {
		t.Fatalf("request did not carry image: %+v", p.last.Messages)
	}

	msgs := a.Messages()
	found := false
	for _, msg := range msgs {
		if len(msg.Images) == 1 && msg.Images[0].MediaType == "image/png" {
			found = true
		}
	}
	if !found {
		t.Fatalf("conversation missing image message: %+v", msgs)
	}
	// Messages returns a deep copy of image bytes.
	for i := range msgs {
		if len(msgs[i].Images) > 0 {
			msgs[i].Images[0].Data[0] = 99
		}
	}
	for _, msg := range a.Messages() {
		if len(msg.Images) > 0 && msg.Images[0].Data[0] != 1 {
			t.Fatal("image data was not copied")
		}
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
	// Repeated attempts stay blocked while the model can still finish.
	p := &scriptProvider{resps: []llm.Response{mk(), mk(), mk(), mk(), mk(), mk()}}
	ts := &stubToolset{schemas: []llm.Tool{testTool("read")}}
	a := New(p, "m", ts, io.Discard, 10, "")
	answer, err := a.Run(context.Background(), "loop")
	if err != nil || answer != "done" {
		t.Fatalf("expected recovery, got %q, %v", answer, err)
	}
	msgs := p.last.Messages
	if result := msgs[len(msgs)-1]; result.Role != "tool" || result.ToolCallID != "call_6_1" || !strings.Contains(result.Content, "3 consecutive calls") {
		t.Fatalf("expected a warning for the sixth call, got %+v", result)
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
		{Message: llm.Message{Role: "assistant", Content: "recovered"}},
	}}
	ts := &stubToolset{schemas: []llm.Tool{testTool("read")}}
	a := New(p, "m", ts, io.Discard, 10, "")
	answer, err := a.Run(context.Background(), "x")
	if err != nil || answer != "recovered" || len(ts.executed) != 3 {
		t.Fatalf("expected recovery after 3 executions, got %q, %v, %d executions", answer, err, len(ts.executed))
	}
}

func TestRunIdenticalGuardResetsAfterWrite(t *testing.T) {
	p := &scriptProvider{}
	for i := 1; i <= 4; i++ {
		p.resps = append(p.resps, llm.Response{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{
			{Name: "write", Arguments: json.RawMessage(fmt.Sprintf(`{"path":"peek.py","content":"print(%d)"}`, i))},
			{Name: "shell", Arguments: json.RawMessage(`{"command":"python peek.py"}`)},
		}}})
	}
	ts := &stubToolset{schemas: []llm.Tool{testTool("write"), testTool("shell")}}
	a := New(p, "m", ts, io.Discard, 10, "")
	if _, err := a.Run(context.Background(), "run"); err != nil {
		t.Fatal(err)
	}
	if len(ts.executed) != 8 {
		t.Fatalf("expected four write and run pairs, got %v", ts.executed)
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

type workspaceStubToolset struct {
	stubToolset
	wsDir  string
	tmpDir string
	sizes  map[string]int64
}

func (w *workspaceStubToolset) WorkspaceDir() string { return w.wsDir }
func (w *workspaceStubToolset) TmpDir() string       { return w.tmpDir }
func (w *workspaceStubToolset) StatWorkspaceFile(rel string) (int64, bool) {
	n, ok := w.sizes[rel]
	return n, ok
}

func TestRunMessageInformsModelOfUploadPaths(t *testing.T) {
	p := &scriptProvider{resps: []llm.Response{
		{Message: llm.Message{Role: "assistant", Content: "analyzed"}},
		{Message: llm.Message{Role: "assistant", Content: "followup"}},
	}}
	wsDir := filepath.Join(t.TempDir(), "workspace")
	tmpDir := filepath.Join(t.TempDir(), "tmp")
	rel := "uploads/batch1/1/sales.csv"
	ts := &workspaceStubToolset{
		wsDir:  wsDir,
		tmpDir: tmpDir,
		sizes:  map[string]int64{rel: 42},
	}
	a := New(p, "m", ts, io.Discard, 5, "")
	_, err := a.RunMessage(context.Background(), llm.Message{
		Role:        "user",
		Content:     "Analyze this",
		Attachments: []string{rel},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Runtime request gives cache-stable symbolic workspace/scratch guidance
	// (no host absolute paths) and exact relative upload paths + byte sizes.
	sysMsg := p.last.Messages[0].Content
	if strings.Contains(sysMsg, wsDir) || strings.Contains(sysMsg, tmpDir) {
		t.Fatalf("system message leaked host runtime dirs: %q", sysMsg)
	}
	for _, want := range []string{"Runtime directories:", "relative paths", "$TMPDIR/filename"} {
		if !strings.Contains(sysMsg, want) {
			t.Fatalf("system message missing %q: %q", want, sysMsg)
		}
	}
	userMsg := p.last.Messages[1].Content
	wantAbs := filepath.Join(wsDir, filepath.FromSlash(rel))
	if strings.Contains(userMsg, wantAbs) {
		t.Fatalf("user request leaked host absolute path %q:\n%s", wantAbs, userMsg)
	}
	for _, want := range []string{"Analyze this", "sales.csv", "42 bytes", rel, `without searching`} {
		if !strings.Contains(userMsg, want) {
			t.Fatalf("user request missing %q:\n%s", want, userMsg)
		}
	}

	// Forking into a different workspace/tmp directory must keep the exact same
	// system and prefix bytes so prompt caches remain warm across branches.
	branchTS := &workspaceStubToolset{
		wsDir:  filepath.Join(t.TempDir(), "branch-workspace"),
		tmpDir: filepath.Join(t.TempDir(), "branch-tmp"),
		sizes:  map[string]int64{rel: 42},
	}
	branchAgent := New(p, "m", branchTS, io.Discard, 5, "")
	branchAgent.SetHistory(a.Messages())
	branchReq := branchAgent.buildRequest(&redactionCache{})
	if branchReq.Messages[0].Content != sysMsg {
		t.Fatalf("branch system prefix diverged:\nparent: %q\nbranch: %q", sysMsg, branchReq.Messages[0].Content)
	}
	if branchReq.Messages[1].Content != userMsg {
		t.Fatalf("branch attachment prefix diverged:\nparent: %q\nbranch: %q", userMsg, branchReq.Messages[1].Content)
	}

	// Stored transcript stays portable: no absolute paths or injected metadata.
	stored := a.Messages()
	if strings.Contains(stored[0].Content, wsDir) {
		t.Fatalf("stored system message leaked absolute path: %q", stored[0].Content)
	}
	if stored[1].Content != "Analyze this" || len(stored[1].Attachments) != 1 || stored[1].Attachments[0] != rel {
		t.Fatalf("stored user message mutated: %+v", stored[1])
	}

	// Empty-prompt attachment turn should not have leading blank lines, and
	// missing files are flagged cleanly.
	delete(ts.sizes, rel)
	_, err = a.RunMessage(context.Background(), llm.Message{
		Role:        "user",
		Attachments: []string{"uploads/batch2/1/gone.txt"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	emptyTurn := p.last.Messages[len(p.last.Messages)-1].Content
	if strings.HasPrefix(emptyTurn, "\n") {
		t.Fatalf("attachment-only message has leading newline: %q", emptyTurn)
	}
	if !strings.Contains(emptyTurn, "missing on disk") || !strings.Contains(emptyTurn, "uploads/batch2/1/gone.txt") {
		t.Fatalf("attachment-only message unexpected: %q", emptyTurn)
	}
}

type savedToolsStubToolset struct {
	workspaceStubToolset
	toolsDir string
	summary  string
}

func (s *savedToolsStubToolset) ToolsDir() string          { return s.toolsDir }
func (s *savedToolsStubToolset) SavedToolsSummary() string { return s.summary }

func TestBuildRequestInjectsSavedToolsCatalog(t *testing.T) {
	toolsDir := filepath.Join(t.TempDir(), "tools")
	ts := &savedToolsStubToolset{
		workspaceStubToolset: workspaceStubToolset{
			stubToolset: stubToolset{schemas: []llm.Tool{testTool("save_tool")}},
			wsDir:       filepath.Join(t.TempDir(), "workspace"),
			tmpDir:      filepath.Join(t.TempDir(), "tmp"),
		},
		toolsDir: toolsDir,
	}
	var sawEmptyCatalog bool
	p := &scriptProvider{resps: []llm.Response{
		{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{
			{ID: "c1", Name: "save_tool", Arguments: json.RawMessage(`{"name":"stock_quote.py"}`)},
		}}},
		{Message: llm.Message{Role: "assistant", Content: "saved and answered"}},
	}}
	// Simulate save_tool populating the catalog mid-run.
	ts.exec = func(_ context.Context, tc llm.ToolCall) (llm.ToolResult, error) {
		sawEmptyCatalog = len(p.last.Messages) == 2 && p.last.Messages[1].Content == "query AAPL stock"
		ts.summary = "- stock_quote.py: Fetch latest stock quote. [finance] Usage: `python3 ../tools/stock_quote.py <TICKER>`"
		return llm.ToolResult{ToolCallID: tc.ID, Name: tc.Name, Content: "Saved reusable tool ../tools/stock_quote.py"}, nil
	}

	a := New(p, "m", ts, io.Discard, 5, "")
	if _, err := a.Run(context.Background(), "query AAPL stock"); err != nil {
		t.Fatal(err)
	}
	if !sawEmptyCatalog {
		t.Fatal("empty catalog should not add a message")
	}
	if system := p.last.Messages[0].Content; strings.Contains(system, toolsDir) || !strings.Contains(system, "$QWORK_TOOLS_DIR/") || strings.Contains(system, ts.summary) {
		t.Fatalf("the system message should contain tool location, not catalog data: %s", system)
	}
	if catalog := p.last.Messages[1]; catalog.Role != "user" || !strings.Contains(catalog.Content, ts.summary) {
		t.Fatalf("updated catalog missing from reference message: %+v", catalog)
	}

	// A new turn pins a different directory without changing the system prefix.
	ts.toolsDir = filepath.Join(ts.tmpDir, "tools-next")
	if a.buildRequest(&redactionCache{}).Messages[0].Content != p.last.Messages[0].Content {
		t.Fatal("changing the pinned tools directory changed the system prefix")
	}

	// Stored transcript stays portable: no runtime paths or catalog snapshot leaked.
	storedSys := a.Messages()[0].Content
	if strings.Contains(storedSys, toolsDir) || strings.Contains(storedSys, "stock_quote.py") {
		t.Fatalf("stored system message leaked runtime tools metadata:\n%s", storedSys)
	}
}

func TestListDirectoryGuidanceTracksEnabledTools(t *testing.T) {
	tools := &stubToolset{schemas: []llm.Tool{testTool("list_directory")}}
	a := New(&scriptProvider{}, "test", tools, nil, 1, "")
	for _, enabled := range []bool{true, false} {
		req := a.buildRequest(&redactionCache{})
		if strings.Contains(req.Messages[0].Content, "list_directory") != enabled {
			t.Fatalf("unexpected directory guidance for enabled=%v", enabled)
		}
		tools.schemas = nil
	}
}

func TestPipInstallGuidanceTracksEnabledTools(t *testing.T) {
	tools := &stubToolset{schemas: []llm.Tool{testTool("pip_install")}}
	a := New(&scriptProvider{}, "test", tools, nil, 1, "")
	for _, enabled := range []bool{true, false} {
		req := a.buildRequest(&redactionCache{})
		if strings.Contains(req.Messages[0].Content, "pip_install") != enabled {
			t.Fatalf("unexpected pip_install guidance for enabled=%v", enabled)
		}
		tools.schemas = nil
	}
}
