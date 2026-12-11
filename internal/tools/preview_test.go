package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func stubPreview(t *testing.T, stderr string, writePNG bool) {
	t.Helper()
	oldFind := previewFindBrowser
	oldRun := previewRunBrowser
	t.Cleanup(func() {
		previewFindBrowser = oldFind
		previewRunBrowser = oldRun
	})
	previewFindBrowser = func() (string, error) { return "fake-browser", nil }
	previewRunBrowser = func(ctx context.Context, browser, fileURL, pngPath string) (string, error) {
		if !strings.HasPrefix(fileURL, "file://") {
			t.Errorf("fileURL = %q", fileURL)
		}
		if writePNG {
			if err := os.WriteFile(pngPath, testPNG(t), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return stderr, nil
	}
}

func TestPreviewHTMLRequiresHTML(t *testing.T) {
	r, _ := newTestRegistry(t)
	res, err := r.ExecuteDetailed(context.Background(), call("preview_html", map[string]any{"path": "notes.txt"}))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content, ".html") {
		t.Fatalf("res = %+v", res)
	}
	if len(res.Images) != 0 {
		t.Fatalf("images = %+v", res.Images)
	}
}

func TestPreviewHTMLEscapeRejected(t *testing.T) {
	r, _ := newTestRegistry(t)
	res, _ := r.ExecuteDetailed(context.Background(), call("preview_html", map[string]any{"path": "../outside.html"}))
	if !res.IsError {
		t.Fatalf("escape accepted: %+v", res)
	}
}

func TestPreviewHTMLNoBrowser(t *testing.T) {
	r, _ := newTestRegistry(t)
	if _, err := r.write("page.html", "<html><body>hi</body></html>"); err != nil {
		t.Fatal(err)
	}
	oldFind := previewFindBrowser
	t.Cleanup(func() { previewFindBrowser = oldFind })
	previewFindBrowser = func() (string, error) {
		return "", fmt.Errorf("preview_html: no Chrome, Chromium, or Edge browser found on PATH or in standard install locations; install Chrome or Edge, or capture the page manually and inspect it with view_image")
	}
	res, err := r.ExecuteDetailed(context.Background(), call("preview_html", map[string]any{"path": "page.html"}))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content, "no Chrome") {
		t.Fatalf("res = %+v", res)
	}
}

func TestPreviewHTMLWorkingPage(t *testing.T) {
	r, _ := newTestRegistry(t)
	if _, err := r.write("ok.html", "<html><body><h1>ok</h1></body></html>"); err != nil {
		t.Fatal(err)
	}
	stubPreview(t, "", true)
	res, err := r.ExecuteDetailed(context.Background(), call("preview_html", map[string]any{"path": "ok.html"}))
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("working page failed: %q", res.Content)
	}
	if !strings.Contains(res.Content, "Previewed") || !strings.Contains(res.Content, "JavaScript errors: none") {
		t.Fatalf("content = %q", res.Content)
	}
	if len(res.Images) != 1 || res.Images[0].MediaType != "image/png" {
		t.Fatalf("images = %+v", res.Images)
	}
}

func TestPreviewHTMLSyntaxError(t *testing.T) {
	r, _ := newTestRegistry(t)
	html := "<html>\n<script>function broken( { }</script>\n</html>\n"
	if _, err := r.write("bad.html", html); err != nil {
		t.Fatal(err)
	}
	stderr := `[123:456:1211/000000.000:INFO:CONSOLE(2)] "Uncaught SyntaxError: Unexpected token '}'", source: file:///tmp/bad.html (2:5)`
	stubPreview(t, stderr, true)
	res, err := r.ExecuteDetailed(context.Background(), call("preview_html", map[string]any{"path": "bad.html"}))
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("syntax page failed: %q", res.Content)
	}
	for _, want := range []string{"bad.html:2:5", "SyntaxError", "function broken", "edit", "preview again"} {
		if !strings.Contains(res.Content, want) {
			t.Fatalf("missing %q in %q", want, res.Content)
		}
	}
	if len(res.Images) != 1 {
		t.Fatalf("images = %+v", res.Images)
	}
}

func TestPreviewHTMLMissingScreenshot(t *testing.T) {
	r, _ := newTestRegistry(t)
	if _, err := r.write("page.html", "<html></html>"); err != nil {
		t.Fatal(err)
	}
	stubPreview(t, "browser exploded", false)
	res, _ := r.ExecuteDetailed(context.Background(), call("preview_html", map[string]any{"path": "page.html"}))
	if !res.IsError || !strings.Contains(res.Content, "did not produce a screenshot") {
		t.Fatalf("res = %+v", res)
	}
}

func TestParsePreviewErrors(t *testing.T) {
	lines := []string{"<html>", "<script>function broken( { }</script>", "</html>"}
	stderr := `[1:2:0101/000000.000:INFO:CONSOLE(2)] "Uncaught SyntaxError: Unexpected token '}'", source: file:///tmp/bad.html (2:5)`
	errs := parsePreviewErrors(stderr, "bad.html", lines)
	if len(errs) != 1 {
		t.Fatalf("errs = %+v", errs)
	}
	e := errs[0]
	if e.File != "bad.html" || e.Line != 2 || e.Col != 5 {
		t.Fatalf("location = %+v", e)
	}
	if !strings.Contains(e.Message, "SyntaxError") || !strings.Contains(e.Excerpt, "function broken") {
		t.Fatalf("err = %+v", e)
	}
}

func TestPreviewFileURL(t *testing.T) {
	u := previewFileURL(filepath.Join(string(filepath.Separator), "tmp", "a b.html"))
	if !strings.HasPrefix(u, "file://") || !strings.Contains(u, "a%20b.html") {
		t.Fatalf("url = %q", u)
	}
}
