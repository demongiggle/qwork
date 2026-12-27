package previewenv

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Re-exec the test binary to check the actual OS environment. Only report
// names on failure: even a broken launcher must not print credential values.
func TestRendererEnvironment(t *testing.T) {
	if len(os.Args) > 1 && os.Args[len(os.Args)-1] == "renderer-probe" {
		dir, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		private := []string{"HOME", "TMPDIR", "TMP", "TEMP"}
		allowed := map[string]bool{"PATH": true}
		if runtime.GOOS == "windows" {
			private = append(private, "USERPROFILE", "APPDATA", "LOCALAPPDATA")
			allowed["SYSTEMROOT"], allowed["WINDIR"] = true, true
		} else {
			allowed["LANG"] = true
		}
		for _, name := range private {
			allowed[name] = true
			if !strings.EqualFold(filepath.Clean(os.Getenv(name)), dir) {
				t.Errorf("%s does not point to the preview directory", name)
			}
		}
		for _, item := range os.Environ() {
			name, _, _ := strings.Cut(item, "=")
			if !allowed[strings.ToUpper(name)] {
				t.Errorf("unexpected renderer variable %q", name)
			}
		}
		for name := range allowed {
			if os.Getenv(name) == "" || strings.Contains(os.Getenv(name), "dummy-host-value") {
				t.Errorf("missing or inherited %s", name)
			}
		}
		return
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, name := range []string{"OPENAI_API_KEY", "QWORK_API_KEY", "CUSTOM_VENDOR_AUTH", "UNRELATED", "HTTPS_PROXY", "HOME", "PATH", "LANG", "XDG_CONFIG_HOME"} {
		t.Setenv(name, "dummy-host-value")
	}
	cmd, err := Command(t.Context(), dir, exe, "-test.run=^TestRendererEnvironment$", "--", "renderer-probe")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("renderer probe: %v\n%s", err, out)
	}
	if os.Getenv("OPENAI_API_KEY") != "dummy-host-value" {
		t.Fatal("parent lost its provider credential")
	}
}
