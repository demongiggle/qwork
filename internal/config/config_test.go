package config

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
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
api_key_path = ""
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
display_name = "a#b" # hash inside quotes must survive
`)
	cfg, _, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.DisplayName != "a#b" {
		t.Fatal("hash inside quotes stripped")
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
	cfg, _, err = Load(writePair(t, t.TempDir(), "[provider]\nname = \"openai\"\napi_key_path = \"k.txt\"\n", "k.txt", "sk-file"))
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
	t.Setenv("OPENAI_API_KEY", "default-key")
	t.Setenv("OPENCODE_API_KEY", "gateway-key")
	cfg, _, err := Load(writeTemp(t, `
[provider]
name = "openai"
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

// writePair writes dir/qwork.toml plus an optional key file beside it and
// returns the config path (dir is exposed via the path so tests can place
// decoys elsewhere).
func writePair(t *testing.T, dir, cfgContent, keyName, keyContent string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if keyName != "" {
		if err := os.WriteFile(filepath.Join(dir, keyName), []byte(keyContent), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p := filepath.Join(dir, "qwork.toml")
	if err := os.WriteFile(p, []byte(cfgContent), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAPIKeyPathRelativeToConfigDir(t *testing.T) {
	root := t.TempDir()
	cfgDir := filepath.Join(root, "cfg")
	// Decoy beside the cwd: resolving against cwd would pick this up.
	if err := os.WriteFile(filepath.Join(root, "openai.key"), []byte("sk-wrong-cwd"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := writePair(t, cfgDir, "[provider]\nname = \"openai\"\napi_key_path = \"openai.key\"\n", "openai.key", "sk-from-file\r\n")

	old, _ := os.Getwd()
	defer os.Chdir(old)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENAI_API_KEY", "sk-env-must-not-win")

	cfg, _, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.APIKey != "sk-from-file" {
		t.Fatalf("api_key_path relative resolution = %q, want key beside qwork.toml", cfg.Provider.APIKey)
	}
	if cfg.Provider.APIKeyPath != "openai.key" {
		t.Fatalf("APIKeyPath = %q, want preserved %q", cfg.Provider.APIKeyPath, "openai.key")
	}
}

func TestAPIKeyPathDefaultConfigFile(t *testing.T) {
	dir := t.TempDir()
	writePair(t, dir, "[provider]\nname = \"openai\"\napi_key_path = 'openai.key'\n", "openai.key", "sk-default\n")

	old, _ := os.Getwd()
	defer os.Chdir(old)
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENAI_API_KEY", "sk-env-must-not-win")

	cfg, used, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if used != "qwork.toml" || cfg.Provider.APIKey != "sk-default" {
		t.Fatalf("used=%q key=%q, want default ./qwork.toml key file", used, cfg.Provider.APIKey)
	}
}

func TestAPIKeyPathAbsoluteAndExpansion(t *testing.T) {
	keyDir := t.TempDir()
	keyPath := filepath.Join(keyDir, "k.txt")
	if err := os.WriteFile(keyPath, []byte("sk-expanded\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "k.txt"), []byte("sk-home\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// UserHomeDir reads $HOME on Unix and %USERPROFILE% on Windows.
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("QWORK_TEST_KEYDIR", keyDir)

	cases := map[string]struct{ toml, want string }{
		"absolute path": {fmt.Sprintf("api_key_path = '%s'", keyPath), "sk-expanded"},
		"tilde":         {`api_key_path = "~/k.txt"`, "sk-home"},
		"dollar var":    {`api_key_path = "$QWORK_TEST_KEYDIR/k.txt"`, "sk-expanded"},
		"dollar braces": {`api_key_path = "${QWORK_TEST_KEYDIR}/k.txt"`, "sk-expanded"},
		"percent var":   {`api_key_path = "%QWORK_TEST_KEYDIR%/k.txt"`, "sk-expanded"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("OPENAI_API_KEY", "sk-env-must-not-win")
			cfg, _, err := Load(writeTemp(t, "[provider]\nname = \"openai\"\n"+tc.toml+"\n"))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Provider.APIKey != tc.want {
				t.Fatalf("key = %q, want %q", cfg.Provider.APIKey, tc.want)
			}
		})
	}
}

func TestAPIKeyPathContentTrimming(t *testing.T) {
	cases := map[string]struct{ content, want string }{
		"plain":            {"sk-plain\n", "sk-plain"},
		"crlf and spaces":  {"  sk-trimmed \r\n", "sk-trimmed"},
		"utf8 bom":         {"\xef\xbb\xbfsk-bom\r\n", "sk-bom"},
		"bom after spaces": {"  \xef\xbb\xbfsk-bom2 \n", "sk-bom2"},
		"blank lines":      {"\n\nsk-blank\n\n", "sk-blank"},
		"cr only ending":   {"sk-cr\r", "sk-cr"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			p := writePair(t, t.TempDir(), "[provider]\nname = \"openai\"\napi_key_path = \"k.txt\"\n", "k.txt", tc.content)
			cfg, _, err := Load(p)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Provider.APIKey != tc.want {
				t.Fatalf("key = %q, want exactly %q", cfg.Provider.APIKey, tc.want)
			}
		})
	}
}

func TestParseStringEscapes(t *testing.T) {
	// Double-quoted escapes are processed in one pass: an escaped
	// backslash is consumed once and must not let the following char be
	// reinterpreted (the old ReplaceAll chain turned \\n into a newline
	// and \\t into a tab — fatal for Windows paths).
	cases := map[string]struct{ val, want string }{
		"escaped windows path":   {`"C:\\Users\\me\\new\\k.txt"`, `C:\Users\me\new\k.txt`},
		"escaped tab sequence":   {`"a\\tb"`, `a\tb`},
		"real tab escape":        {`"a\tb"`, "a\tb"},
		"real newline escape":    {`"a\nb"`, "a\nb"},
		"unknown escape kept":    {`"a\Ub"`, `a\Ub`},
		"escaped quote":          {`"a\"b"`, `a"b`},
		"trailing backslash":     {`"a\"`, `a\`},
		"single-quoted verbatim": {`'C:\Users\me\temp\k.txt'`, `C:\Users\me\temp\k.txt`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := parseString(tc.val, 1)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("parseString(%s) = %q, want %q", tc.val, got, tc.want)
			}
		})
	}
}

func TestAPIKeyPathErrors(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-env-must-not-fall-back")

	cases := map[string]struct {
		cfg        string
		keyName    string
		keyContent string
		wantSub    string
		makeDir    bool
	}{
		"both api_key and api_key_path": {
			cfg:        "[provider]\nname = \"openai\"\napi_key = \"sk-inline\"\napi_key_path = \"k.txt\"\n",
			keyName:    "k.txt",
			keyContent: "sk-file\n",
			wantSub:    "migrate-keys",
		},
		"both in catalog entry": {
			cfg:        "[provider]\nname = \"echo\"\n[providers.openai]\napi_key = \"sk-inline\"\napi_key_path = \"k.txt\"\n",
			keyName:    "k.txt",
			keyContent: "sk-file\n",
			wantSub:    "migrate-keys",
		},
		"missing file": {
			cfg:     "[provider]\nname = \"openai\"\napi_key_path = \"nope.key\"\n",
			wantSub: "nope.key",
		},
		"empty file": {
			cfg:        "[provider]\nname = \"openai\"\napi_key_path = \"k.txt\"\n",
			keyName:    "k.txt",
			keyContent: " \r\n\n",
			wantSub:    "empty",
		},
		"multi-line file": {
			cfg:        "[provider]\nname = \"openai\"\napi_key_path = \"k.txt\"\n",
			keyName:    "k.txt",
			keyContent: "sk-one\nsk-two\n",
			wantSub:    "more than one line",
		},
		"cr-only multi-line file": {
			cfg:        "[provider]\nname = \"openai\"\napi_key_path = \"k.txt\"\n",
			keyName:    "k.txt",
			keyContent: "sk-one\rsk-two\r",
			wantSub:    "more than one line",
		},
		"nul/utf-16 content": {
			cfg:        "[provider]\nname = \"openai\"\napi_key_path = \"k.txt\"\n",
			keyName:    "k.txt",
			keyContent: "s\x00k\x00-\x00x\x00\n\x00",
			wantSub:    "UTF-8",
		},
		"missing catalog key file eager load": {
			cfg:     "[provider]\nname = \"echo\"\n[providers.openai]\napi_key_path = \"missing-catalog.key\"\n",
			wantSub: "missing-catalog.key",
		},
		"path is a directory": {
			cfg:     "[provider]\nname = \"openai\"\napi_key_path = \"k.txt\"\n",
			wantSub: "api_key_path",
			makeDir: true,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.makeDir {
				if err := os.Mkdir(filepath.Join(dir, "k.txt"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			keyName := tc.keyName
			if tc.makeDir {
				keyName = "" // directory already created above
			}
			_, _, err := Load(writePair(t, dir, tc.cfg, keyName, tc.keyContent))
			if err == nil {
				t.Fatalf("want error for %s", name)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("error %q does not mention %q", err, tc.wantSub)
			}
			if strings.Contains(err.Error(), "sk-env-must-not-fall-back") || strings.Contains(err.Error(), "sk-inline") || strings.Contains(err.Error(), "sk-one") || strings.Contains(err.Error(), "sk-two") {
				t.Fatalf("error leaks a key value: %q", err)
			}
		})
	}
}

func TestAPIKeyPathCatalogAndSelect(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-env-must-not-win")
	p := writePair(t, t.TempDir(), `
[provider]
name = "ollama"
model = "local:latest"
[providers.openai]
model = "gpt-5-mini"
api_key_path = "k.txt"
`, "k.txt", "sk-catalog\n")

	cfg, _, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.SelectProvider("openai")
	if cfg.Provider.APIKey != "sk-catalog" || cfg.Provider.APIKeyPath != "k.txt" {
		t.Fatalf("selected catalog provider name=%q model=%q path=%q keylen=%d", cfg.Provider.Name, cfg.Provider.Model, cfg.Provider.APIKeyPath, len(cfg.Provider.APIKey))
	}
	if !strings.Contains(strings.Join(cfg.ProviderSecrets(), ","), "sk-catalog") {
		t.Fatal("ProviderSecrets should mask the api_key_path key")
	}
}

func TestImageAPIKeyFileOnly(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-env-must-not-win")
	t.Setenv("GEMINI_API_KEY", "sk-env-must-not-win")
	p := writePair(t, t.TempDir(), `
[image_gen]
provider = "openai"
[image_gen.openai]
model = "gpt-image-1.5"
api_key_path = "image.key"
[image_gen.gemini]
model = "gemini-3.1-flash-image"
`, "image.key", "sk-image-from-file\r\n")

	cfg, _, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	ip := cfg.ImageGen.Providers["openai"]
	if ip.Key != "sk-image-from-file" {
		t.Fatalf("image key = %q, want the api_key_path file beside qwork.toml (env must not win)", ip.Key)
	}
	if ip.APIKeyPath != "image.key" {
		t.Fatal("missing file reference")
	}
	if cfg.ImageGen.Providers["gemini"].Key != "" {
		t.Fatal("unexpected image credential")
	}
	if !strings.Contains(strings.Join(cfg.ProviderSecrets(), ","), "sk-image-from-file") {
		t.Fatal("ProviderSecrets should mask the image api_key_path key")
	}
}

func TestImageAPIKeyPathMissingFileFails(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "sk-env-must-not-fall-back")
	p := writePair(t, t.TempDir(), `
[image_gen]
provider = "gemini"
[image_gen.gemini]
model = "gemini-3.1-flash-image"
api_key_path = "nope-image.key"
`, "", "")

	_, _, err := Load(p)
	if err == nil {
		t.Fatal("missing image api_key_path should fail startup, not fall back to env")
	}
	for _, want := range []string{"image_gen.gemini", "nope-image.key"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not mention %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "sk-env-must-not-fall-back") {
		t.Fatalf("error leaks a key value: %q", err)
	}
}

func TestAPIKeyPathExpansionErrors(t *testing.T) {
	if err := os.Unsetenv("QWORK_DEFINITELY_UNSET_VAR"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("QWORK_EMPTY_VAR", "")

	cases := map[string]struct{ toml, wantSub string }{
		"unset dollar var":  {`api_key_path = "$QWORK_DEFINITELY_UNSET_VAR/k.txt"`, "QWORK_DEFINITELY_UNSET_VAR"},
		"unset braced var":  {`api_key_path = "${QWORK_DEFINITELY_UNSET_VAR}/k.txt"`, "QWORK_DEFINITELY_UNSET_VAR"},
		"unset percent var": {`api_key_path = "%QWORK_DEFINITELY_UNSET_VAR%/k.txt"`, "QWORK_DEFINITELY_UNSET_VAR"},
		"empty dollar var":  {`api_key_path = "$QWORK_EMPTY_VAR/k.txt"`, "QWORK_EMPTY_VAR"},
		"tilde user form":   {`api_key_path = "~somebody/k.txt"`, "~user"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, err := Load(writeTemp(t, "[provider]\nname = \"openai\"\n"+tc.toml+"\n"))
			if err == nil {
				t.Fatalf("want error for %s", name)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("error %q does not mention %q", err, tc.wantSub)
			}
		})
	}

	if runtime.GOOS == "windows" {
		for name, toml := range map[string]string{
			"drive-relative":  `api_key_path = 'C:keys\k.txt'`,
			"rooted no drive": `api_key_path = '\keys\k.txt'`,
			"forward rooted":  `api_key_path = '/keys/k.txt'`,
		} {
			t.Run(name, func(t *testing.T) {
				_, _, err := Load(writeTemp(t, "[provider]\nname = \"openai\"\n"+toml+"\n"))
				if err == nil {
					t.Fatalf("want error for %s", name)
				}
			})
		}
	}
}

func TestAPIKeyPathParentRelative(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "k.txt"), []byte("sk-parent\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := writePair(t, filepath.Join(root, "cfg"), "[provider]\nname = \"openai\"\napi_key_path = \"../k.txt\"\n", "", "")
	cfg, _, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.APIKey != "sk-parent" {
		t.Fatalf("key = %q, want sk-parent", cfg.Provider.APIKey)
	}
}

func TestAPIKeyPathWindowsForms(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows path forms only resolve on windows")
	}
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".qwork"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".qwork", "openai.key"), []byte("sk-win-profile\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "k.txt"), []byte("sk-win-tilde\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)

	cases := map[string]struct{ toml, want string }{
		"percent profile backslashes": {`api_key_path = '%USERPROFILE%\.qwork\openai.key'`, "sk-win-profile"},
		"tilde backslash":             {`api_key_path = '~\k.txt'`, "sk-win-tilde"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cfg, _, err := Load(writeTemp(t, "[provider]\nname = \"openai\"\n"+tc.toml+"\n"))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Provider.APIKey != tc.want {
				t.Fatalf("key = %q, want %q", cfg.Provider.APIKey, tc.want)
			}
		})
	}
}

func TestCheckPrivatePaths(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "workspace")
	if err := os.Mkdir(input, 0700); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(input, "synthetic.key")
	if err := os.WriteFile(secret, []byte("example"), 0600); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "settings.toml")
	t.Setenv("QWORK_PROBE_DIR", input)
	for _, cfg := range []Config{
		{Path: filepath.Join(input, "qwork.toml")},
		{Path: cfgPath, Provider: Provider{APIKeyPath: "workspace/synthetic.key"}},
		{Path: cfgPath, Providers: []Provider{{APIKeyPath: secret}}},
		{Path: cfgPath, ImageGen: ImageGen{Providers: map[string]ImageProvider{"openai": {APIKeyPath: "$QWORK_PROBE_DIR/synthetic.key"}}}},
	} {
		if err := cfg.CheckPrivatePaths(input); err == nil || strings.Contains(err.Error(), secret) {
			t.Fatal("unsafe private path accepted or disclosed")
		}
	}
	cfg := Config{Path: cfgPath, Provider: Provider{APIKeyPath: "workspace-backup/other.key"}}
	if err := cfg.CheckPrivatePaths(input); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "alias")
	if os.Symlink(input, alias) == nil {
		cfg.Provider.APIKeyPath = filepath.Join(alias, "new", "missing.key")
		if cfg.CheckPrivatePaths(input) == nil {
			t.Fatal("accepted future credential path through directory alias")
		}
	}
	link := filepath.Join(dir, "outside.key")
	if os.Symlink(secret, link) == nil {
		cfg.Provider.APIKeyPath = link
		if err := cfg.CheckPrivatePaths(input); err == nil {
			t.Fatal("accepted symlink into workspace")
		}
	}
}
