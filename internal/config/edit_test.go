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
