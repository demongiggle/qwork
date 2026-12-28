package tools

import (
	"archive/zip"
	"context"
	"encoding/json"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenerateDOCX(t *testing.T) {
	r, _ := newTestRegistry(t)
	var seen string
	r.OnMutation = func(kind string) (string, error) { seen = kind; return "snap", nil }
	const name = "營運報告 2026.docx"
	args := map[string]any{"filename": name, "title": "營運 <摘要> & 進度", "subtitle": "本季", "blocks": []map[string]any{
		{"type": "heading", "text": "指標"},
		{"type": "paragraph", "text": "銷售 **成長**\n第二行", "align": "right"},
		{"type": "bullet", "text": "檢視"},
		{"type": "number", "text": "第一"},
		{"type": "number", "text": "第二"},
		{"type": "table", "rows": [][]string{{"項目", "金額"}, {"咖啡", "100"}}},
		{"type": "page_break"},
		{"type": "number", "text": "重新編號"},
	}}
	res, err := r.ExecuteDetailed(context.Background(), call("generate_docx", args))
	if err != nil || res.IsError || res.Content != name || seen != "generate_docx" || res.Snapshot != "snap" {
		t.Fatalf("result=%+v mutation=%q err=%v", res, seen, err)
	}
	z, err := zip.OpenReader(filepath.Join(r.workspace.path, name))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	parts := map[string]string{}
	for _, file := range z.File {
		f, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if err := xml.Unmarshal(data, new(struct{})); err != nil {
			t.Fatalf("%s: %v", file.Name, err)
		}
		parts[file.Name] = string(data)
	}
	for part, fragments := range map[string][]string{
		"[Content_Types].xml":          {"document.main+xml", "styles+xml", "numbering+xml"},
		"_rels/.rels":                  {`Target="word/document.xml"`},
		"word/_rels/document.xml.rels": {`Target="styles.xml"`, `Target="numbering.xml"`},
		"word/document.xml":            {"營運 &lt;摘要&gt; &amp; 進度", `w:val="Heading1"`, `<w:jc w:val="right"/>`, "<w:b/>", "<w:br/>", "<w:tblHeader/>", "咖啡", `<w:br w:type="page"/>`, `<w:numId w:val="3"/>`},
		"word/styles.xml":              {"Microsoft JhengHei", "Heading1", "HeaderCell"},
		"word/numbering.xml":           {`w:val="bullet"`, `w:val="decimal"`, `w:numId="3"`},
	} {
		for _, s := range fragments {
			if !strings.Contains(parts[part], s) {
				t.Errorf("%s missing %s", part, s)
			}
		}
	}
}

func TestGenerateDOCXRejectsInvalidInputBeforeReplacingFile(t *testing.T) {
	r, _ := newTestRegistry(t)
	path := filepath.Join(r.workspace.path, "report.docx")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		block map[string]any
	}{
		{"../report.docx", map[string]any{"type": "paragraph", "text": "bad path"}},
		{"report.docx", map[string]any{"type": "table", "rows": [][]string{{"a", "b"}, {"x"}}}},
		{"report.docx", map[string]any{"type": "paragraph", "text": "hello", "align": "<invalid/>"}},
		{"report.docx", map[string]any{"type": "unknown"}},
		{"report.docx", map[string]any{"type": "heading"}},
	} {
		args := map[string]any{"filename": tc.name, "blocks": []any{tc.block}}
		res, err := r.ExecuteDetailed(context.Background(), call("generate_docx", args))
		if err != nil || !res.IsError {
			t.Fatalf("%v: result=%+v err=%v", tc, res, err)
		}
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "original" {
		t.Fatalf("existing document changed: %q %v", got, err)
	}
	r.ToggleTool("generate_docx", false)
	if _, err := r.ExecuteDetailed(context.Background(), call("generate_docx", nil)); err == nil {
		t.Fatal("disabled generator ran")
	}
}

func TestEditDOCXTool(t *testing.T) {
	r, _ := newTestRegistry(t)
	execute := func(name string, args map[string]any, wantErr bool) string {
		t.Helper()
		res, err := r.ExecuteDetailed(context.Background(), call(name, args))
		if err != nil || res.IsError != wantErr {
			t.Fatalf("%s: %+v %v", name, res, err)
		}
		return res.Content
	}
	execute("generate_docx", map[string]any{"filename": "template.docx", "blocks": []any{map[string]any{"type": "paragraph", "text": "Version A"}}}, false)
	var seen string
	r.OnMutation = func(kind string) (string, error) { seen = kind; return "snap", nil }
	args := map[string]any{"path": "template.docx", "output_path": "filled.docx", "edits": []any{map[string]any{"old_text": "Version A", "new_text": "Version B"}}}
	if execute("edit_docx", args, false) != "filled.docx" || seen != "edit_docx" {
		t.Fatal("missing output or mutation")
	}
	for _, name := range []string{"filled.docx", "../outside.docx", "report.txt"} {
		args["output_path"] = name
		execute("edit_docx", args, true)
	}
	delete(args, "output_path")
	args["edits"] = []any{map[string]any{"old_text": "Version A", "new_text": "C"}, map[string]any{"old_text": "missing", "new_text": "D"}}
	execute("edit_docx", args, true)
	for name, want := range map[string]string{"template.docx": "[1] Version A", "filled.docx": "[1] Version B"} {
		if got := execute("read", map[string]any{"path": name}, false); got != want {
			t.Fatalf("%s returned %q", name, got)
		}
	}
	args["edits"] = []any{map[string]any{"old_text": "Version A", "new_text": "Version C"}}
	if execute("edit_docx", args, false) != "template.docx" {
		t.Fatal("in-place edit failed")
	}
	r.ToggleTool("edit_docx", false)
	if _, err := r.ExecuteDetailed(context.Background(), call("edit_docx", args)); err == nil {
		t.Fatal("disabled edit_docx executed")
	}
}

func TestGenerateDOCXMissingBlockTextRecovery(t *testing.T) {
	r, _ := newTestRegistry(t)
	mutations := 0
	r.OnMutation = func(string) (string, error) { mutations++; return "snapshot", nil }
	args := map[string]any{
		"filename": "sample.docx", "title": "Sample Word Document", "subtitle": "A ready-to-edit example",
		"blocks": []map[string]string{{"type": "heading"}, {"type": "paragraph"}},
	}
	res, err := r.ExecuteDetailed(t.Context(), call("generate_docx", args))
	if err != nil || !res.IsError || !res.InvalidInput || !strings.Contains(res.Content, docxExampleBlocks) || mutations != 0 {
		t.Fatalf("invalid document: %+v, err=%v mutations=%d", res, err, mutations)
	}
	if _, err := os.Stat(filepath.Join(r.WorkspaceDir(), "sample.docx")); !os.IsNotExist(err) {
		t.Fatalf("unexpected output: %v", err)
	}
	args["blocks"] = json.RawMessage(docxExampleBlocks)
	res, err = r.ExecuteDetailed(t.Context(), call("generate_docx", args))
	if err != nil || res.IsError || mutations != 1 {
		t.Fatalf("corrected document: %+v, err=%v mutations=%d", res, err, mutations)
	}
	text, err := r.read(res.Content, 1, 200)
	if err != nil || !strings.Contains(text, "Overview") || !strings.Contains(text, "quarterly sales") {
		t.Fatalf("unexpected document content %q, %v", text, err)
	}
}
