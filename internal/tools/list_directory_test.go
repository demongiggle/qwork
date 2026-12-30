package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestListDirectory(t *testing.T) {
	r := shellRegistry(t)
	r.ToggleTool("shell", false)
	if !r.ParallelRead("list_directory") || r.RequiresToolApproval("list_directory") {
		t.Fatal("directory listings should use the read-only policy")
	}
	r.OnMutation = func(string) (string, error) {
		t.Fatal("directory listing captured a snapshot")
		return "", nil
	}
	list := func(args map[string]any) string {
		t.Helper()
		result, err := r.ExecuteDetailed(t.Context(), call("list_directory", args))
		if err != nil || result.IsError {
			t.Fatalf("listing %v: %+v %v", args, result, err)
		}
		return result.Content
	}
	if got := list(map[string]any{}); got != "Empty directory." {
		t.Fatal(got)
	}
	for _, path := range []string{"sample.xlsx", ".hidden", "uploads/sales 1.csv"} {
		if _, err := r.write(path, "private contents"); err != nil {
			t.Fatal(err)
		}
	}
	if got := list(map[string]any{}); got != "file\t\".hidden\"\nfile\t\"sample.xlsx\"\ndirectory\t\"uploads\"\n" {
		t.Fatalf("unexpected listing %q", got)
	}
	if got := list(map[string]any{"path": "uploads"}); got != "file\t\"sales 1.csv\"\n" {
		t.Fatal(got)
	}
	if got := list(map[string]any{"path": ".", "offset": 2, "limit": 1}); !strings.HasPrefix(got, "file\t\"sample.xlsx\"\n") || !strings.Contains(got, "offset=3") {
		t.Fatal(got)
	}
	if got := list(map[string]any{"offset": 3}); got != "directory\t\"uploads\"\n" {
		t.Fatal(got)
	}
	for _, path := range []string{r.TmpDir(), "$TMPDIR", "$QWORK_TOOLS_DIR"} {
		if _, err := r.write(path+"/test.txt", ""); err != nil {
			t.Fatal(err)
		}
		if got := list(map[string]any{"path": path}); got != "file\t\"test.txt\"\n" {
			t.Fatal(got)
		}
	}
	r.ToggleTool("list_directory", false)
	if _, err := r.ExecuteDetailed(t.Context(), call("list_directory", nil)); err == nil {
		t.Fatal("ignored disabled tool")
	}
}

func TestListDirectoryConfined(t *testing.T) {
	base, root := newTestRegistry(t)
	one, err := base.ForSession("one")
	if err != nil {
		t.Fatal(err)
	}
	two, err := base.ForSession("two")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := one.write("file", ""); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"..", "file", "$TMPDIR/..", "$QWORK_TOOLS_DIR/..", root, two.WorkspaceDir(), two.TmpDir()} {
		result, err := one.ExecuteDetailed(t.Context(), call("list_directory", map[string]any{"path": path}))
		if err != nil || !result.IsError {
			t.Errorf("expected listing error for %q, got %+v %v", path, result, err)
		}
	}
	if err := os.Symlink(two.WorkspaceDir(), filepath.Join(one.WorkspaceDir(), "link")); err == nil {
		if _, err := one.listDirectory("link", 1, 200); err == nil {
			t.Fatal("followed a link to another session")
		}
	}
	if err := os.Rename(one.WorkspaceDir(), filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(one.WorkspaceDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := one.listDirectory(".", 1, 200); err == nil {
		t.Fatal("listed replaced workspace")
	}
}
