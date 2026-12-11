package tools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestEditTool(t *testing.T) {
	r, _ := newTestRegistry(t)
	const path = "sub/panel.html"
	for _, tc := range []struct {
		name    string
		before  string
		args    map[string]any
		want    string
		wantErr string
	}{
		{"unique", "內湖 12°C", map[string]any{"old_text": "12°C", "new_text": "14°C"}, "內湖 14°C", ""},
		{"ambiguous", "a a", map[string]any{"old_text": "a", "new_text": "x"}, "a a", "2 matches"},
		{"replace all", "a a", map[string]any{"old_text": "a", "new_text": "x", "replace_all": true}, "x x", ""},
		{"delete", "x", map[string]any{"old_text": "x", "new_text": ""}, "", ""},
		{"missing text", "old", map[string]any{"old_text": "no", "new_text": "x"}, "old", "not found"},
		{"missing replacement", "old", map[string]any{"old_text": "old"}, "old", "new_text"},
		{"empty search", "old", map[string]any{"old_text": "", "new_text": "new"}, "old", "old_text"},
		{"invalid replacement", "old", map[string]any{"old_text": "old", "new_text": 1}, "old", "unmarshal"},
		{"CRLF", "a\r\nb\r\nc", map[string]any{"old_text": "a\nb", "new_text": "d\ne"}, "d\r\ne\r\nc", ""},
		{"mixed endings", "a\r\na\n", map[string]any{"old_text": "a", "new_text": "b\nc", "replace_all": true}, "b\r\nc\r\nb\nc\n", ""},
		{"binary", "a\x00", map[string]any{"old_text": "a", "new_text": "b"}, "a\x00", "text file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := r.write(path, tc.before); err != nil {
				t.Fatal(err)
			}
			tc.args["path"] = path
			res, err := r.ExecuteDetailed(context.Background(), call("edit", tc.args))
			if err != nil || res.IsError != (tc.wantErr != "") || !strings.Contains(res.Content, tc.wantErr) {
				t.Fatalf("edit: %+v, %v", res, err)
			}
			got, err := r.read(path, 1, 200)
			if err != nil || got != tc.want {
				t.Fatalf("file = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestEditSymlinkAndPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation needs Windows privileges")
	}
	r, root := newTestRegistry(t)
	target := filepath.Join(r.WorkspaceDir(), "script")
	outside := filepath.Join(root, "outside")
	for _, p := range []string{target, outside} {
		if err := os.WriteFile(p, []byte("old"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, dest := range map[string]string{"allowed": "script", "escape": outside} {
		if err := os.Symlink(dest, filepath.Join(r.WorkspaceDir(), name)); err != nil {
			t.Fatal(err)
		}
		res, err := r.ExecuteDetailed(context.Background(), call("edit", map[string]any{"path": name, "old_text": "old", "new_text": "new"}))
		if err != nil || res.IsError != (name == "escape") {
			t.Fatalf("edit %s: %+v, %v", name, res, err)
		}
		if _, err := os.Readlink(filepath.Join(r.WorkspaceDir(), name)); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Stat(target)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("file mode changed: %v, %v", info, err)
	}
	for path, want := range map[string]string{target: "new", outside: "old"} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v", path, got, err)
		}
	}
}
