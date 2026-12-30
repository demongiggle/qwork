package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// RawProviders reads the original declarations without expanding credentials.
// Keep this data server-side. A resolved APIKey must never be written back.
func (c Config) RawProviders() []Provider {
	raw := Defaults()
	if err := parseInto(&raw, c.source); err != nil {
		return nil
	}
	return append([]Provider{raw.Provider}, raw.Providers...)
}

func (c Config) Resolve(p Provider) (Provider, error) {
	err := resolveProviderKey(&p, filepath.Dir(c.Path))
	if err == nil {
		err = p.KeyError
	}
	return p, err
}

// EditProvider prepares a candidate for validation before committing it.
// An empty id appends a section. A nil replacement deletes one.
func (c Config) EditProvider(id string, replacement *Provider) (Config, error) {
	data := c.source
	raw := c.RawProviders()
	if len(raw) == 0 {
		return Config{}, errors.New("invalid source configuration")
	}
	legacy := id != "" && raw[0].ID() == id
	if replacement != nil && (!ValidID(replacement.Name) || (id != "" && id != replacement.Name)) {
		return Config{}, errors.New("invalid provider ID")
	}
	// The first entry may be either the legacy [provider] or a named section.
	var out strings.Builder
	editing, found, hasProviders := false, false, false
	for _, line := range strings.SplitAfter(data, "\n") {
		clean := strings.TrimSpace(stripComment(line))
		if strings.HasPrefix(clean, "[") && strings.HasSuffix(clean, "]") {
			header := strings.ToLower(strings.TrimSpace(clean[1 : len(clean)-1]))
			hasProviders = hasProviders || header == "provider" || strings.HasPrefix(header, "providers.")
			editing = id != "" && ((legacy && header == "provider") || header == "providers."+id)
			if editing && !found {
				if err := writeSection(&out, replacement, header == "provider"); err != nil {
					return Config{}, err
				}
				found = true
			}
		}
		if !editing || clean == "" || strings.HasPrefix(clean, ";") {
			out.WriteString(line)
		} else if comment := line[len(stripComment(line)):]; comment != "" {
			out.WriteString(comment)
		}
	}
	if !found {
		if id != "" && (hasProviders || id != "echo") {
			return Config{}, errors.New("provider is not in the file")
		}
		if len(data) > 0 && !strings.HasSuffix(data, "\n") {
			out.WriteString("\n")
		}
		if !hasProviders && id == "" {
			out.WriteString("[provider]\nname = \"echo\"\n")
		}
		out.WriteString("\n")
		if err := writeSection(&out, replacement, false); err != nil {
			return Config{}, err
		}
	}
	next := Defaults()
	next.Path, next.source = c.Path, out.String()
	if err := parseInto(&next, next.source); err != nil {
		return Config{}, err
	}
	if err := resolveChatKeys(&next, filepath.Dir(c.Path)); err != nil {
		return Config{}, err
	}
	// Keep startup overrides in memory when editing a different connection.
	if id != c.Provider.ID() {
		if c.Provider.ID() != next.Provider.ID() {
			for i, p := range next.Providers {
				if p.ID() == c.Provider.ID() {
					next.Provider, next.Providers[i] = p, next.Provider
					break
				}
			}
		}
		if c.Provider.ID() != next.Provider.ID() {
			// An unlisted -provider is available only for this invocation.
			next.Providers = append([]Provider{next.Provider}, next.Providers...)
			next.Provider = c.Provider
		} else {
			next.Provider.Model = c.Provider.Model
			next.Provider.ThinkingLevel = c.Provider.ThinkingLevel
		}
	}
	next.ImageGen, next.Server, next.Agent = c.ImageGen, c.Server, c.Agent
	return next, nil
}

func writeSection(out *strings.Builder, p *Provider, legacy bool) error {
	if p == nil {
		return nil
	}
	if p.APIKey != "" {
		return errors.New("cannot save a resolved API key. Use api_key_path")
	}
	label := "name"
	if legacy {
		fmt.Fprintf(out, "[provider]\nname = %q\n", p.Name)
		label = "display_name"
	} else {
		fmt.Fprintf(out, "[providers.%s]\n", p.Name)
	}
	fields := [][2]string{
		{"type", p.Backend()}, {label, p.DisplayName},
		{"base_url", p.BaseURL}, {"model", p.Model}, {"thinking_level", p.ThinkingLevel},
		{"api_key_path", p.APIKeyPath}, {"api_key_ref", p.APIKeyRef},
	}
	if p.NoAuth {
		out.WriteString("auth = \"none\"\n")
	}
	if p.ContextWindow > 0 {
		fmt.Fprintf(out, "context_window = %d\n", p.ContextWindow)
	}
	for _, field := range fields {
		value := field[1]
		if value == "" {
			continue
		}
		if strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return errors.New("invalid control character")
		}
		// Match parseString's escape subset and preserve non-ASCII names verbatim.
		escaped := strings.NewReplacer("\\", "\\\\", "\"", "\\\"").Replace(value)
		fmt.Fprintf(out, "%s = \"%s\"\n", field[0], escaped)
	}
	return nil
}

var ErrChanged = errors.New("configuration changed on disk, restart QWork before editing")

func (c Config) Commit(next Config) error {
	f, err := os.CreateTemp(filepath.Dir(c.Path), ".qwork-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(next.source)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	old, err := os.ReadFile(c.Path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if string(old) != c.source {
		return ErrChanged
	}
	if info, err := os.Lstat(c.Path); err == nil && !info.Mode().IsRegular() {
		return errors.New("expected a regular config file")
	}
	return os.Rename(f.Name(), c.Path)
}
