// Package tools — minimal local tool registry ported from
// qcode/internal/tools (commit a0ec122).
//
// v0.1 ships three tools only:
//   - read:  read a file (path, offset, limit)
//   - write: create/overwrite a file (path, content)
//   - shell: run a shell command, capture combined output (command)
//
// Path handling is intentionally conservative: absolute-clean + symlink
// eval, must stay under root (workspace). This mirrors qcode's
// secure-path idea without the full grant/sandbox stack.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/DemonGiggle/qwork/internal/llm"
)

const (
	maxOutput   = 64 * 1024
	shellTimout = 30 * time.Second
)

// Registry implements agent.Toolset.
type Registry struct {
	root     string
	mu       sync.RWMutex
	disabled map[string]bool
}

func New(root string) (*Registry, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if canon, evalErr := filepath.EvalSymlinks(abs); evalErr == nil {
		abs = canon
	}
	return &Registry{root: abs, disabled: map[string]bool{}}, nil
}

// ToolNames lists all known tools (stable order).
func (r *Registry) ToolNames() []string { return []string{"read", "write", "shell"} }

func (r *Registry) ToggleTool(name string, enabled bool) {
	r.mu.Lock()
	r.disabled[name] = !enabled
	r.mu.Unlock()
}

func (r *Registry) ToolEnabled(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return !r.disabled[name]
}

func strParam(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}
func intParam(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func (r *Registry) Schemas() []llm.Tool {
	return []llm.Tool{
		{Name: "read", Description: "Read a file under the workspace.", Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":   strParam("Workspace-relative or absolute path."),
				"offset": intParam("1-based start line, default 1."),
				"limit":  intParam("Max lines, default 200."),
			},
			"required": []string{"path"},
		}},
		{Name: "write", Description: "Create or overwrite a file under the workspace.", Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":    strParam("Workspace-relative or absolute path."),
				"content": strParam("Full file content."),
			},
			"required": []string{"path", "content"},
		}},
		{Name: "shell", Description: "Run a shell command, return combined output (truncated).", Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command": strParam(shellCommandDescription),
			},
			"required": []string{"command"},
		}},
	}
}

func (r *Registry) EnabledSchemas() []llm.Tool {
	all := r.Schemas()
	out := all[:0:0]
	for _, t := range all {
		if r.ToolEnabled(t.Name) {
			out = append(out, t)
		}
	}
	return out
}

func (r *Registry) ExecuteDetailed(ctx context.Context, call llm.ToolCall) (llm.ToolResult, error) {
	if !r.ToolEnabled(call.Name) {
		return llm.ToolResult{}, fmt.Errorf("tool %q is disabled", call.Name)
	}
	var args map[string]json.RawMessage
	if len(call.Arguments) > 0 {
		if err := json.Unmarshal(call.Arguments, &args); err != nil {
			return llm.ToolResult{}, fmt.Errorf("bad arguments for %q: %w", call.Name, err)
		}
	}
	str := func(k string) string {
		raw, ok := args[k]
		if !ok {
			return ""
		}
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return ""
		}
		return s
	}
	num := func(k string, def int) int {
		raw, ok := args[k]
		if !ok {
			return def
		}
		var n int
		if err := json.Unmarshal(raw, &n); err != nil {
			return def
		}
		return n
	}
	var content string
	var err error
	switch call.Name {
	case "read":
		content, err = r.read(str("path"), num("offset", 1), num("limit", 200))
	case "write":
		content, err = r.write(str("path"), str("content"))
	case "shell":
		content, err = r.shell(ctx, str("command"))
	default:
		err = fmt.Errorf("unknown tool %q", call.Name)
	}
	res := llm.ToolResult{ToolCallID: call.ID, Name: call.Name, Content: content}
	if err != nil {
		res.Content = "error: " + err.Error()
		res.IsError = true
	}
	return res, nil
}

// resolve keeps paths inside root.
func (r *Registry) resolve(p string) (string, error) {
	if p == "" {
		return "", fmt.Errorf("path is required")
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(r.root, p)
	}
	clean := filepath.Clean(p)
	// Eval symlinks for the existing prefix; non-existent tail stays lexical.
	base := clean
	for {
		if _, err := os.Lstat(base); err == nil {
			if canon, err := filepath.EvalSymlinks(base); err == nil {
				rel, err := filepath.Rel(r.root, strings.TrimSuffix(strings.Replace(clean, base, canon, 1), string(filepath.Separator)))
				_ = rel
				_ = err
				clean = strings.Replace(clean, base, canon, 1)
			}
			break
		}
		parent := filepath.Dir(base)
		if parent == base {
			break
		}
		base = parent
	}
	rel, err := filepath.Rel(r.root, clean)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes workspace root")
	}
	return clean, nil
}

func (r *Registry) read(p string, offset, limit int) (string, error) {
	fp, err := r.resolve(p)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(fp)
	if err != nil {
		return "", err
	}
	if offset < 1 {
		offset = 1
	}
	if limit <= 0 {
		limit = 200
	}
	lines := strings.Split(string(data), "\n")
	if offset > len(lines) {
		return "", fmt.Errorf("offset %d beyond %d lines", offset, len(lines))
	}
	end := offset - 1 + limit
	if end > len(lines) {
		end = len(lines)
	}
	out := strings.Join(lines[offset-1:end], "\n")
	if len(out) > maxOutput {
		out = out[:maxOutput] + "\n…(truncated)"
	}
	return out, nil
}

func (r *Registry) write(p, content string) (string, error) {
	fp, err := r.resolve(p)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(fp), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(fp, []byte(content), 0o644); err != nil {
		return "", err
	}
	return fmt.Sprintf("wrote %d bytes to %s", len(content), fp), nil
}

func (r *Registry) shell(ctx context.Context, command string) (string, error) {
	if strings.TrimSpace(command) == "" {
		return "", fmt.Errorf("command is required")
	}
	ctx, cancel := context.WithTimeout(ctx, shellTimout)
	defer cancel()
	cmd, err := r.shellCommand(ctx, command)
	if err != nil {
		return "", err
	}
	cmd.Dir = r.root
	out, err := cmd.CombinedOutput()
	s := string(out)
	if len(s) > maxOutput {
		s = s[:maxOutput] + "\n…(truncated)"
	}
	if err != nil {
		return s, fmt.Errorf("exit: %v\n%s", err, s)
	}
	return s, nil
}
