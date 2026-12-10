package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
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

func TestNewPreservesWorkAndScratchFiles(t *testing.T) {
	r, root := newTestRegistry(t)
	for _, name := range []string{"result.txt", "../tmp/preview.txt", "../tools/helper.py"} {
		if _, err := r.write(name, name); err != nil {
			t.Fatal(err)
		}
	}
	reopened, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"workspace/result.txt", "tmp/preview.txt", "tools/helper.py"} {
		got, err := reopened.read(filepath.Join(root, name), 1, 1)
		if err != nil || !strings.HasSuffix(got, filepath.Base(name)) {
			t.Fatalf("%s: got %q, error %v", name, got, err)
		}
	}
}

func TestNewReportsConflictingFile(t *testing.T) {
	for _, name := range []string{"workspace", "tmp", "tools"} {
		root := t.TempDir()
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := New(root); err == nil || !strings.Contains(err.Error(), path) {
			t.Fatalf("expected error identifying %s, got %v", path, err)
		}
	}
}

func TestSchemasStable(t *testing.T) {
	r, _ := newTestRegistry(t)
	names := r.ToolNames()
	want := []string{"read", "write", "shell", "web_fetch", "web_search", "view_image", "save_tool", "delete_tool"}
	if len(names) != len(want) {
		t.Fatalf("ToolNames = %v", names)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("ToolNames = %v", names)
		}
	}
	schemas := r.Schemas()
	if len(schemas) != len(want) {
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

	for _, p := range []string{"../escape.txt", "../qwork.toml", "../.qwork/sessions/chat.json", "../bin/qwork", filepath.Join(t.TempDir(), "escape.txt")} {
		res, err := r.ExecuteDetailed(ctx, call("write", map[string]any{"path": p, "content": "x"}))
		_ = err
		if !res.IsError {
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
	abs := filepath.Join(root, "workspace", "abs.txt")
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
	res, _ = r.ExecuteDetailed(ctx, call("shell", map[string]any{"command": "echo out 1>&2 && exit 3"}))
	if !res.IsError {
		t.Fatalf("exit 3 should be IsError, got %+v", res)
	}
	if !strings.Contains(res.Content, "out") || !strings.Contains(res.Content, "exit status 3") {
		t.Fatalf("failing output lost: %q", res.Content)
	}
}

func TestShellRunsInWorkspace(t *testing.T) {
	r, _ := newTestRegistry(t)
	ctx := context.Background()
	if err := os.WriteFile(filepath.Join(r.workspace.path, "file & name.txt"), []byte("workspace"), 0o600); err != nil {
		t.Fatal(err)
	}
	command := `cat "file & name.txt"`
	if runtime.GOOS == "windows" {
		command = `type "file & name.txt"`
	}
	res, err := r.ExecuteDetailed(ctx, call("shell", map[string]any{"command": command}))
	if err != nil || res.IsError {
		t.Fatalf("read workspace file: %+v err=%v", res, err)
	}
	if res.Content != "workspace" {
		t.Fatalf("workspace file content = %q", res.Content)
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

func TestToolDirectorySymlinks(t *testing.T) {
	r, root := newTestRegistry(t)
	outside := t.TempDir()
	link := filepath.Join(root, "workspace", "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := r.write("link/missing/file", "test"); err == nil {
		t.Fatal("write followed external directory link")
	}
	if err := os.Symlink(filepath.Join(outside, "missing"), filepath.Join(r.tmp.path, "dangling")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.write("../tmp/dangling", "test"); err == nil {
		t.Fatal("write followed external dangling link")
	}
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.read("link/secret", 1, 1); err == nil {
		t.Fatal("read followed external directory link")
	}
	if err := os.Rename(r.tmp.path, filepath.Join(root, "old-tmp")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, r.tmp.path); err != nil {
		t.Fatal(err)
	}
	if _, err := r.write("../tmp/secret", "changed"); err == nil {
		t.Fatal("write followed replaced tmp directory")
	}
	if _, err := New(root); err == nil {
		t.Fatal("accepted a symlink as tmp directory")
	}
}

func TestShellUsesPortablePathAndScratch(t *testing.T) {
	root := filepath.Join(t.TempDir(), "project with spaces")
	r, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script, contents := "portable-tool", "#!/bin/sh\nprintf scratch > \"$TMPDIR/test.txt\"\nprintf '%s\\n' \"$TMP\" \"$TEMP\" \"$QWORK_TOOLS_DIR\" > dirs.txt\n"
	if runtime.GOOS == "windows" {
		script, contents = "portable-tool.cmd", "@echo off\r\n(echo scratch) > \"%TMPDIR%\\test.txt\"\r\n(echo %TMP%) > dirs.txt\r\n(echo %TEMP%) >> dirs.txt\r\n(echo %QWORK_TOOLS_DIR%) >> dirs.txt\r\n"
	}
	if err := os.WriteFile(filepath.Join(bin, script), []byte(contents), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := r.shell(context.Background(), "portable-tool"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, "tmp", "test.txt"))
	if err != nil || strings.TrimSpace(string(got)) != "scratch" {
		t.Fatalf("scratch = %q, error %v", got, err)
	}
	got, err = os.ReadFile(filepath.Join(root, "workspace", "dirs.txt"))
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(got), "\r\n", "\n")), "\n")
	if err != nil || len(lines) != 3 || lines[0] != r.tmp.path || lines[1] != r.tmp.path || lines[2] != r.tools.path {
		t.Fatalf("env variables = %q, error %v", got, err)
	}
}

func TestWorkspaceInfoAndPrefixHint(t *testing.T) {
	r, root := newTestRegistry(t)
	if r.WorkspaceDir() != filepath.Join(root, "workspace") {
		t.Fatalf("WorkspaceDir = %q", r.WorkspaceDir())
	}
	if r.TmpDir() != filepath.Join(root, "tmp") {
		t.Fatalf("TmpDir = %q", r.TmpDir())
	}
	if r.ToolsDir() != filepath.Join(root, "tools") {
		t.Fatalf("ToolsDir = %q", r.ToolsDir())
	}
	if _, err := r.write("uploads/b1/1/data.csv", "a,b\n1,2\n"); err != nil {
		t.Fatal(err)
	}
	if size, ok := r.StatWorkspaceFile("uploads/b1/1/data.csv"); !ok || size != 8 {
		t.Fatalf("StatWorkspaceFile = (%d, %v), want (8, true)", size, ok)
	}
	if _, ok := r.StatWorkspaceFile("uploads/b1/1/missing.csv"); ok {
		t.Fatal("missing file reported as existing")
	}
	if _, ok := r.StatWorkspaceFile("uploads/b1"); ok {
		t.Fatal("directory reported as regular file")
	}
	if _, ok := r.StatWorkspaceFile("../tmp/scratch.txt"); ok {
		t.Fatal("path outside workspace accepted")
	}
	if _, ok := r.StatWorkspaceFile("../tools/stock.py"); ok {
		t.Fatal("tools path accepted as workspace file")
	}

	// Mistakenly prepending workspace/ still fails but hints the exact path.
	res, err := r.ExecuteDetailed(context.Background(), call("read", map[string]any{"path": "workspace/uploads/b1/1/data.csv"}))
	if err != nil || !res.IsError {
		t.Fatalf("expected error result, got %+v err=%v", res, err)
	}
	if !strings.Contains(res.Content, "uploads/b1/1/data.csv") || !strings.Contains(res.Content, "already workspace/") {
		t.Fatalf("expected workspace prefix hint, got %q", res.Content)
	}
}
