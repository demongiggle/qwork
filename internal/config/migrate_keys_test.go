package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRejectRetiredCredentials(t *testing.T) {
	for _, section := range []string{"[provider]", "[providers.work]", "[image_gen.openai]"} {
		for _, entry := range []string{`API_KEY = "synthetic-secret"`, "api_key = synthetic-secret with spaces", `api_key = ""`, "api_key_env = synthetic-secret"} {
			path := writeTemp(t, section+"\n"+entry)
			_, _, err := Load(path)
			if err == nil || !strings.Contains(err.Error(), "migrate-keys") || strings.Contains(err.Error(), "synthetic-secret") {
				t.Fatal("missing or unsafe migration diagnostic for", section)
			}
		}
	}
	t.Setenv("TEST_KEY", "synthetic-secret")
	_, _, err := Load(writeTemp(t, "[provider]\napi_key_path = '$TEST_KEY'"))
	if err == nil || strings.Contains(err.Error(), "synthetic-secret") {
		t.Fatal("missing file error exposed expanded environment value")
	}
}

func TestMigrateKeysRoundTrip(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "ambient-secret")
	t.Setenv("OLLAMA_API_KEY", "ambient-secret")
	const unrelated = "# unrelated\r\n[agent]\r\nmax_steps = 42\r\n[server]\r\nlisten = 'localhost:1234'\r\n"
	path := writeTemp(t, unrelated+strings.ReplaceAll(`[provider]
name = "openai"
api_key = "chat#secret" # keep comment
api_key_path = ""
[providers.work]
type = "opencode-go"
api_key = 'work-secret'
[providers.ollama]
api_key_env = "-"
[image_gen]
provider = "openai"
[image_gen.openai]
model = "demo"
api_key = "image-secret"
[image_gen.gemini]
api_key_env = ""
`, "\n", "\r\n"))
	n, err := MigrateKeys(path)
	if err != nil || n != 3 {
		t.Fatalf("created %d key files, err %v", n, err)
	}
	data, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(data), "secret") || strings.Contains(string(data), "api_key_env") ||
		strings.Contains(string(data), "api_key =") || !strings.Contains(string(data), " # keep comment\r\n") || !strings.HasPrefix(string(data), unrelated) {
		t.Fatal("migration exposed a key or damaged unrelated settings")
	}
	if n, err := MigrateKeys(path); err != nil || n != 0 {
		t.Fatalf("second migration created %d files, err %v", n, err)
	}
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.APIKey != "chat#secret" || cfg.Providers[0].APIKey != "work-secret" ||
		!cfg.Providers[1].NoAuth || cfg.Providers[1].APIKey != "" || cfg.ImageGen.Providers["openai"].Key != "image-secret" {
		t.Fatal("wrong credentials after migration")
	}
	for _, name := range []string{cfg.Provider.APIKeyPath, cfg.Providers[0].APIKeyPath, cfg.ImageGen.Providers["openai"].APIKeyPath} {
		info, err := os.Stat(filepath.Join(filepath.Dir(path), name))
		if err != nil || !strings.HasPrefix(name, ".qwork-key-") || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
			t.Fatal("expected a private key file beside config")
		}
	}
	if data, err := json.Marshal(cfg); err != nil || strings.Contains(string(data), "secret") || strings.Contains(string(data), ".qwork-key-") {
		t.Fatal("encoded config exposed credentials")
	}
	if _, err := cfg.EditProvider("work", &cfg.Providers[0]); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal("must refuse to serialize a resolved key safely")
	}
	p := cfg.RawProviders()[1]
	p.Model = "changed"
	next, err := cfg.EditProvider("work", &p)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Commit(next); err != nil {
		t.Fatal(err)
	}
	saved, _, err := Load(path)
	if err != nil || saved.Providers[0].Model != "changed" || saved.Providers[0].APIKey != "work-secret" ||
		saved.ImageGen.Providers["openai"].Key != "image-secret" || !strings.HasPrefix(saved.source, unrelated) || strings.Contains(saved.source, "secret") {
		t.Fatal("round trip lost settings or materialized key")
	}
}

func TestMigrateKeysFailureLeavesOriginal(t *testing.T) {
	t.Setenv("CUSTOM_KEY", "env-secret")
	for _, entry := range []string{
		"api_key_path = 'other.key'", "api_key = 'duplicate-secret'", "invalid = 1",
		"[image_gen.gemini]\napi_key_env = 'CUSTOM_KEY'\napi_key_path = ''",
		"[providers.ollama]\napi_key = \"unclosed-secret",
		"[providers.ollama]\napi_key = \"two\\nlines-secret\"",
		"[providers.ollama]\napi_key_path = 'missing.key'",
	} {
		original := "[provider]\nname = openai\napi_key = 'synthetic-secret'\n" + entry
		path := writeTemp(t, original)
		if n, err := MigrateKeys(path); err == nil || n != 0 || strings.Contains(err.Error(), "secret") {
			t.Fatal("missing or unsafe migration error")
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != original {
			t.Fatal("failed migration changed config")
		}
		if files, err := os.ReadDir(filepath.Dir(path)); err != nil || len(files) != 1 {
			t.Fatal("failed migration left a key file behind")
		}
	}
}
