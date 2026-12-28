package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/DemonGiggle/qwork/internal/docx"
	"github.com/DemonGiggle/qwork/internal/llm"
)

const docxExampleBlocks = `[{"type":"heading","text":"Overview"},{"type":"paragraph","text":"This report summarizes quarterly sales."}]`

func docxToolSchema() llm.Tool {
	textBlock := map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"type", "text"},
		"properties": map[string]any{
			"type":  map[string]any{"type": "string", "enum": []string{"heading", "subheading", "paragraph", "bullet", "number"}},
			"text":  map[string]any{"type": "string", "minLength": 1, "description": "Actual nonblank document text. Use **bold** for emphasis. One item per list block, without a marker."},
			"align": map[string]any{"type": "string", "enum": []string{"left", "center", "right", "justify"}},
		},
	}
	tableBlock := map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"type", "rows"},
		"properties": map[string]any{
			"type": map[string]any{"type": "string", "enum": []string{"table"}},
			"rows": map[string]any{"description": "First row is the header. Use the same number of strings in every row.", "type": "array", "minItems": 1,
				"items": map[string]any{"type": "array", "minItems": 1, "maxItems": 63, "items": map[string]any{"type": "string"}}},
		},
	}
	pageBreak := map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"type"},
		"properties": map[string]any{"type": map[string]any{"type": "string", "enum": []string{"page_break"}}},
	}
	return llm.Tool{Name: "generate_docx", Description: "Create or replace an editable Word .docx locally. Supply the complete document in reading order. Each heading, subheading, paragraph, bullet and number needs its own text. Tables need rows. Only page_break takes a type alone. Returns the workspace filename.", Parameters: map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"filename", "blocks"},
		"properties": map[string]any{
			"filename": strParam("Plain workspace basename ending in .docx, e.g. report.docx. Reusing it replaces the file."),
			"title":    strParam("Document title, shown once at the top."),
			"subtitle": strParam("Optional date, author or short summary."),
			"blocks": map[string]any{
				"type": "array", "minItems": 1, "description": "A short report might use " + docxExampleBlocks,
				"items": map[string]any{"type": "object", "anyOf": []any{textBlock, tableBlock, pageBreak}},
			},
		},
	}}
}

var docxName = regexp.MustCompile(`^[\pL\pN][\pL\pM\pN ._-]*[.]docx$`)

func (r *Registry) generateDOCX(raw json.RawMessage) (string, error) {
	var spec struct {
		Filename string `json:"filename"`
		docx.Document
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&spec); err != nil {
		return "", fmt.Errorf("invalid generate_docx input: %w", err)
	}
	if !docxName.MatchString(spec.Filename) || strings.Contains(spec.Filename, "..") {
		return "", fmt.Errorf("use a plain .docx filename such as report.docx (no directories)")
	}
	data, err := spec.Document.Encode()
	if err != nil {
		if errors.Is(err, docx.ErrMissingText) {
			return "", fmt.Errorf("%w. Supply nonblank text inside every heading, subheading, paragraph, bullet and number. Changing the title or subtitle cannot fix missing block text. Valid blocks look like %s", err, docxExampleBlocks)
		}
		return "", err
	}
	return r.saveGeneratedFile("generate_docx", spec.Filename, data)
}

func editDOCXSchema() llm.Tool {
	return llm.Tool{Name: "edit_docx", Description: "Edit an existing Word template without rebuilding it. First read the .docx to get paragraph numbers and exact text. All edits must match the original without overlapping. Keeps styles, table structure and field definitions. Does not refresh generated fields.", Parameters: map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"path", "edits"},
		"properties": map[string]any{
			"path":        strParam("Existing workspace .docx path, e.g. uploads/template.docx."),
			"output_path": strParam("New workspace .docx path to keep the original. Omit to update in place."),
			"edits": map[string]any{"type": "array", "minItems": 1, "maxItems": 256, "items": map[string]any{
				"type": "object", "additionalProperties": false, "required": []string{"old_text", "new_text"},
				"properties": map[string]any{
					"paragraph": intParam("Optional 1-based paragraph number from read, including table cells."),
					"old_text":  strParam("Exact text within a single editable paragraph. Use empty string plus paragraph number for an empty cell or paragraph."),
					"new_text":  strParam("Plain replacement text, no Markdown. Empty string deletes the matched text."),
				},
			}},
		},
	}}
}

func (r *Registry) editDOCX(ctx context.Context, raw json.RawMessage) (string, error) {
	var args struct {
		Path   string      `json:"path"`
		Output string      `json:"output_path"`
		Edits  []docx.Edit `json:"edits"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&args); err != nil {
		return "", err
	}
	if args.Output == "" {
		args.Output = args.Path
	}
	for _, p := range []string{args.Path, args.Output} {
		if !filepath.IsLocal(p) || !strings.EqualFold(filepath.Ext(p), ".docx") || strings.Contains(p, ":") {
			return "", fmt.Errorf("expected a workspace-relative .docx path")
		}
	}
	r.fileMu.Lock()
	defer r.fileMu.Unlock()
	root, err := r.OpenWorkspace()
	if err != nil {
		return "", err
	}
	defer root.Close()
	info, err := root.Lstat(args.Path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("DOCX input must be a regular file")
	}
	inPlace := args.Output == args.Path
	if !inPlace {
		if _, err := root.Lstat(args.Output); !os.IsNotExist(err) {
			return "", fmt.Errorf("output_path must name a new file")
		}
	}
	data, err := root.ReadFile(args.Path)
	if err != nil {
		return "", err
	}
	t, err := docx.Open(data)
	if err != nil {
		return "", err
	}
	updated, err := t.Apply(args.Edits)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := writeFileAtomic(root, args.Output, updated, info.Mode().Perm(), inPlace); err != nil {
		return "", err
	}
	return args.Output, nil
}
