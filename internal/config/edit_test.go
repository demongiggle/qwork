package config

import (
	"os"
	"strings"
	"testing"
)

func TestEditLegacyAndNamedProviders(t *testing.T) {
	path := writePair(t, t.TempDir(), `[providers.second]
type = "opencode-go"
api_key_path = "second.key"
[provider]
name = "ollama" # legacy default
model = "before"
[server]
listen = "127.0.0.1:7788"
`, "second.key", "second-secret")
	c, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	p := c.RawProviders()[0]
	p.DisplayName = `A "quoted" # name`
	p.Model = "after"
	next, err := c.EditProvider("ollama", &p)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Commit(next); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "# legacy default") || strings.Contains(string(data), "second-secret") {
		t.Fatal("comments or credential references lost")
	}
	c, _, err = Load(path)
	if err != nil || c.Provider.DisplayName != p.DisplayName || c.Provider.Model != "after" {
		t.Fatalf("default lost: %v", err)
	}
	c.SelectProvider("second")
	if c.Provider.ID() != "second" || c.Provider.Backend() != "opencode-go" || c.Provider.APIKey != "second-secret" {
		t.Fatal("wrong account")
	}
}

func TestProviderContextWindowConfigAndEdit(t *testing.T) {
	path := writePair(t, t.TempDir(), `[provider]
name = "openai"
base_url = "https://gateway.example/v1"
api_key_path = "gw.key"
context_window = 131072
`, "gw.key", "gw-secret")
	c, _, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Provider.ContextWindow != 131072 {
		t.Fatalf("ContextWindow = %d; want 131072", c.Provider.ContextWindow)
	}
	p := c.RawProviders()[0]
	p.DisplayName = "Custom Gateway"
	next, err := c.EditProvider("openai", &p)
	if err != nil {
		t.Fatalf("EditProvider: %v", err)
	}
	if err := c.Commit(next); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	reloaded, _, err := Load(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if reloaded.Provider.ContextWindow != 131072 {
		t.Fatalf("reloaded ContextWindow = %d; want 131072", reloaded.Provider.ContextWindow)
	}

	bad := writePair(t, t.TempDir(), `[provider]
name = "ollama"
context_window = -1
`, "unused.key", "unused")
	if _, _, err := Load(bad); err == nil {
		t.Fatal("expected error for negative context_window")
	}
}
