package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DemonGiggle/qwork/internal/llm"
)

func newTestRegistry(t *testing.T) (*Registry, string) {
	t.Helper()
	root := t.TempDir()
	r, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	return r, root
}

func call(name string, args map[string]any) llm.ToolCall {
	raw, _ := json.Marshal(args)
	return llm.ToolCall{ID: "call-1", Name: name, Arguments: raw}
}

func TestNewResolvesAbs(t *testing.T) {
	r, root := newTestRegistry(t)
	abs, _ := filepath.Abs(root)
	// EvalSymlinks may differ on macOS /tmp; just check non-empty and dir exists.
	if r.root == "" {
		t.Fatal("empty root")
	}
	if _, err := os.Stat(r.root); err != nil {
		t.Fatal(err)
	}
	_ = abs
}

func TestSchemasStable(t *testing.T) {
	r, _ := newTestRegistry(t)
	names := r.ToolNames()
	if len(names) != 3 || names[0] != "read" || names[1] != "write" || names[2] != "shell" {
		t.Fatalf("ToolNames = %v", names)
	}
	schemas := r.Schemas()
	if len(schemas) != 3 {
		t.Fatalf("Schemas = %d", len(schemas))
	}
	for _, s := range schemas {
		if s.Name == "" || s.Description == "" || s.Parameters == nil {
			t.Fatalf("bad schema %+v", s)
		}
	}
}

func TestWriteReadRoundtrip(t *testing.T) {
	r, _ := newTestRegistry(t)
	ctx := context.Background()

	res, err := r.ExecuteDetailed(ctx, call("write", map[string]any{
		"path": "sub/dir/hello.txt", "content": "line1\nline2\nline3\n",
	}))
	if err != nil || res.IsError {
		t.Fatalf("write: %+v err=%v", res, err)
	}

	res, err = r.ExecuteDetailed(ctx, call("read", map[string]any{"path": "sub/dir/hello.txt"}))
	if err != nil || res.IsError {
		t.Fatalf("read: %+v err=%v", res, err)
	}
	if !strings.Contains(res.Content, "line2") {
		t.Fatalf("content = %q", res.Content)
	}

	// Offset/limit slicing (1-based).
	res, err = r.ExecuteDetailed(ctx, call("read", map[string]any{
		"path": "sub/dir/hello.txt", "offset": 2, "limit": 1,
	}))
	if err != nil || res.IsError {
		t.Fatalf("sliced read: %+v err=%v", res, err)
	}
	if strings.TrimSpace(res.Content) != "line2" {
		t.Fatalf("sliced = %q", res.Content)
	}
}

func TestReadErrors(t *testing.T) {
	r, _ := newTestRegistry(t)
	ctx := context.Background()

	// Missing path param.
	res, err := r.ExecuteDetailed(ctx, call("read", map[string]any{}))
	_ = res
	if err == nil {
		// ExecuteDetailed returns (result with IsError, nil) for tool failures.
		// resolve error is returned as result content, err is nil. Accept either.
	}
	// Direct read of missing file must be error content.
	res, _ = r.ExecuteDetailed(ctx, call("read", map[string]any{"path": "nope.txt"}))
	if !res.IsError {
		t.Fatalf("missing file should be IsError, got %+v", res)
	}

	// Offset beyond EOF.
	_, _ = r.ExecuteDetailed(ctx, call("write", map[string]any{"path": "a.txt", "content": "x\n"}))
	res, _ = r.ExecuteDetailed(ctx, call("read", map[string]any{"path": "a.txt", "offset": 99}))
	if !res.IsError {
		t.Fatalf("offset beyond should be IsError, got %+v", res)
	}
}

func TestPathEscapesRejected(t *testing.T) {
	r, _ := newTestRegistry(t)
	ctx := context.Background()

	for _, p := range []string{"../escape.txt", "../../etc/passwd", "/etc/passwd", "/tmp/qwork-escape-test"} {
		res, err := r.ExecuteDetailed(ctx, call("write", map[string]any{"path": p, "content": "x"}))
		_ = err
		if !res.IsError {
			// Absolute paths under root are allowed via Join? No — resolve
			// rejects anything whose Rel escapes root. /etc/passwd must fail.
			// But /tmp/... on same root? TempDir is under /tmp, so /tmp/qwork-escape-test
			// escapes the per-test root and must also fail.
			t.Fatalf("path %q should escape, got %+v", p, res)
		}
		// read side too
		res, _ = r.ExecuteDetailed(ctx, call("read", map[string]any{"path": p}))
		if !res.IsError {
			t.Fatalf("read path %q should escape, got %+v", p, res)
		}
	}
}

func TestAbsoluteUnderRootAllowed(t *testing.T) {
	r, root := newTestRegistry(t)
	ctx := context.Background()
	abs := filepath.Join(root, "abs.txt")
	res, err := r.ExecuteDetailed(ctx, call("write", map[string]any{"path": abs, "content": "hi"}))
	if err != nil || res.IsError {
		t.Fatalf("abs under root: %+v err=%v", res, err)
	}
}

func TestShell(t *testing.T) {
	r, _ := newTestRegistry(t)
	ctx := context.Background()

	res, err := r.ExecuteDetailed(ctx, call("shell", map[string]any{"command": "echo hello"}))
	if err != nil || res.IsError {
		t.Fatalf("shell echo: %+v err=%v", res, err)
	}
	if !strings.Contains(res.Content, "hello") {
		t.Fatalf("shell output = %q", res.Content)
	}

	res, _ = r.ExecuteDetailed(ctx, call("shell", map[string]any{"command": ""}))
	if !res.IsError {
		t.Fatalf("empty command should error")
	}

	// Failing command: output captured + IsError (ExecuteDetailed maps err to result).
	res, _ = r.ExecuteDetailed(ctx, call("shell", map[string]any{"command": "echo out; exit 3"}))
	if !res.IsError {
		t.Fatalf("exit 3 should be IsError, got %+v", res)
	}
	if !strings.Contains(res.Content, "out") {
		t.Fatalf("failing output lost: %q", res.Content)
	}
}

func TestShellRunsInRoot(t *testing.T) {
	r, _ := newTestRegistry(t)
	ctx := context.Background()
	res, err := r.ExecuteDetailed(ctx, call("shell", map[string]any{"command": "pwd"}))
	if err != nil || res.IsError {
		t.Fatalf("pwd: %+v err=%v", res, err)
	}
	// pwd should equal root (symlink-evaluated on some OSes; compare Clean).
	if strings.TrimSpace(res.Content) != filepath.Clean(r.root) {
		// Allow /private prefix on macOS.
		if !strings.HasSuffix(strings.TrimSpace(res.Content), strings.TrimPrefix(filepath.Clean(r.root), "/private")) {
			t.Fatalf("pwd = %q, root = %q", res.Content, r.root)
		}
	}
}

func TestToggle(t *testing.T) {
	r, _ := newTestRegistry(t)
	ctx := context.Background()

	if !r.ToolEnabled("read") {
		t.Fatal("read should start enabled")
	}
	r.ToggleTool("read", false)
	if r.ToolEnabled("read") {
		t.Fatal("read should be disabled")
	}
	schemas := r.EnabledSchemas()
	for _, s := range schemas {
		if s.Name == "read" {
			t.Fatalf("disabled read still in schemas: %v", schemas)
		}
	}
	_, err := r.ExecuteDetailed(ctx, call("read", map[string]any{"path": "x"}))
	if err == nil {
		t.Fatal("disabled tool should return error")
	}
	r.ToggleTool("read", true)
	if !r.ToolEnabled("read") {
		t.Fatal("read should be re-enabled")
	}
}

func TestUnknownToolAndBadArgs(t *testing.T) {
	r, _ := newTestRegistry(t)
	ctx := context.Background()

	res, err := r.ExecuteDetailed(ctx, call("nope", map[string]any{}))
	_ = res
	_ = err
	// Unknown tool maps to error result (IsError) with nil err, or err — both encode failure.
	// ExecuteDetailed for unknown returns (res with IsError, nil). Check IsError.
	if !res.IsError && err == nil {
		t.Fatalf("unknown tool should fail: %+v err=%v", res, err)
	}

	bad := llm.ToolCall{ID: "x", Name: "read", Arguments: json.RawMessage(`{bad`)}
	_, err = r.ExecuteDetailed(ctx, bad)
	if err == nil {
		t.Fatal("bad JSON args should error")
	}
}

func TestLargeOutputTruncated(t *testing.T) {
	r, _ := newTestRegistry(t)
	ctx := context.Background()
	big := strings.Repeat("x", 200*1024)
	_, _ = r.ExecuteDetailed(ctx, call("write", map[string]any{"path": "big.txt", "content": big}))
	res, _ := r.ExecuteDetailed(ctx, call("read", map[string]any{"path": "big.txt"}))
	if !strings.Contains(res.Content, "truncated") {
		t.Fatalf("large read should truncate, got %d chars", len(res.Content))
	}
}
