package llm

import (
	"strings"
	"testing"
)

func TestFactoryEcho(t *testing.T) {
	p, model, err := NewProvider("", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if p.Name() != "echo" || model != "echo" {
		t.Fatalf("echo: %q %q", p.Name(), model)
	}
	p, model, err = NewProvider("echo", "echo", "", "")
	if err != nil || model != "echo" {
		t.Fatalf("echo explicit: %v %q", err, model)
	}
}

func TestFactoryUnknown(t *testing.T) {
	if _, _, err := NewProvider("nope", "m", "", ""); err == nil {
		t.Fatal("want error")
	}
}

func TestFactoryOpenAI(t *testing.T) {
	if _, _, err := NewProvider("openai", "gpt-5-mini", "", ""); err == nil {
		t.Fatal("openai without key should fail")
	}
	p, model, err := NewProvider("openai", "", "sk-x", "")
	if err != nil {
		t.Fatal(err)
	}
	if model != DefaultOpenAIModel {
		t.Fatalf("default model = %q", model)
	}
	if p.Name() != "openai" {
		t.Fatalf("name = %q", p.Name())
	}
	// Case-insensitive.
	if _, _, err := NewProvider("OpenAI", "m", "sk-x", ""); err != nil {
		t.Fatalf("case-insensitive: %v", err)
	}
}

func TestFactoryOllama(t *testing.T) {
	p, model, err := NewProvider("ollama", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if model != DefaultOllamaModel {
		t.Fatalf("default model = %q", model)
	}
	if p.Name() != "ollama" {
		t.Fatalf("name = %q", p.Name())
	}
}

func TestFactoryOpenCodeGo(t *testing.T) {
	if _, _, err := NewProvider("opencode-go", "kimi-k3", "", ""); err == nil {
		t.Fatal("opencode-go without key should fail")
	}
	p, model, err := NewProvider("opencode-go", "", "k", "")
	if err != nil {
		t.Fatal(err)
	}
	if model != DefaultOpenCodeGoModel {
		t.Fatalf("default model = %q", model)
	}
	if !strings.Contains(p.Name(), "opencode") {
		t.Fatalf("name = %q", p.Name())
	}
	// Aliases.
	for _, alias := range []string{"opencode_go", "opencode"} {
		if _, _, err := NewProvider(alias, "kimi-k3", "k", ""); err != nil {
			t.Fatalf("alias %q: %v", alias, err)
		}
	}
}
