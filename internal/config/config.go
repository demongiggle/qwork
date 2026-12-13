// Package config — minimal qwork.toml loader.
//
// Portable per docs/constitution.md: default reads ./qwork.toml only.
// No home-dir, no system-global, no layering.
//
// The default provider and optional [providers.<name>] entries form the web
// catalog. Providers supply their own model lists at runtime.
package config

import (
	"fmt"
	"os"
	"slices"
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
	ImageGen  ImageGen
	Server    Server
	Agent     Agent
	Provider  Provider
	Providers []Provider
}

// Defaults used when no file is found (keeps `qwork` runnable with no key).
func Defaults() Config {
	return Config{
		Server:   Server{Listen: "127.0.0.1:7788"},
		Agent:    Agent{MaxSteps: 32},
		Provider: Provider{Name: "echo", Model: "echo"},
	}
}

// ProviderSecrets returns the known credentials for model-bound filtering.
func (cfg Config) ProviderSecrets() []string {
	secrets := []string{cfg.Provider.APIKey}
	for _, p := range cfg.ImageGen.Providers {
		secrets = append(secrets, p.Key)
	}
	for _, p := range cfg.Providers {
		secrets = append(secrets, p.APIKey)
	}
	for _, key := range []string{"OPENAI_API_KEY", "OLLAMA_API_KEY", "OPENCODE_API_KEY", "QWORK_API_KEY"} {
		secrets = append(secrets, os.Getenv(key))
	}
	return secrets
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
	for name, p := range cfg.ImageGen.Providers {
		p.Key = strings.TrimSpace(os.Getenv(p.KeyEnv))
		cfg.ImageGen.Providers[name] = p
	}
	fillProviderKey(&cfg.Provider)
	for i := range cfg.Providers {
		fillProviderKey(&cfg.Providers[i])
	}
}

func fillProviderKey(p *Provider) {
	if p.APIKey != "" {
		return
	}
	switch strings.ToLower(strings.TrimSpace(p.Name)) {
	case "openai":
		if k := strings.TrimSpace(os.Getenv("OPENAI_API_KEY")); k != "" {
			p.APIKey = k
		}
	case "ollama":
		// Local daemon usually needs no key; allow override anyway.
		if k := strings.TrimSpace(os.Getenv("OLLAMA_API_KEY")); k != "" {
			p.APIKey = k
		}
	case "opencode-go", "opencode_go", "opencode":
		// OPENCODE_API_KEY matches opencode tooling; QWORK_API_KEY is generic fallback.
		if k := strings.TrimSpace(os.Getenv("OPENCODE_API_KEY")); k != "" {
			p.APIKey = k
		} else if k := strings.TrimSpace(os.Getenv("QWORK_API_KEY")); k != "" {
			p.APIKey = k
		}
	}
}

func providerName(name string) string {
	switch name = strings.ToLower(strings.TrimSpace(name)); name {
	case "opencode_go", "opencode":
		return "opencode-go"
	case "":
		return "echo"
	default:
		return name
	}
}

// SelectProvider applies -provider using the selected connection's own credentials.
func (cfg *Config) SelectProvider(name string) {
	name = providerName(name)
	if name == providerName(cfg.Provider.Name) {
		return
	}
	for i, p := range cfg.Providers {
		if providerName(p.Name) == name {
			cfg.Provider, cfg.Providers[i] = p, cfg.Provider
			return
		}
	}
	// A flag selecting an unlisted connection replaces the default for
	// this invocation (including legacy single-provider configurations).
	cfg.Provider = Provider{Name: name}
	fillProviderKey(&cfg.Provider)
}

// parseInto parses the tiny TOML subset into cfg.
func parseInto(cfg *Config, data string) error {
	section := ""
	current := &cfg.Provider
	sawDefault := false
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
			switch {
			case section == "provider":
				current = &cfg.Provider
				if !sawDefault {
					current.Model = ""
					sawDefault = true
				}
			case strings.HasPrefix(section, "providers."):
				name := strings.TrimPrefix(section, "providers.")
				if !slices.Contains([]string{"openai", "opencode-go", "ollama", "echo"}, name) {
					return fmt.Errorf("line %d: unknown provider %q", lineno+1, name)
				}
				cfg.Providers = append(cfg.Providers, Provider{Name: name})
				current = &cfg.Providers[len(cfg.Providers)-1]
			}
			continue
		}
		key, val, ok := splitKeyVal(line)
		if !ok {
			return fmt.Errorf("line %d: want key = value, got %q", lineno+1, raw)
		}
		var err error
		if section == "image_gen" || strings.HasPrefix(section, "image_gen.") {
			err = cfg.ImageGen.set(section, key, val, lineno+1)
		} else if section == "provider" || strings.HasPrefix(section, "providers.") {
			err = applyProviderKey(current, section, key, val, lineno+1)
		} else {
			err = applyKey(cfg, section, key, val, lineno+1)
		}
		if err != nil {
			return err
		}
	}
	if cfg.Agent.MaxSteps <= 0 {
		cfg.Agent.MaxSteps = 32
	}
	if cfg.Server.Listen == "" {
		cfg.Server.Listen = "127.0.0.1:7788"
	}
	// No [provider] section: the implicit echo default only applies when no
	// [providers.*] entry exists. Otherwise the first [providers.*] entry
	// becomes the default and echo stays hidden.
	if !sawDefault && len(cfg.Providers) > 0 {
		cfg.Provider = cfg.Providers[0]
		cfg.Providers = append([]Provider(nil), cfg.Providers[1:]...)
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

	default:
		return fmt.Errorf("line %d: unknown section [%s]", lineno, section)
	}
	return nil
}

func applyProviderKey(p *Provider, section, key, val string, line int) error {
	value, err := parseString(val, line)
	if err != nil {
		return err
	}
	switch key {
	case "name":
		if section != "provider" {
			return fmt.Errorf("line %d: [%s] already specifies its provider name", line, section)
		}
		p.Name = value
	case "model":
		p.Model = value
	case "base_url":
		p.BaseURL = value
	case "api_key":
		p.APIKey = value
	case "thinking_level":
		p.ThinkingLevel, err = normalizeThinkingLevel(value)
		if err != nil {
			return fmt.Errorf("line %d: %w", line, err)
		}
	default:
		return fmt.Errorf("line %d: unknown [%s] key %q", line, section, key)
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

// ImageGen is independent of the active chat provider.
type ImageGen struct {
	Provider  string
	Providers map[string]ImageProvider
}

type ImageProvider struct {
	Model, KeyEnv string
	Key           string `json:"-"`
}

func (g *ImageGen) set(section, key, val string, line int) error {
	value, err := parseString(val, line)
	if err != nil {
		return fmt.Errorf("line %d: invalid image setting", line)
	}
	if section == "image_gen" && key == "provider" {
		g.Provider = value
		return nil
	}
	name := strings.TrimPrefix(section, "image_gen.")
	if name != "openai" && name != "gemini" {
		return fmt.Errorf("line %d: unknown image setting", line)
	}
	if g.Providers == nil {
		g.Providers = make(map[string]ImageProvider)
	}
	p := g.Providers[name]
	switch key {
	case "model":
		p.Model = value
	case "api_key_env":
		p.KeyEnv = value
	default:
		return fmt.Errorf("line %d: use model or api_key_env", line)
	}
	g.Providers[name] = p
	return nil
}
