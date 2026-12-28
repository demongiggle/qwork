package launchers

import (
	"bytes"
	"go/format"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoFmt(t *testing.T) {
	skipTop := map[string]bool{
		"bin":          true,
		"dist":         true,
		"node_modules": true,
		"tmp":          true,
		"tools":        true,
		"vendor":       true,
		"workspace":    true,
	}

	var checked int
	var unformatted []string
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if path != "." && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")) {
				return filepath.SkipDir
			}
			if filepath.Dir(path) == "." && skipTop[name] {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" {
			return nil
		}
		checked++
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		normalized := bytes.ReplaceAll(src, []byte("\r\n"), []byte("\n"))
		formatted, err := format.Source(normalized)
		if err != nil {
			t.Errorf("%s: format error: %v", path, err)
			return nil
		}
		if !bytes.Equal(normalized, formatted) {
			unformatted = append(unformatted, filepath.ToSlash(path))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk repo: %v", err)
	}
	if checked == 0 {
		t.Fatal("expected to check at least one .go file")
	}
	if len(unformatted) > 0 {
		t.Fatalf("unformatted Go files (run `gofmt -w .`):\n  %s", strings.Join(unformatted, "\n  "))
	}
}
