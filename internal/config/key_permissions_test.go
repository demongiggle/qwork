package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/DemonGiggle/qwork/internal/testutil"
)

func TestKeyPermissions(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "ambient-secret")
	for name, section := range map[string]string{
		"chat":     "[provider]\nname = 'openai'",
		"inactive": "[provider]\nname = 'echo'\n[providers.openai]",
		"image":    "[image_gen.openai]\nmodel = 'gpt-image-1.5'",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			key := filepath.Join(dir, "private-path.key")
			t.Setenv("QWORK_TEST_KEY", key)
			path := writePair(t, dir, section+"\napi_key_path = '$QWORK_TEST_KEY'\n", filepath.Base(key), "file-secret")
			if _, _, err := Load(path); err != nil {
				t.Fatalf("private file: %v", err)
			}
			testutil.MakeKeyPublic(t, key)
			if _, err := os.ReadFile(key); err != nil {
				t.Fatalf("fixture must still be readable: %v", err)
			}
			_, _, err := Load(path)
			if err == nil || !strings.Contains(err.Error(), "api_key_path") {
				t.Fatalf("expected rejection even with a fallback key, got %v", err)
			}
			for _, forbidden := range []string{"ambient-secret", "file-secret", filepath.Base(key)} {
				if strings.Contains(err.Error(), forbidden) {
					t.Fatal("permission diagnostic exposed credential data or expanded path")
				}
			}
		})
	}
}

func TestAPIKeySymlink(t *testing.T) {
	dir := t.TempDir()
	path := writePair(t, dir, "[provider]\nname = 'openai'\napi_key_path = 'alias.key'\n", "private.key", "file-secret")
	if err := os.Symlink(filepath.Join(dir, "private.key"), filepath.Join(dir, "alias.key")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		t.Fatal(err)
	}
	if _, _, err := Load(path); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink rejection, got %v", err)
	}
}
