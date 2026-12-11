package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

func (r *Registry) edit(ctx context.Context, raw json.RawMessage) (string, error) {
	var args struct {
		Path       string  `json:"path"`
		OldText    string  `json:"old_text"`
		NewText    *string `json:"new_text"`
		ReplaceAll bool    `json:"replace_all"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", err
	}
	if args.OldText == "" || args.NewText == nil {
		return "", fmt.Errorf("edit requires nonempty old_text and a new_text string (use an empty string for deletion)")
	}

	// Sessions can edit the same shared tool. Hold the lock across the read
	// and replacement, including concurrent write and save_tool calls.
	r.fileMu.Lock()
	defer r.fileMu.Unlock()
	root, name, err := r.openPath(args.Path)
	if err != nil {
		return "", err
	}
	defer root.Close()
	info, err := root.Stat(name)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", args.Path)
	}
	// Rename must replace the target of an in-root symlink, preserving the link.
	entry, err := root.Lstat(name)
	if err != nil {
		return "", err
	}
	if entry.Mode()&os.ModeSymlink != 0 {
		base, err := filepath.EvalSymlinks(root.Name())
		if err != nil {
			return "", err
		}
		target, err := filepath.EvalSymlinks(filepath.Join(base, name))
		if err != nil {
			return "", err
		}
		name, err = filepath.Rel(base, target)
		if err != nil || !filepath.IsLocal(name) {
			return "", fmt.Errorf("edit target escapes its directory")
		}
	}
	f, err := root.OpenFile(name, os.O_RDWR, 0)
	if err != nil {
		return "", err
	}
	current, err := f.Stat()
	if err != nil || !os.SameFile(current, info) {
		f.Close()
		return "", fmt.Errorf("edit target changed: %s", args.Path)
	}
	data, err := io.ReadAll(f)
	f.Close()
	if err != nil {
		return "", err
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", fmt.Errorf("%s must be a UTF-8 text file", args.Path)
	}
	updated, count, err := replaceFileText(string(data), args.OldText, *args.NewText, args.ReplaceAll)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := writeFileAtomic(root, name, []byte(updated), info.Mode().Perm(), true); err != nil {
		return "", err
	}
	return fmt.Sprintf("edited %s (%d matches replaced)", args.Path, count), nil
}

func replaceFileText(text, old, replacement string, all bool) (string, int, error) {
	count := strings.Count(text, old)
	if count == 0 && strings.Contains(old, "\n") && !strings.Contains(old, "\r") {
		old = strings.ReplaceAll(old, "\n", "\r\n")
		count = strings.Count(text, old)
	}
	if count == 0 {
		return "", 0, fmt.Errorf("old_text was not found; read the relevant lines and copy the current text")
	}
	if count > 1 && !all {
		return "", 0, fmt.Errorf("found %d matches; include more surrounding text or set replace_all=true", count)
	}
	if !strings.Contains(replacement, "\n") {
		return strings.ReplaceAll(text, old, replacement), count, nil
	}
	// Align multiline replacements with the matched line, even for a
	// single-line search. Leave every byte outside the match untouched.
	lf := strings.ReplaceAll(replacement, "\r\n", "\n")
	crlf := strings.ReplaceAll(lf, "\n", "\r\n")
	var out strings.Builder
	end, lineEnd := 0, -1
	lineReplacement := replacement
	for i := 0; i < count; i++ {
		start := end + strings.Index(text[end:], old)
		if start > lineEnd {
			next := strings.IndexByte(text[start:], '\n')
			lineEnd = start + next
			terminator := lineEnd
			if next < 0 {
				lineEnd = len(text)
				terminator = strings.LastIndexByte(text, '\n')
			}
			switch {
			case terminator < 0:
				lineReplacement = replacement
			case terminator > 0 && text[terminator-1] == '\r':
				lineReplacement = crlf
			default:
				lineReplacement = lf
			}
		}
		out.WriteString(text[end:start])
		out.WriteString(lineReplacement)
		end = start + len(old)
	}
	out.WriteString(text[end:])
	return out.String(), count, nil
}
