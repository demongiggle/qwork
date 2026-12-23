// Package config — minimal qwork.toml loader.
//
// Portable per docs/constitution.md: default reads ./qwork.toml only.
// No home-dir or system-global config/state and no layering; the one
// explicit exception is a user-named api_key_path (Article 5).
//
// The default provider and optional [providers.<name>] entries form the web
// catalog. Providers supply their own model lists at runtime.
package config

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/DemonGiggle/qwork/internal/chatgptoauth"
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
// Name is the stable ID. Type defaults to the ID for legacy entries.
// Model: e.g. "gpt-5-mini" / "llama3.1".
// APIKey: empty = use env (OPENAI_API_KEY for openai; ollama needs none).
// APIKeyPath: file holding a single-line API key, read once at Load into
// APIKey. Relative paths resolve against the qwork.toml directory; ~,
// $VAR/${VAR} and %VAR% are expanded, and absolute paths are allowed
// (explicit user exception, constitution Article 5). Setting both APIKey
// and APIKeyPath for one provider is a config error.
// BaseURL: empty = provider default.
// ThinkingLevel: "" = provider default, or off/minimal/low/medium/high/xhigh
// (none = off). Echo ignores it; openai/opencode-go send reasoning_effort,
// ollama sends think.
type Provider struct {
	Name          string
	Type          string
	DisplayName   string
	APIKeyEnv     string
	Model         string
	APIKey        string
	APIKeyPath    string
	BaseURL       string
	ThinkingLevel string
}

// Config is the whole qwork.toml.
type Config struct {
	Path      string
	source    string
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
	if tokens, err := chatgptoauth.Load(""); err == nil {
		secrets = append(secrets, tokens.AccessToken, tokens.RefreshToken, tokens.IDToken)
	}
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
		if err := applyKeySources(&cfg, filepath.Dir(path)); err != nil {
			return Config{}, "", err
		}
		cfg.Path, cfg.source = path, string(data)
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
		if err := applyKeySources(&cfg, filepath.Dir(p)); err != nil {
			return Config{}, "", err
		}
		cfg.Path, cfg.source = p, string(data)
		return cfg, p, nil
	}
	if err := applyKeySources(&cfg, "."); err != nil {
		return Config{}, "", err
	}
	return cfg, "", nil
}

// applyKeySources resolves each provider's API key: api_key_path (read
// from its file, relative to configDir) beats the environment, an inline
// api_key is used as-is, and setting api_key together with api_key_path
// is an error. Image generation providers resolve the same way: an
// api_key_path file beats their api_key_env variable, which is read
// (trimmed) when no file is configured. configDir is the directory
// holding qwork.toml ("." for the default ./qwork.toml, "." also when
// no config file was found).
func applyKeySources(cfg *Config, configDir string) error {
	if configDir == "" {
		configDir = "."
	}
	for name, p := range cfg.ImageGen.Providers {
		if strings.TrimSpace(p.APIKeyPath) != "" {
			key, err := readAPIKeyFile("image_gen."+name, p.APIKeyPath, configDir)
			if err != nil {
				return err
			}
			p.Key = key
		} else {
			p.Key = strings.TrimSpace(os.Getenv(p.KeyEnv))
		}
		cfg.ImageGen.Providers[name] = p
	}
	return resolveChatKeys(cfg, configDir)
}

func resolveChatKeys(cfg *Config, configDir string) error {
	if err := resolveProviderKey(&cfg.Provider, configDir); err != nil {
		return err
	}
	for i := range cfg.Providers {
		if err := resolveProviderKey(&cfg.Providers[i], configDir); err != nil {
			return err
		}
	}
	return nil
}

func resolveProviderKey(p *Provider, configDir string) error {
	if p.Backend() == "chatgpt" && (p.APIKey != "" || p.APIKeyPath != "" || p.APIKeyEnv != "" || p.BaseURL != "") {
		return fmt.Errorf("chatgpt uses Sign in with ChatGPT and a fixed endpoint; omit API keys and base_url")
	}
	if p.APIKeyEnv != "" {
		if p.APIKey != "" || p.APIKeyPath != "" {
			return fmt.Errorf("provider %q: choose only one credential source", p.Name)
		}
		if p.APIKeyEnv == "-" {
			return nil
		}
		if !envName.MatchString(p.APIKeyEnv) {
			return fmt.Errorf("invalid api_key_env")
		}
		p.APIKey = strings.TrimSpace(os.Getenv(p.APIKeyEnv))
		if p.APIKey == "" {
			return fmt.Errorf("provider %q: missing API key environment variable", p.Name)
		}
		return nil
	}
	path := strings.TrimSpace(p.APIKeyPath)
	if path == "" {
		fillProviderKey(p)
		return nil
	}
	if strings.TrimSpace(p.APIKey) != "" {
		return fmt.Errorf("provider %q sets both api_key and api_key_path in qwork.toml: set only one", p.Name)
	}
	key, err := readAPIKeyFile(p.Name, path, configDir)
	if err != nil {
		return err
	}
	p.APIKey = key
	return nil
}

// maxAPIKeyFileBytes bounds a key-file read so a FIFO/device/oversized
// file fails fast at startup instead of hanging or exhausting memory.
const maxAPIKeyFileBytes = 64 << 10

// readAPIKeyFile loads the single-line key from path. Errors name the
// provider and the resolved path, never the file contents.
func readAPIKeyFile(providerName, rawPath, configDir string) (string, error) {
	resolved, err := expandAPIKeyPath(rawPath, configDir)
	if err != nil {
		return "", fmt.Errorf("provider %q: %w", providerName, err)
	}
	// Stat before Open: opening a FIFO would block, and a directory or
	// device must never be read as a key.
	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("provider %q: read api_key_path %s: %w", providerName, resolved, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("provider %q: api_key_path %s is not a regular file", providerName, resolved)
	}
	f, err := os.Open(resolved)
	if err != nil {
		return "", fmt.Errorf("provider %q: read api_key_path %s: %w", providerName, resolved, err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxAPIKeyFileBytes+1))
	if err != nil {
		return "", fmt.Errorf("provider %q: read api_key_path %s: %w", providerName, resolved, err)
	}
	if len(data) > maxAPIKeyFileBytes {
		return "", fmt.Errorf("provider %q: api_key_path %s is larger than %d bytes", providerName, resolved, maxAPIKeyFileBytes)
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return "", fmt.Errorf("provider %q: api_key_path %s is not a plain-text UTF-8 file (UTF-16 is not supported)", providerName, resolved)
	}
	content := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(string(data))
	var lines []string
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimPrefix(strings.TrimSpace(line), "\uFEFF")
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return "", fmt.Errorf("provider %q: api_key_path %s is empty: want a file holding one API key line", providerName, resolved)
	}
	if len(lines) > 1 {
		return "", fmt.Errorf("provider %q: api_key_path %s holds more than one line: want a file holding one API key line", providerName, resolved)
	}
	return lines[0], nil
}

// expandAPIKeyPath expands a leading ~, $VAR/${VAR} and %VAR% (the latter
// two OS-independently, so %USERPROFILE% works on Windows and $HOME on
// Linux). Unset or empty variables are a hard error naming the variable,
// never a silent empty substitution that could retarget the path
// ($MISSING/k.txt must not degenerate to /k.txt). A relative result is
// joined onto configDir, never the process cwd. filepath keeps this
// correct per-OS: backslash/drive/UNC paths on a Windows build, / paths
// on Linux.
func expandAPIKeyPath(rawPath, configDir string) (string, error) {
	p := strings.TrimSpace(rawPath)
	if strings.HasPrefix(p, "~") && p != "~" && p[1] != '/' && p[1] != '\\' {
		return "", fmt.Errorf("expand api_key_path %q: ~user expansion is not supported", rawPath)
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("expand api_key_path %q: %w", rawPath, err)
		}
		if p == "~" {
			p = home
		} else {
			p = filepath.Join(home, p[2:])
		}
	}
	var err error
	if p, err = expandDollarEnv(p); err != nil {
		return "", fmt.Errorf("expand api_key_path %q: %w", rawPath, err)
	}
	if p, err = expandPercentEnv(p); err != nil {
		return "", fmt.Errorf("expand api_key_path %q: %w", rawPath, err)
	}
	if p == "" {
		return "", fmt.Errorf("expand api_key_path %q: empty after expansion", rawPath)
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p), nil
	}
	// Windows forms that filepath.IsAbs rejects but that are not plain
	// relative paths: a drive-relative "C:keys\k.txt" would otherwise be
	// joined under configDir as a bogus relative path, and a rooted
	// "\keys\k.txt" (no volume) resolves against an unknown drive.
	if vol := filepath.VolumeName(p); vol != "" {
		return "", fmt.Errorf("expand api_key_path %q: drive-relative path %q is not supported: use an absolute path or one relative to qwork.toml", rawPath, p)
	}
	if runtime.GOOS == "windows" && (strings.HasPrefix(p, `\`) || strings.HasPrefix(p, "/")) {
		return "", fmt.Errorf("expand api_key_path %q: rooted path %q has no drive: use a fully qualified path or one relative to qwork.toml", rawPath, p)
	}
	return filepath.Join(configDir, p), nil
}

// envValue returns the named variable or an error naming it (the expanded
// value itself is never put in errors).
func envValue(name string) (string, error) {
	v, ok := os.LookupEnv(name)
	if !ok || v == "" {
		return "", fmt.Errorf("environment variable %s is unset or empty", name)
	}
	return v, nil
}

// expandDollarEnv expands $VAR and ${VAR}. A $ not followed by a variable
// name is left literal.
func expandDollarEnv(s string) (string, error) {
	if !strings.ContainsRune(s, '$') {
		return s, nil
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] != '$' {
			b.WriteByte(s[i])
			i++
			continue
		}
		name, rest, ok := scanVarName(s[i+1:])
		if !ok {
			b.WriteByte('$')
			i++
			continue
		}
		v, err := envValue(name)
		if err != nil {
			return "", err
		}
		b.WriteString(v)
		i = len(s) - len(rest)
	}
	return b.String(), nil
}

// scanVarName splits a ${VAR} or $VAR reference off the front of s.
func scanVarName(s string) (name, rest string, ok bool) {
	if strings.HasPrefix(s, "{") {
		j := strings.IndexByte(s, '}')
		if j < 0 || j == 1 {
			return "", s, false
		}
		return s[1:j], s[j+1:], true
	}
	j := 0
	for j < len(s) && (s[j] == '_' || '0' <= s[j] && s[j] <= '9' || 'a' <= s[j] && s[j] <= 'z' || 'A' <= s[j] && s[j] <= 'Z') {
		j++
	}
	if j == 0 {
		return "", s, false
	}
	return s[:j], s[j:], true
}

// expandPercentEnv expands %VAR% references from the environment.
// An unmatched % is left as-is.
func expandPercentEnv(s string) (string, error) {
	if !strings.ContainsRune(s, '%') {
		return s, nil
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] != '%' {
			b.WriteByte(s[i])
			i++
			continue
		}
		j := strings.IndexByte(s[i+1:], '%')
		if j < 0 {
			b.WriteString(s[i:])
			break
		}
		name := s[i+1 : i+1+j]
		if name == "" {
			b.WriteByte('%')
		} else {
			v, err := envValue(name)
			if err != nil {
				return "", err
			}
			b.WriteString(v)
		}
		i += j + 2
	}
	return b.String(), nil
}

func fillProviderKey(p *Provider) {
	if p.APIKey != "" {
		return
	}
	switch p.Backend() {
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

var envName = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]*$")
var providerID = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,63}$")

func ValidID(id string) bool  { return providerID.MatchString(id) && providerName(id) == id }
func (p Provider) ID() string { return providerName(p.Name) }
func (p Provider) Backend() string {
	if p.Type != "" {
		return providerName(p.Type)
	}
	return p.ID()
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
				if !ValidID(name) {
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
	entries := cfg.Providers
	if sawDefault {
		entries = append([]Provider{cfg.Provider}, entries...)
	}
	seen := map[string]bool{}
	for _, p := range entries {
		if seen[p.ID()] {
			return fmt.Errorf("duplicate configured provider %q", p.ID())
		}
		seen[p.ID()] = true
		if !ValidID(p.ID()) {
			return fmt.Errorf("invalid provider ID %q", p.ID())
		}
		switch p.Backend() {
		case "chatgpt", "openai", "ollama", "opencode-go", "echo":
		default:
			return fmt.Errorf("unknown provider %q: specify a supported type", p.Name)
		}
	}
	if cfg.Agent.MaxSteps <= 0 {
		cfg.Agent.MaxSteps = 32
	}
	if cfg.Server.Listen == "" {
		cfg.Server.Listen = "127.0.0.1:7788"
	}
	if err := cfg.Provider.normalizeThinking(); err != nil {
		return err
	}
	for i := range cfg.Providers {
		if err := cfg.Providers[i].normalizeThinking(); err != nil {
			return err
		}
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
			p.DisplayName = value
			return nil
		}
		p.Name = value
	case "display_name":
		p.DisplayName = value
	case "type":
		p.Type = value
	case "api_key_env":
		p.APIKeyEnv = value
	case "model":
		p.Model = value
	case "base_url":
		p.BaseURL = value
	case "api_key":
		p.APIKey = value
	case "api_key_path":
		p.APIKeyPath = value
	case "thinking_level":
		// Validate after the whole section, since type may follow this key.
		p.ThinkingLevel = value
	default:
		return fmt.Errorf("line %d: unknown [%s] key %q", line, section, key)
	}
	return nil
}

func (p *Provider) normalizeThinking() error {
	if p.Backend() == "chatgpt" {
		// The signed-in model catalog determines supported effort IDs at runtime.
		p.ThinkingLevel = strings.TrimSpace(p.ThinkingLevel)
		if p.ThinkingLevel != "" && !ValidID(p.ThinkingLevel) {
			return fmt.Errorf("invalid ChatGPT thinking level")
		}
		return nil
	}
	level, err := normalizeThinkingLevel(p.ThinkingLevel)
	p.ThinkingLevel = level
	return err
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
				// Minimal escapes, in a single left-to-right pass so an
				// escaped backslash is consumed once and never reprocessed
				// (e.g. "C:\\Users\\me\\new\\k.txt" must not turn \n into a
				// newline). Unknown escapes are preserved verbatim.
				var b strings.Builder
				b.Grow(len(inner))
				for i := 0; i < len(inner); i++ {
					c := inner[i]
					if c != '\\' || i+1 >= len(inner) {
						b.WriteByte(c)
						continue
					}
					i++
					switch inner[i] {
					case '"':
						b.WriteByte('"')
					case '\\':
						b.WriteByte('\\')
					case 'n':
						b.WriteByte('\n')
					case 't':
						b.WriteByte('\t')
					default:
						b.WriteByte('\\')
						b.WriteByte(inner[i])
					}
				}
				inner = b.String()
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

// ImageProvider is one [image_gen.<name>] block. KeyEnv names the
// environment variable holding the key; APIKeyPath instead points at a
// one-line key file read once at Load (same rules as chat providers,
// and it wins over KeyEnv when both are set). Key holds the resolved
// key and never serializes.
type ImageProvider struct {
	Model, KeyEnv, APIKeyPath string
	Key                       string `json:"-"`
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
	case "api_key_path":
		p.APIKeyPath = value
	default:
		return fmt.Errorf("line %d: use model, api_key_env or api_key_path", line)
	}
	g.Providers[name] = p
	return nil
}
