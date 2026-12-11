package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDefaults(t *testing.T) {
	cfg := Defaults()
	if cfg.Server.Listen != "127.0.0.1:7788" {
		t.Fatalf("default listen = %q", cfg.Server.Listen)
	}
	if cfg.Agent.MaxSteps != 32 {
		t.Fatalf("default max_steps = %d", cfg.Agent.MaxSteps)
	}
	if cfg.Provider.Name != "echo" {
		t.Fatalf("default provider = %q", cfg.Provider.Name)
	}
}

// Constitution Art 3+4: portable — only ./qwork.toml, never home/global.
func TestDefaultPathsPortable(t *testing.T) {
	paths := DefaultPaths()
	if len(paths) != 1 || paths[0] != "qwork.toml" {
		t.Fatalf("DefaultPaths = %v, want [qwork.toml]", paths)
	}
	for _, p := range paths {
		if filepath.IsAbs(p) {
			t.Fatalf("DefaultPaths must be relative, got %q", p)
		}
		if strings.Contains(p, "config") || strings.HasPrefix(p, ".") && p != "qwork.toml" {
			t.Fatalf("DefaultPaths must not point outside workdir, got %q", p)
		}
		lower := strings.ToLower(p)
		if strings.Contains(lower, "home") || strings.Contains(lower, ".config") || strings.Contains(lower, ".local") {
			t.Fatalf("DefaultPaths leaks home dir: %q", p)
		}
	}
}

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "qwork.toml")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadMissingReturnsDefaults(t *testing.T) {
	dir := t.TempDir()
	old, _ := os.Getwd()
	defer os.Chdir(old)
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	// Ensure env doesn't pollute defaults.
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("OPENCODE_API_KEY", "")
	t.Setenv("QWORK_API_KEY", "")
	t.Setenv("OLLAMA_API_KEY", "")

	cfg, used, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if used != "" {
		t.Fatalf("used = %q, want empty for missing file", used)
	}
	def := Defaults()
	if !reflect.DeepEqual(cfg, def) {
		t.Fatalf("missing file cfg = %+v, want defaults %+v", cfg, def)
	}
}

func TestLoadParsesAllKeys(t *testing.T) {
	p := writeTemp(t, `
[server]
listen = "127.0.0.1:9999"

[agent]
max_steps = 10

[provider]
name = "ollama"
model = "llama3.1"
api_key = ""
base_url = "http://127.0.0.1:11434"
`)
	cfg, used, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if used != p {
		t.Fatalf("used = %q, want %q", used, p)
	}
	if cfg.Server.Listen != "127.0.0.1:9999" {
		t.Fatalf("listen = %q", cfg.Server.Listen)
	}
	if cfg.Agent.MaxSteps != 10 {
		t.Fatalf("max_steps = %d", cfg.Agent.MaxSteps)
	}
	if cfg.Provider.Name != "ollama" || cfg.Provider.Model != "llama3.1" {
		t.Fatalf("provider = %+v", cfg.Provider)
	}
}

func TestLoadExplicitMissingIsError(t *testing.T) {
	_, _, err := Load(filepath.Join(t.TempDir(), "nope.toml"))
	if err == nil {
		t.Fatal("want error for missing explicit path")
	}
}

func TestLoadRejectsUnknown(t *testing.T) {
	cases := map[string]string{
		"unknown section":      "[nope]\nfoo = \"bar\"\n",
		"unknown server key":   "[server]\nfoo = \"bar\"\n",
		"unknown agent key":    "[agent]\nfoo = 1\n",
		"unknown provider key": "[provider]\nfoo = \"bar\"\n",
		"bad line":             "[server]\nnotakeyvalue\n",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, err := Load(writeTemp(t, content)); err == nil {
				t.Fatal("want error")
			}
		})
	}
}

func TestLoadBareWordsAndComments(t *testing.T) {
	p := writeTemp(t, `
# leading comment
[server] # trailing comment
listen = 127.0.0.1:7788   # bare word accepted

[provider]
name = openai # bare word
model = "gpt-5-mini" # quoted
api_key = "[REDACTED]" # hash inside quotes must survive
`)
	// api_key "#" test: value with # inside quotes.
	p2 := writeTemp(t, "[provider]\nname = \"openai\"\napi_key = \"a#b\"\n")
	cfg, _, err := Load(p2)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.APIKey != "a#b" {
		t.Fatalf("hash inside quotes stripped: %q", cfg.Provider.APIKey)
	}

	cfg, _, err = Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.Name != "openai" {
		t.Fatalf("bare word name = %q", cfg.Provider.Name)
	}
	if cfg.Server.Listen != "127.0.0.1:7788" {
		t.Fatalf("listen = %q", cfg.Server.Listen)
	}
}

func TestLoadQuotedSpacesRequireQuotes(t *testing.T) {
	if _, _, err := Load(writeTemp(t, "[server]\nlisten = 127.0.0.1: 7788\n")); err == nil {
		t.Fatal("want error for unquoted spaces")
	}
}

func TestLoadMaxStepsFallback(t *testing.T) {
	for _, content := range []string{
		"[agent]\nmax_steps = 0\n",
		"[agent]\nmax_steps = -5\n",
		"[server]\nlisten = \"127.0.0.1:1\"\n", // no agent section at all
	} {
		cfg, _, err := Load(writeTemp(t, content))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Agent.MaxSteps != 32 {
			t.Fatalf("max_steps fallback = %d for %q", cfg.Agent.MaxSteps, content)
		}
	}
	// Quoted int also accepted.
	cfg, _, err := Load(writeTemp(t, "[agent]\nmax_steps = \"10\"\n"))
	if err != nil || cfg.Agent.MaxSteps != 10 {
		t.Fatalf("quoted int: cfg=%+v err=%v", cfg, err)
	}
	// Non-int rejected.
	if _, _, err := Load(writeTemp(t, "[agent]\nmax_steps = \"ten\"\n")); err == nil {
		t.Fatal("want error for non-int max_steps")
	}
}

func TestLoadListenFallback(t *testing.T) {
	cfg, _, err := Load(writeTemp(t, "[server]\nlisten = \"\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Listen != "127.0.0.1:7788" {
		t.Fatalf("listen fallback = %q", cfg.Server.Listen)
	}
}

func TestEnvFallback(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-test-openai")
	cfg, _, err := Load(writeTemp(t, "[provider]\nname = \"openai\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.APIKey != "sk-test-openai" {
		t.Fatalf("openai env fallback = %q", cfg.Provider.APIKey)
	}

	t.Setenv("OPENCODE_API_KEY", "oc-test")
	t.Setenv("QWORK_API_KEY", "")
	cfg, _, err = Load(writeTemp(t, "[provider]\nname = \"opencode-go\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.APIKey != "oc-test" {
		t.Fatalf("opencode env fallback = %q", cfg.Provider.APIKey)
	}

	// QWORK_API_KEY is second choice when OPENCODE_API_KEY empty.
	t.Setenv("OPENCODE_API_KEY", "")
	t.Setenv("QWORK_API_KEY", "qw-test")
	cfg, _, err = Load(writeTemp(t, "[provider]\nname = \"opencode_go\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.APIKey != "qw-test" {
		t.Fatalf("qwork env fallback = %q", cfg.Provider.APIKey)
	}

	// File key wins over env.
	t.Setenv("OPENAI_API_KEY", "sk-env")
	cfg, _, err = Load(writeTemp(t, "[provider]\nname = \"openai\"\napi_key = \"sk-file\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.APIKey != "sk-file" {
		t.Fatalf("file key should win, got %q", cfg.Provider.APIKey)
	}

	// ollama needs no key: empty stays empty without env.
	t.Setenv("OLLAMA_API_KEY", "")
	cfg, _, err = Load(writeTemp(t, "[provider]\nname = \"ollama\"\nmodel = \"llama3.1\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.APIKey != "" {
		t.Fatalf("ollama key should stay empty, got %q", cfg.Provider.APIKey)
	}
}

func TestLoadDiscoversDotQworkTomlOnly(t *testing.T) {
	dir := t.TempDir()
	old, _ := os.Getwd()
	defer os.Chdir(old)
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENAI_API_KEY", "")
	if err := os.WriteFile("qwork.toml", []byte("[server]\nlisten = \"127.0.0.1:1111\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, used, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if used != "qwork.toml" {
		t.Fatalf("used = %q", used)
	}
	if cfg.Server.Listen != "127.0.0.1:1111" {
		t.Fatalf("listen = %q", cfg.Server.Listen)
	}
}

func TestCatalogConnections(t *testing.T) {
	t.Setenv("OPENCODE_API_KEY", "gateway-key")
	cfg, _, err := Load(writeTemp(t, `
[provider]
name = "openai"
api_key = "default-key"
model = "first"
[providers.opencode-go]
model = "gateway-model"
base_url = "https://gateway.invalid"
[providers.ollama]
model = "local:latest"
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.Model != "first" || len(cfg.Providers) != 2 {
		t.Fatalf("unexpected catalog: %+v", cfg)
	}
	cfg.SelectProvider("opencode")
	if p := cfg.Provider; p.Name != "opencode-go" || p.APIKey != "gateway-key" || p.Model != "gateway-model" || p.BaseURL != "https://gateway.invalid" {
		t.Fatalf("unexpected connection: %+v", p)
	}
	cfg.SelectProvider("ollama")
	if p := cfg.Provider; p.Model != "local:latest" || p.APIKey == "default-key" || p.BaseURL != "" {
		t.Fatalf("wrong local connection: %+v", p)
	}
	if _, _, err := Load(writeTemp(t, `[provider]
models = ["manual"]`)); err == nil {
		t.Fatal("accepted a manual model list")
	}
}
