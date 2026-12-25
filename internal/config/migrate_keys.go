package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/DemonGiggle/qwork/internal/credentialfile"
)

// MigrateKeys is an explicit, offline operation. Normal startup and the web
// editor never interpret an obsolete key value or create credential files.
// Validate the complete replacement before the atomic configuration swap.
func MigrateKeys(path string) (int, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return 0, errors.New("expected a regular configuration file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, errors.New("cannot read configuration")
	}
	original := Config{Path: path, source: string(data)}
	lines := strings.SplitAfter(original.source, "\n")
	type source struct {
		line                int
		section, key, value string
	}
	var changes []source
	section := ""
	paths := map[string]bool{}
	legacy := map[string]bool{}
	for i, raw := range lines {
		line := strings.TrimSpace(stripComment(raw))
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}
		if section != "provider" && !strings.HasPrefix(section, "providers.") && !strings.HasPrefix(section, "image_gen.") {
			continue
		}
		key, val, ok := splitKeyVal(line)
		if !ok {
			continue
		}
		switch key {
		case "api_key_path":
			value, err := parseString(val, i+1)
			if err != nil {
				return 0, fmt.Errorf("line %d: invalid api_key_path", i+1)
			}
			if strings.TrimSpace(value) != "" {
				paths[section] = true
			} else {
				// Remove blank placeholders only when replacing a legacy source.
				changes = append(changes, source{i, section, key, ""})
			}
		case "api_key", "api_key_env":
			value, err := parseString(val, i+1)
			quoted := val[0] == '"' || val[0] == '\''
			if err != nil || (quoted && (len(val) < 2 || val[len(val)-1] != val[0])) ||
				strings.ContainsAny(value, "\r\n\x00") || !utf8.ValidString(value) || len(value) >= maxAPIKeyFileBytes {
				return 0, fmt.Errorf("line %d: invalid legacy credential. Set api_key_path manually", i+1)
			}
			value = strings.TrimSpace(value)
			if value != "" {
				if legacy[section] {
					return 0, fmt.Errorf("line %d: conflicting credentials. Keep just one api_key_path", i+1)
				}
				legacy[section] = true
			}
			changes = append(changes, source{i, section, key, value})
		}
	}
	var created []string
	committed := false
	defer func() {
		if !committed {
			for _, name := range created {
				os.Remove(name)
			}
		}
	}()
	changed := false
	for _, c := range changes {
		i, section := c.line, c.section
		if c.key == "api_key_path" && !legacy[section] {
			continue
		}
		changed = true
		raw := lines[i]
		var replacement string
		switch {
		case c.value == "":
		case c.key == "api_key_env" && paths[section] && strings.HasPrefix(section, "image_gen."):
			// The image provider already preferred its configured file.
		case paths[section]:
			return 0, fmt.Errorf("line %d: conflicting credentials. Keep just one api_key_path", i+1)
		case c.key == "api_key_env" && c.value == "-":
			replacement = `auth = "none"`
		case c.key == "api_key_env":
			// Never materialize arbitrary environment variables named in a TOML file.
			return 0, fmt.Errorf("line %d: replace api_key_env with api_key_path to a one-line file before migrating. Environment values are never copied", i+1)
		default:
			file, err := credentialfile.CreateTemp(filepath.Dir(path), ".qwork-key-")
			if err != nil {
				return 0, errors.New("could not create a private key file beside the configuration")
			}
			created = append(created, file.Name())
			_, writeErr := file.WriteString(c.value + "\n")
			if errors.Join(writeErr, file.Sync(), file.Close()) != nil {
				return 0, errors.New("could not save a private key file")
			}
			replacement = fmt.Sprintf("api_key_path = %q", filepath.Base(file.Name()))
		}
		ending := raw[len(strings.TrimRight(raw, "\r\n")):]
		if comment := raw[len(stripComment(raw)):]; comment != "" {
			ending = " " + comment
		}
		lines[i] = replacement + ending
	}
	next := Defaults()
	next.Path = path
	next.source = strings.Join(lines, "")
	if err := parseInto(&next, next.source); err != nil {
		return 0, errors.New("invalid configuration. Review provider settings before migrating")
	}
	if !changed {
		return 0, nil
	}
	if err := applyKeySources(&next, filepath.Dir(path)); err != nil {
		return 0, errors.New("invalid credential source. Check key files and authentication settings")
	}
	if err := original.Commit(next); err != nil {
		return 0, err
	}
	committed = true
	return len(created), nil
}
