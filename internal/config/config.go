// Package config — minimal qwork.toml loader.
//
// Portable per docs/constitution.md: default reads ./qwork.toml only.
// No home-dir, no system-global, no layering.
//
// Only what qwork needs right now (see README):
//
//	[server]   listen    e.g. "127.0.0.1:7788"
//	[agent]    max_steps e.g. 32
//	[provider] name/model/api_key/base_url/thinking_level
//
// Deliberately NOT ported from qcode/internal/config: no layers, no
// profiles, no api_key_path, no redaction. thinking_level is the one
// exception allowed by the constitution: a plain per-provider request
// hint (off/minimal/low/medium/high/xhigh), not layered machinery.
// Zero dependencies:
// a tiny line-based TOML subset parser (sections + string/int values).
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Server holds the localhost HTTP bind (used by the future web server;
// CLI prints it for now).
type Server struct {
	Listen string
}

// Agent holds loop limits.
type Agent struct {
	MaxSteps int
}

// Provider selects the LLM backend.
// Name: "echo" (no network, default), "openai", "ollama", "opencode-go".
// Model: e.g. "gpt-5-mini" / "llama3.1".
// APIKey: empty = use env (OPENAI_API_KEY for openai; ollama needs none).
// BaseURL: empty = provider default.
// ThinkingLevel: "" = provider default, or off/minimal/low/medium/high/xhigh
// (none = off). Echo ignores it; openai/opencode-go send reasoning_effort,
// ollama sends think.
type Provider struct {
	Name          string
	Model         string
	APIKey        string
	BaseURL       string
	ThinkingLevel string
}

// Config is the whole qwork.toml.
type Config struct {
	Server   Server
	Agent    Agent
	Provider Provider
}

// Defaults used when no file is found (keeps `qwork` runnable with no key).
func Defaults() Config {
	return Config{
		Server:   Server{Listen: "127.0.0.1:7788"},
		Agent:    Agent{MaxSteps: 32},
		Provider: Provider{Name: "echo", Model: "echo"},
	}
}

// DefaultPaths is portable: only ./qwork.toml.
// See docs/constitution.md — no home-dir, no global fallback.
func DefaultPaths() []string {
	return []string{"qwork.toml"}
}

// Load reads path if given (-config), else ./qwork.toml, else Defaults.
// Missing file is not an error.
func Load(path string) (Config, string, error) {
	cfg := Defaults()
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return Config{}, "", fmt.Errorf("read config %s: %w", path, err)
		}
		if err := parseInto(&cfg, string(data)); err != nil {
			return Config{}, "", fmt.Errorf("parse config %s: %w", path, err)
		}
		applyEnvFallback(&cfg)
		return cfg, path, nil
	}
	for _, p := range DefaultPaths() {
		data, err := os.ReadFile(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return Config{}, "", fmt.Errorf("read config %s: %w", p, err)
		}
		if err := parseInto(&cfg, string(data)); err != nil {
			return Config{}, "", fmt.Errorf("parse config %s: %w", p, err)
		}
		applyEnvFallback(&cfg)
		return cfg, p, nil
	}
	applyEnvFallback(&cfg)
	return cfg, "", nil
}

// applyEnvFallback fills APIKey from the environment when unset.
func applyEnvFallback(cfg *Config) {
	if cfg.Provider.APIKey != "" {
		return
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Provider.Name)) {
	case "openai":
		if k := strings.TrimSpace(os.Getenv("OPENAI_API_KEY")); k != "" {
			cfg.Provider.APIKey = k
		}
	case "ollama":
		// Local daemon usually needs no key; allow override anyway.
		if k := strings.TrimSpace(os.Getenv("OLLAMA_API_KEY")); k != "" {
			cfg.Provider.APIKey = k
		}
	case "opencode-go", "opencode_go", "opencode":
		// OPENCODE_API_KEY matches opencode tooling; QWORK_API_KEY is generic fallback.
		if k := strings.TrimSpace(os.Getenv("OPENCODE_API_KEY")); k != "" {
			cfg.Provider.APIKey = k
		} else if k := strings.TrimSpace(os.Getenv("QWORK_API_KEY")); k != "" {
			cfg.Provider.APIKey = k
		}
	}
}

// parseInto parses the tiny TOML subset into cfg.
func parseInto(cfg *Config, data string) error {
	section := ""
	for lineno, raw := range strings.Split(data, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		// Strip trailing comment (only when outside quotes).
		line = stripComment(line)
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}
		key, val, ok := splitKeyVal(line)
		if !ok {
			return fmt.Errorf("line %d: want key = value, got %q", lineno+1, raw)
		}
		if err := applyKey(cfg, section, key, val, lineno+1); err != nil {
			return err
		}
	}
	if cfg.Agent.MaxSteps <= 0 {
		cfg.Agent.MaxSteps = 32
	}
	if cfg.Server.Listen == "" {
		cfg.Server.Listen = "127.0.0.1:7788"
	}
	return nil
}

func splitKeyVal(line string) (string, string, bool) {
	i := strings.Index(line, "=")
	if i < 0 {
		return "", "", false
	}
	key := strings.ToLower(strings.TrimSpace(line[:i]))
	val := strings.TrimSpace(line[i+1:])
	if key == "" || val == "" {
		return "", "", false
	}
	return key, val, true
}

func applyKey(cfg *Config, section, key, val string, lineno int) error {
	str := func() (string, error) { return parseString(val, lineno) }
	switch section {
	case "server":
		switch key {
		case "listen":
			s, err := str()
			if err != nil {
				return err
			}
			cfg.Server.Listen = s
		default:
			return fmt.Errorf("line %d: unknown [server] key %q", lineno, key)
		}
	case "agent":
		switch key {
		case "max_steps":
			n, err := parseInt(val, lineno)
			if err != nil {
				return err
			}
			cfg.Agent.MaxSteps = n
		default:
			return fmt.Errorf("line %d: unknown [agent] key %q", lineno, key)
		}
	case "provider":
		switch key {
		case "name":
			s, err := str()
			if err != nil {
				return err
			}
			cfg.Provider.Name = s
		case "model":
			s, err := str()
			if err != nil {
				return err
			}
			cfg.Provider.Model = s
		case "api_key":
			s, err := str()
			if err != nil {
				return err
			}
			cfg.Provider.APIKey = s
		case "base_url":
			s, err := str()
			if err != nil {
				return err
			}
			cfg.Provider.BaseURL = s
		case "thinking_level":
			s, err := str()
			if err != nil {
				return err
			}
			n, err := normalizeThinkingLevel(s)
			if err != nil {
				return fmt.Errorf("line %d: %w", lineno, err)
			}
			cfg.Provider.ThinkingLevel = n
		default:
			return fmt.Errorf("line %d: unknown [provider] key %q", lineno, key)
		}
	default:
		return fmt.Errorf("line %d: unknown section [%s]", lineno, section)
	}
	return nil
}

// normalizeThinkingLevel trims, lower-cases and validates thinking_level.
// Empty = provider default; "none" = "off".
// Allowed: "", off, minimal, low, medium, high, xhigh.
func normalizeThinkingLevel(s string) (string, error) {
	n := strings.ToLower(strings.TrimSpace(s))
	if n == "" {
		return "", nil
	}
	if n == "none" {
		n = "off"
	}
	switch n {
	case "off", "minimal", "low", "medium", "high", "xhigh":
		return n, nil
	default:
		return "", fmt.Errorf("unknown thinking_level %q: want one of \"\"/off/minimal/low/medium/high/xhigh (none = off)", s)
	}
}

func parseString(val string, lineno int) (string, error) {
	// Quoted "..." or '...'.
	if len(val) >= 2 {
		q := val[0]
		if (q == '"' || q == '\'') && val[len(val)-1] == q {
			inner := val[1 : len(val)-1]
			if q == '"' {
				// Minimal escapes.
				inner = strings.ReplaceAll(inner, `\"`, `"`)
				inner = strings.ReplaceAll(inner, `\\`, `\`)
				inner = strings.ReplaceAll(inner, `\n`, "\n")
				inner = strings.ReplaceAll(inner, `\t`, "\t")
			}
			return inner, nil
		}
	}
	// Bare word (e.g. name = openai without quotes): accept as-is.
	if strings.ContainsAny(val, " \t") {
		return "", fmt.Errorf("line %d: string value with spaces must be quoted: %s", lineno, val)
	}
	return val, nil
}

func parseInt(val string, lineno int) (int, error) {
	s, err := parseString(val, lineno)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("line %d: want integer, got %s", lineno, val)
	}
	return n, nil
}

func stripComment(line string) string {
	var (
		inSingle, inDouble bool
	)
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == '\'' && !inDouble:
			inSingle = !inSingle
		case c == '"' && !inSingle:
			// Ignore escaped quote.
			bs := 0
			for j := i - 1; j >= 0 && line[j] == '\\'; j-- {
				bs++
			}
			if bs%2 == 0 {
				inDouble = !inDouble
			}
		case c == '#' && !inSingle && !inDouble:
			return line[:i]
		}
	}
	return line
}
