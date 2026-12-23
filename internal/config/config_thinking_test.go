package config

import "testing"

func TestLoadThinkingLevel(t *testing.T) {
	// Default empty.
	cfg, _, err := Load(writeTemp(t, "[provider]\nname = \"openai\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.ThinkingLevel != "" {
		t.Fatalf("default thinking = %q", cfg.Provider.ThinkingLevel)
	}

	// All allowed values, case-insensitive + none alias.
	for in, want := range map[string]string{
		"\"\"":        "",
		"\"off\"":     "off",
		"\"NONE\"":    "off",
		"\"minimal\"": "minimal",
		"\"Low\"":     "low",
		"\"MEDIUM\"":  "medium",
		"\"high\"":    "high",
		"\"xhigh\"":   "xhigh",
		"off":         "off", // bare word
	} {
		cfg, _, err := Load(writeTemp(t, "[provider]\nname = \"openai\"\nthinking_level = "+in+"\n"))
		if err != nil {
			t.Fatalf("thinking_level=%s: %v", in, err)
		}
		if cfg.Provider.ThinkingLevel != want {
			t.Fatalf("thinking_level=%s = %q, want %q", in, cfg.Provider.ThinkingLevel, want)
		}
	}

	// Unknown value rejected.
	if _, _, err := Load(writeTemp(t, "[provider]\nname = \"openai\"\nthinking_level = \"ultra\"\n")); err == nil {
		t.Fatal("want error for unknown thinking_level")
	}

	// Full file still parses.
	cfg, _, err = Load(writeTemp(t, "[server]\nlisten = \"127.0.0.1:1\"\n[agent]\nmax_steps = 5\n[provider]\nname = \"ollama\"\nmodel = \"llama3.1\"\nthinking_level = \"medium\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.ThinkingLevel != "medium" {
		t.Fatalf("thinking = %q", cfg.Provider.ThinkingLevel)
	}
}

func TestChatGPTThinkingLevelFromCatalog(t *testing.T) {
	cfg, _, err := Load(writeTemp(t, "[providers.work]\nthinking_level='future_effort'\ntype='chatgpt'\n"))
	if err != nil || cfg.Provider.ThinkingLevel != "future_effort" {
		t.Fatalf("level=%q err=%v", cfg.Provider.ThinkingLevel, err)
	}
}
