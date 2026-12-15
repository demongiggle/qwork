package tools

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const (
	savedToolsManifest = "manifest.json"
	maxSavedToolBytes  = 256 * 1024
	maxCatalogTools    = 50
	maxDescRunes       = 240
	maxUsageRunes      = 160
	maxTagRunes        = 32
	maxTagCount        = 8
)

// SavedTool describes a reusable script stored under tools/.
type SavedTool struct {
	File        string   `json:"file"`
	Description string   `json:"description"`
	Usage       string   `json:"usage"`
	Tags        []string `json:"tags,omitempty"`
	UpdatedAt   string   `json:"updated_at,omitempty"`
}

type savedToolManifest struct {
	Version int         `json:"version"`
	Tools   []SavedTool `json:"tools"`
}

func (r *Registry) openToolsRoot() (*os.Root, error) {
	return openCheckedRoot(r.tools)
}

func validateSavedToolName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", fmt.Errorf("name is required")
	}
	if len(name) > 80 {
		return "", fmt.Errorf("tool name %q exceeds 80 characters", name)
	}
	if strings.EqualFold(name, savedToolsManifest) {
		return "", fmt.Errorf("tool name %q is reserved", name)
	}
	if strings.HasSuffix(strings.ToLower(name), ".tmp") {
		return "", fmt.Errorf("tool name %q cannot end with .tmp", name)
	}
	if strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
		return "", fmt.Errorf("tool name %q must be a single filename without path separators", name)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if i == 0 && !isAlphaNum {
			return "", fmt.Errorf("tool name %q must start with a letter or digit", name)
		}
		if !isAlphaNum && c != '.' && c != '_' && c != '-' {
			return "", fmt.Errorf("tool name %q contains invalid character %q (use letters, digits, '.', '_', '-')", name, c)
		}
	}
	return name, nil
}

func normalizeSingleLine(s string, maxRunes int) string {
	cleaned := strings.Join(strings.Fields(s), " ")
	if maxRunes <= 0 {
		return cleaned
	}
	runes := []rune(cleaned)
	if len(runes) <= maxRunes {
		return cleaned
	}
	if maxRunes == 1 {
		return "…"
	}
	return string(runes[:maxRunes-1]) + "…"
}

func normalizeTags(tags []string) []string {
	if len(tags) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(tags))
	out := make([]string, 0, len(tags))
	for _, raw := range tags {
		tag := normalizeSingleLine(raw, maxTagRunes)
		if tag == "" {
			continue
		}
		key := strings.ToLower(tag)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, tag)
		if len(out) >= maxTagCount {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func loadManifest(root *os.Root) (savedToolManifest, bool) {
	data, err := root.ReadFile(savedToolsManifest)
	if err != nil {
		return savedToolManifest{Version: 1}, false
	}
	var m savedToolManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return savedToolManifest{Version: 1}, false
	}
	if m.Version <= 0 {
		m.Version = 1
	}
	return m, true
}

func writeFileAtomic(root *os.Root, name string, data []byte, perm os.FileMode, preserveMode bool) error {
	tmpName := filepath.Join(filepath.Dir(name), ".qwork-"+rand.Text()+".tmp")
	createMode := perm
	if preserveMode {
		createMode = 0o600
	}
	f, err := root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, createMode)
	if err != nil {
		return err
	}
	defer root.Remove(tmpName)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if preserveMode {
		if err := f.Chmod(perm); err != nil {
			f.Close()
			return err
		}
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return root.Rename(tmpName, name)
}

func writeManifest(root *os.Root, m savedToolManifest) error {
	m.Version = 1
	sort.Slice(m.Tools, func(i, j int) bool {
		return m.Tools[i].File < m.Tools[j].File
	})
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeFileAtomic(root, savedToolsManifest, data, 0o644, false)
}

func isRegularInRoot(root *os.Root, name string) bool {
	info, err := root.Stat(name)
	return err == nil && info.Mode().IsRegular()
}

func (r *Registry) saveTool(name, description, usage string, tags []string, content string) (string, error) {
	file, err := validateSavedToolName(name)
	if err != nil {
		return "", err
	}
	desc := normalizeSingleLine(description, maxDescRunes)
	if desc == "" {
		return "", fmt.Errorf("description is required")
	}
	use := normalizeSingleLine(usage, maxUsageRunes)
	if use == "" {
		return "", fmt.Errorf("usage is required")
	}
	if strings.TrimSpace(content) == "" {
		return "", fmt.Errorf("content is required")
	}
	if len(content) > maxSavedToolBytes {
		return "", fmt.Errorf("tool content exceeds %d byte limit", maxSavedToolBytes)
	}

	r.fileMu.Lock()
	defer r.fileMu.Unlock()

	root, err := r.openToolsRoot()
	if err != nil {
		return "", err
	}
	defer root.Close()

	existed := false
	if info, err := root.Lstat(file); err == nil {
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("cannot overwrite non-regular file %q in tools/", file)
		}
		existed = true
	} else if !os.IsNotExist(err) {
		return "", err
	}

	perm := os.FileMode(0o644)
	if strings.HasPrefix(content, "#!") {
		perm = 0o755
	}
	if err := writeFileAtomic(root, file, []byte(content), perm, false); err != nil {
		return "", err
	}

	m, _ := loadManifest(root)
	kept := make([]SavedTool, 0, len(m.Tools)+1)
	for _, entry := range m.Tools {
		if entry.File == "" || entry.File == file {
			continue
		}
		if _, err := validateSavedToolName(entry.File); err != nil {
			continue
		}
		if !isRegularInRoot(root, entry.File) {
			continue
		}
		kept = append(kept, entry)
	}
	kept = append(kept, SavedTool{
		File:        file,
		Description: desc,
		Usage:       use,
		Tags:        normalizeTags(tags),
		UpdatedAt:   time.Now().UTC().Format(time.RFC3339),
	})
	m.Tools = kept
	if err := writeManifest(root, m); err != nil {
		return "", err
	}

	action := "Saved"
	if existed {
		action = "Updated"
	}
	return fmt.Sprintf("%s reusable tool tools/%s (%d bytes) and updated manifest.json.", action, file, len(content)), nil
}

func (r *Registry) deleteTool(name string) (string, error) {
	query := strings.TrimSpace(name)
	if query == "" {
		return "", fmt.Errorf("name is required")
	}
	if strings.Contains(query, "..") || strings.ContainsAny(query, `/\`) || strings.EqualFold(query, savedToolsManifest) {
		return "", fmt.Errorf("invalid tool name %q", name)
	}

	r.fileMu.Lock()
	defer r.fileMu.Unlock()

	root, err := r.openToolsRoot()
	if err != nil {
		return "", err
	}
	defer root.Close()

	m, hasManifest := loadManifest(root)
	candidates := map[string]struct{}{}
	for _, entry := range m.Tools {
		if _, err := validateSavedToolName(entry.File); err == nil {
			candidates[entry.File] = struct{}{}
		}
	}
	if entries, err := fs.ReadDir(root.FS(), "."); err == nil {
		for _, e := range entries {
			n := e.Name()
			if shouldSkipToolEntry(n) || e.IsDir() {
				continue
			}
			if info, err := root.Lstat(n); err == nil && info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
				candidates[n] = struct{}{}
			}
		}
	}

	target := ""
	if _, ok := candidates[query]; ok {
		target = query
	} else {
		var matches []string
		for c := range candidates {
			if strings.TrimSuffix(c, filepath.Ext(c)) == query {
				matches = append(matches, c)
			}
		}
		sort.Strings(matches)
		switch len(matches) {
		case 0:
			return "", fmt.Errorf("saved tool %q not found in tools/", query)
		case 1:
			target = matches[0]
		default:
			return "", fmt.Errorf("ambiguous tool name %q: matches %s; specify the exact filename", query, strings.Join(matches, ", "))
		}
	}

	if info, err := root.Lstat(target); err == nil {
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("refusing to delete non-regular file %q in tools/", target)
		}
		if err := root.Remove(target); err != nil && !os.IsNotExist(err) {
			return "", err
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}

	if hasManifest {
		kept := make([]SavedTool, 0, len(m.Tools))
		for _, entry := range m.Tools {
			if entry.File == "" || entry.File == target {
				continue
			}
			if !isRegularInRoot(root, entry.File) {
				continue
			}
			kept = append(kept, entry)
		}
		m.Tools = kept
		if err := writeManifest(root, m); err != nil {
			return "", err
		}
	}

	return fmt.Sprintf("Deleted saved tool tools/%s.", target), nil
}

func shouldSkipToolEntry(name string) bool {
	if name == "" || strings.HasPrefix(name, ".") {
		return true
	}
	if strings.EqualFold(name, savedToolsManifest) {
		return true
	}
	if strings.HasSuffix(strings.ToLower(name), ".tmp") {
		return true
	}
	return false
}

// ListSavedTools returns a sorted catalog of reusable scripts present in tools/,
// reconciling manifest.json against regular files on disk.
func (r *Registry) ListSavedTools() ([]SavedTool, error) {
	r.fileMu.Lock()
	defer r.fileMu.Unlock()

	root, err := r.openToolsRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()

	m, _ := loadManifest(root)
	byFile := make(map[string]SavedTool, len(m.Tools))
	for _, entry := range m.Tools {
		if entry.File != "" {
			byFile[entry.File] = entry
		}
	}

	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	out := make([]SavedTool, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if shouldSkipToolEntry(name) || e.IsDir() {
			continue
		}
		info, err := root.Stat(name)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if meta, ok := byFile[name]; ok {
			meta.File = name
			meta.Description = normalizeSingleLine(meta.Description, maxDescRunes)
			if meta.Description == "" {
				meta.Description = extractLeadingSummary(root, name)
			}
			meta.Usage = normalizeSingleLine(meta.Usage, maxUsageRunes)
			if meta.Usage == "" {
				meta.Usage = defaultToolUsage(name)
			}
			meta.Tags = normalizeTags(meta.Tags)
			out = append(out, meta)
			continue
		}
		out = append(out, SavedTool{
			File:        name,
			Description: extractLeadingSummary(root, name),
			Usage:       defaultToolUsage(name),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].File < out[j].File
	})
	return out, nil
}

// SavedToolsSummary formats a compact, deterministic catalog of saved tools for
// injection into the agent's runtime system prompt.
func (r *Registry) SavedToolsSummary() string {
	list, err := r.ListSavedTools()
	if err != nil || len(list) == 0 {
		return ""
	}
	limit := len(list)
	if limit > maxCatalogTools {
		limit = maxCatalogTools
	}
	var sb strings.Builder
	for i := 0; i < limit; i++ {
		if i > 0 {
			sb.WriteByte('\n')
		}
		t := list[i]
		sb.WriteString("- ")
		sb.WriteString(t.File)
		sb.WriteString(": ")
		sb.WriteString(t.Description)
		if len(t.Tags) > 0 {
			sb.WriteString(" [")
			sb.WriteString(strings.Join(t.Tags, ", "))
			sb.WriteByte(']')
		}
		if t.Usage != "" {
			sb.WriteString(" Usage: `")
			sb.WriteString(t.Usage)
			sb.WriteByte('`')
		}
	}
	if len(list) > maxCatalogTools {
		fmt.Fprintf(&sb, "\n- ... (+%d more tools in QWORK_TOOLS_DIR; inspect with shell or read)", len(list)-maxCatalogTools)
	}
	return sb.String()
}

func defaultToolUsage(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if runtime.GOOS == "windows" {
		switch ext {
		case ".py":
			return `python "%QWORK_TOOLS_DIR%\` + name + `"`
		case ".sh":
			return `sh "$QWORK_TOOLS_DIR/` + name + `"`
		case ".js", ".mjs":
			return `node "%QWORK_TOOLS_DIR%\` + name + `"`
		case ".bat", ".cmd":
			return `"%QWORK_TOOLS_DIR%\` + name + `"`
		default:
			return `"%QWORK_TOOLS_DIR%\` + name + `"`
		}
	}
	switch ext {
	case ".py":
		return `python3 "$QWORK_TOOLS_DIR/` + name + `"`
	case ".sh":
		return `sh "$QWORK_TOOLS_DIR/` + name + `"`
	case ".js", ".mjs":
		return `node "$QWORK_TOOLS_DIR/` + name + `"`
	case ".bat", ".cmd":
		return `"%QWORK_TOOLS_DIR%\` + name + `"`
	default:
		return `"$QWORK_TOOLS_DIR/` + name + `"`
	}
}

func extractLeadingSummary(root *os.Root, name string) string {
	f, err := root.Open(name)
	if err != nil {
		return "Reusable script in tools/"
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, 4096))
	if err != nil || len(buf) == 0 {
		return "Reusable script in tools/"
	}
	lines := strings.Split(string(buf), "\n")
	if len(lines) > 20 {
		lines = lines[:20]
	}
	inTripleQuote := false
	quoteDelim := ""
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#!") {
			continue
		}
		if inTripleQuote {
			if idx := strings.Index(line, quoteDelim); idx >= 0 {
				line = strings.TrimSpace(line[:idx])
				inTripleQuote = false
			}
			if s := normalizeSingleLine(line, 160); s != "" {
				return s
			}
			continue
		}
		if strings.HasPrefix(line, `"""`) || strings.HasPrefix(line, `'''`) {
			quoteDelim = line[:3]
			rest := strings.TrimSpace(line[3:])
			if idx := strings.Index(rest, quoteDelim); idx >= 0 {
				rest = strings.TrimSpace(rest[:idx])
			} else {
				inTripleQuote = true
			}
			if s := normalizeSingleLine(rest, 160); s != "" {
				return s
			}
			continue
		}
		for _, prefix := range []string{"#", "//", "--", "REM ", "rem ", "::"} {
			if strings.HasPrefix(line, prefix) {
				trimmed := strings.TrimSpace(strings.TrimLeft(line[len(prefix):], "#/-:* "))
				if s := normalizeSingleLine(trimmed, 160); s != "" {
					return s
				}
				break
			}
		}
		// Stop scanning once actual code starts.
		if !strings.HasPrefix(line, "#") && !strings.HasPrefix(line, "//") && !strings.HasPrefix(line, "--") &&
			!strings.HasPrefix(line, "REM ") && !strings.HasPrefix(line, "rem ") && !strings.HasPrefix(line, "::") {
			break
		}
	}
	return "Reusable script in tools/"
}
