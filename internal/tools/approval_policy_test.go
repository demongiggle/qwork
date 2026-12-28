package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/DemonGiggle/qwork/internal/llm"
)

func TestDefaultApprovalsAndConfinedFileOperations(t *testing.T) {
	root := t.TempDir()
	reg, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	s, err := reg.ForSession("session-one")
	if err != nil {
		t.Fatal(err)
	}
	other, err := reg.ForSession("session-two")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"read", "list_directory", "view_image", "preview_html", "generate_svg", "generate_docx", "edit_docx", "write", "edit", "save_tool", "shell", "web_fetch", "web_search"} {
		if s.RequiresToolApproval(name) {
			t.Errorf("%s should be available without approval", name)
		}
	}
	for _, name := range []string{"delete_tool", "future_tool"} {
		if !s.RequiresToolApproval(name) {
			t.Errorf("%s should require explicit approval", name)
		}
	}
	for _, tc := range []struct {
		path    string
		allowed bool
	}{
		{"report.txt", true},
		{filepath.Join(s.TmpDir(), "scratch.txt"), true},
		{filepath.Join(s.ToolsDir(), "shared.txt"), true},
		{filepath.Join(other.WorkspaceDir(), "blocked.txt"), false},
		{filepath.Join(other.TmpDir(), "blocked.txt"), false},
		{filepath.Join(root, "blocked.txt"), false},
	} {
		raw, _ := json.Marshal(map[string]string{"path": tc.path, "content": "test"})
		result, err := s.ExecuteDetailed(context.Background(), llm.ToolCall{Name: "write", Arguments: raw})
		if err != nil || result.IsError == tc.allowed {
			t.Errorf("write %s: expected allowed=%t, got result=%+v err=%v", tc.path, tc.allowed, result, err)
		}
	}
}

func TestWriteReplacesEntryWithoutChangingOtherHardLink(t *testing.T) {
	root := t.TempDir()
	reg, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(reg.WorkspaceDir(), "local.txt")
	if err := os.Link(outside, local); err != nil {
		t.Skipf("hard link unavailable: %v", err)
	}
	if _, err := reg.write("local.txt", "changed"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(outside); err != nil || string(got) != "outside" {
		t.Fatalf("outside file changed: %q %v", got, err)
	}
	if got, err := os.ReadFile(local); err != nil || string(got) != "changed" {
		t.Fatalf("workspace file not changed: %q %v", got, err)
	}
}
