package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSaveUpdateAndReloadTool(t *testing.T) {
	r, root := newTestRegistry(t)
	ctx := context.Background()

	res, err := r.ExecuteDetailed(ctx, call("save_tool", map[string]any{
		"name":        "stock_quote.py",
		"description": "Fetch latest stock quote\nfor a ticker symbol.",
		"usage":       "python3 ../tools/stock_quote.py <TICKER>",
		"tags":        []string{"finance", "Stocks", "finance"},
		"content":     "#!/usr/bin/env python3\nimport sys\nprint(sys.argv[1])\n",
	}))
	if err != nil || res.IsError {
		t.Fatalf("save_tool: %+v err=%v", res, err)
	}
	if !strings.Contains(res.Content, "Saved reusable tool tools/stock_quote.py") {
		t.Fatalf("unexpected save output: %q", res.Content)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(root, "tools", "stock_quote.py"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0o111 == 0 {
			t.Fatalf("shebang script not executable: %v", info.Mode())
		}
	}

	// Reopen registry against same root to verify persistence across restarts.
	reopened, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	list, err := reopened.ListSavedTools()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("ListSavedTools = %+v, want 1", list)
	}
	got := list[0]
	if got.File != "stock_quote.py" || got.Description != "Fetch latest stock quote for a ticker symbol." || got.Usage != "python3 ../tools/stock_quote.py <TICKER>" {
		t.Fatalf("unexpected saved tool: %+v", got)
	}
	if len(got.Tags) != 2 || got.Tags[0] != "finance" || got.Tags[1] != "Stocks" {
		t.Fatalf("tags not deduplicated: %+v", got.Tags)
	}

	summary := reopened.SavedToolsSummary()
	for _, want := range []string{"- stock_quote.py:", "Fetch latest stock quote for a ticker symbol.", "[finance, Stocks]", "Usage: `python3 ../tools/stock_quote.py <TICKER>`"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary missing %q:\n%s", want, summary)
		}
	}

	// Update existing tool.
	res, err = reopened.ExecuteDetailed(ctx, call("save_tool", map[string]any{
		"name":        "stock_quote.py",
		"description": "Updated stock quote fetcher.",
		"usage":       "python3 ../tools/stock_quote.py <TICKER> --json",
		"content":     "print('v2')\n",
	}))
	if err != nil || res.IsError {
		t.Fatalf("update save_tool: %+v err=%v", res, err)
	}
	if !strings.Contains(res.Content, "Updated reusable tool") {
		t.Fatalf("expected Updated message, got %q", res.Content)
	}
	readRes, err := reopened.ExecuteDetailed(ctx, call("read", map[string]any{"path": "../tools/stock_quote.py"}))
	if err != nil || readRes.IsError || !strings.Contains(readRes.Content, "v2") {
		t.Fatalf("read updated tool: %+v err=%v", readRes, err)
	}
}

func TestSaveToolValidation(t *testing.T) {
	r, _ := newTestRegistry(t)
	ctx := context.Background()

	cases := []struct {
		label string
		args  map[string]any
	}{
		{"empty name", map[string]any{"name": "", "description": "d", "usage": "u", "content": "x"}},
		{"path traversal", map[string]any{"name": "../evil.py", "description": "d", "usage": "u", "content": "x"}},
		{"subdir", map[string]any{"name": "sub/tool.py", "description": "d", "usage": "u", "content": "x"}},
		{"manifest reserved", map[string]any{"name": "manifest.json", "description": "d", "usage": "u", "content": "x"}},
		{"hidden file", map[string]any{"name": ".secret.py", "description": "d", "usage": "u", "content": "x"}},
		{"tmp suffix", map[string]any{"name": "foo.tmp", "description": "d", "usage": "u", "content": "x"}},
		{"spaces", map[string]any{"name": "my tool.py", "description": "d", "usage": "u", "content": "x"}},
		{"missing description", map[string]any{"name": "ok.py", "description": "  ", "usage": "u", "content": "x"}},
		{"missing usage", map[string]any{"name": "ok.py", "description": "d", "usage": "", "content": "x"}},
		{"missing content", map[string]any{"name": "ok.py", "description": "d", "usage": "u", "content": "   "}},
		{"oversized content", map[string]any{"name": "ok.py", "description": "d", "usage": "u", "content": strings.Repeat("a", maxSavedToolBytes+1)}},
	}
	for _, tc := range cases {
		res, err := r.ExecuteDetailed(ctx, call("save_tool", tc.args))
		if err != nil {
			t.Fatalf("%s: unexpected transport error: %v", tc.label, err)
		}
		if !res.IsError {
			t.Fatalf("%s: expected error result, got %+v", tc.label, res)
		}
	}
}

func TestDeleteTool(t *testing.T) {
	r, root := newTestRegistry(t)
	ctx := context.Background()

	save := func(name string) {
		t.Helper()
		res, err := r.ExecuteDetailed(ctx, call("save_tool", map[string]any{
			"name": name, "description": "desc " + name, "usage": "run " + name, "content": "echo hi\n",
		}))
		if err != nil || res.IsError {
			t.Fatalf("save %s: %+v err=%v", name, res, err)
		}
	}
	save("alpha.py")
	save("dup.py")
	save("dup.sh")

	// Ambiguous stem fails cleanly.
	res, _ := r.ExecuteDetailed(ctx, call("delete_tool", map[string]any{"name": "dup"}))
	if !res.IsError || !strings.Contains(res.Content, "ambiguous") {
		t.Fatalf("expected ambiguous error, got %+v", res)
	}

	// Unique stem succeeds.
	res, err := r.ExecuteDetailed(ctx, call("delete_tool", map[string]any{"name": "alpha"}))
	if err != nil || res.IsError {
		t.Fatalf("delete alpha by stem: %+v err=%v", res, err)
	}
	if _, err := os.Stat(filepath.Join(root, "tools", "alpha.py")); !os.IsNotExist(err) {
		t.Fatalf("alpha.py still exists: %v", err)
	}

	// Exact filename removes one of the dups.
	res, err = r.ExecuteDetailed(ctx, call("delete_tool", map[string]any{"name": "dup.sh"}))
	if err != nil || res.IsError {
		t.Fatalf("delete dup.sh: %+v err=%v", res, err)
	}
	list, err := r.ListSavedTools()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].File != "dup.py" {
		t.Fatalf("remaining tools = %+v, want [dup.py]", list)
	}

	// Missing tool errors.
	res, _ = r.ExecuteDetailed(ctx, call("delete_tool", map[string]any{"name": "nonexistent.py"}))
	if !res.IsError {
		t.Fatalf("expected error deleting missing tool, got %+v", res)
	}
}

func TestSavedToolsReconciliationAndSymlinks(t *testing.T) {
	r, root := newTestRegistry(t)
	ctx := context.Background()

	// Save a managed tool, then manually delete its file on disk.
	_, _ = r.ExecuteDetailed(ctx, call("save_tool", map[string]any{
		"name": "gone.py", "description": "Will be deleted", "usage": "python3 ../tools/gone.py", "content": "print(1)\n",
	}))
	if err := os.Remove(filepath.Join(root, "tools", "gone.py")); err != nil {
		t.Fatal(err)
	}

	// Manually drop an unmanaged Python script with a docstring and a shell script with comments.
	if err := os.WriteFile(filepath.Join(root, "tools", "manual_doc.py"), []byte("#!/usr/bin/env python3\n\"\"\"Convert CSV to JSON cleanly.\"\"\"\nimport sys\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "tools", "manual_sh.sh"), []byte("#!/bin/sh\n# Summarize disk usage in workspace\ndu -sh .\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Hidden files and subdirectories should be ignored.
	if err := os.WriteFile(filepath.Join(root, "tools", ".hidden.py"), []byte("# ignore\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "tools", "__pycache__"), 0o755); err != nil {
		t.Fatal(err)
	}

	// External symlink must be ignored by ListSavedTools and rejected by save_tool.
	outside := t.TempDir()
	extFile := filepath.Join(outside, "ext.py")
	if err := os.WriteFile(extFile, []byte("print('outside')\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(extFile, filepath.Join(root, "tools", "ext_link.py")); err == nil {
		res, _ := r.ExecuteDetailed(ctx, call("save_tool", map[string]any{
			"name": "ext_link.py", "description": "bad", "usage": "u", "content": "x",
		}))
		if !res.IsError {
			t.Fatalf("save_tool overwrote symlink: %+v", res)
		}
	}

	list, err := r.ListSavedTools()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("reconciled tools = %+v, want 2", list)
	}
	wantPyUsage := `python3 "$QWORK_TOOLS_DIR/manual_doc.py"`
	if runtime.GOOS == "windows" {
		wantPyUsage = `python "%QWORK_TOOLS_DIR%\manual_doc.py"`
	}
	if list[0].File != "manual_doc.py" || list[0].Description != "Convert CSV to JSON cleanly." || list[0].Usage != wantPyUsage {
		t.Fatalf("manual_doc.py = %+v", list[0])
	}
	if list[1].File != "manual_sh.sh" || list[1].Description != "Summarize disk usage in workspace" || list[1].Usage != `sh "$QWORK_TOOLS_DIR/manual_sh.sh"` {
		t.Fatalf("manual_sh.sh = %+v", list[1])
	}

	// Corrupted manifest.json degrades gracefully.
	if err := os.WriteFile(filepath.Join(root, "tools", "manifest.json"), []byte("{not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	list, err = r.ListSavedTools()
	if err != nil || len(list) != 2 {
		t.Fatalf("corrupted manifest fallback failed: list=%+v err=%v", list, err)
	}

	// Replacing tools/ directory with a symlink must be caught.
	if err := os.Rename(r.tools.path, filepath.Join(root, "old-tools")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, r.tools.path); err == nil {
		if _, err := r.ListSavedTools(); err == nil {
			t.Fatal("ListSavedTools followed replaced tools/ directory")
		}
		res, _ := r.ExecuteDetailed(ctx, call("save_tool", map[string]any{
			"name": "x.py", "description": "d", "usage": "u", "content": "x",
		}))
		if !res.IsError {
			t.Fatal("save_tool followed replaced tools/ directory")
		}
		if _, err := New(root); err == nil {
			t.Fatal("New accepted symlink as tools/ directory")
		}
	}
}

func TestSavedToolsSummaryCap(t *testing.T) {
	r, root := newTestRegistry(t)
	for i := 0; i < maxCatalogTools+3; i++ {
		name := fmt.Sprintf("tool_%03d.py", i)
		if err := os.WriteFile(filepath.Join(root, "tools", name), []byte("# Helper script\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	summary := r.SavedToolsSummary()
	if !strings.Contains(summary, "(+3 more tools in QWORK_TOOLS_DIR") {
		t.Fatalf("expected truncation note, got:\n%s", summary)
	}
	lines := strings.Split(summary, "\n")
	if len(lines) != maxCatalogTools+1 {
		t.Fatalf("summary lines = %d, want %d", len(lines), maxCatalogTools+1)
	}
}
