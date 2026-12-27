package tools

import (
	"bytes"
	"context"
	"fmt"
	"image/png"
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
		t.Cleanup(func() {
			if _, err := os.Stat(filepath.Dir(pngPath)); !os.IsNotExist(err) {
				t.Error("disposable preview directory was not removed")
			}
		})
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

// Check a real renderer on request. A PNG by itself could be a blank
// page or a browser error, so check the color painted by the page script.
func TestPreviewHTMLBrowser(t *testing.T) {
	if testing.Short() || os.Getenv("QWORK_TEST_PREVIEWS") != "1" {
		t.Skip("set QWORK_TEST_PREVIEWS=1 to launch an installed browser")
	}
	r, _ := newTestRegistry(t)
	t.Setenv("OPENAI_API_KEY", "dummy-provider-value")
	t.Setenv("CUSTOM_VENDOR_AUTH", "dummy-vendor-value")
	const html = `<!doctype html><meta charset="utf-8"><body>測試 Preview<script>document.body.style.backgroundColor = "#19754b"</script>`
	if _, err := r.write("preview test.html", html); err != nil {
		t.Fatal(err)
	}
	_, images, err := r.previewHTML(t.Context(), "preview test.html")
	if err != nil {
		t.Fatal(err)
	}
	if len(images) != 1 {
		t.Fatal("missing screenshot")
	}
	img, err := png.Decode(bytes.NewReader(images[0].Data))
	if err != nil {
		t.Fatal(err)
	}
	bounds := img.Bounds()
	red, green, blue, _ := img.At(bounds.Dx()/2, bounds.Dy()/2).RGBA()
	if red>>8 != 0x19 || green>>8 != 0x75 || blue>>8 != 0x4b {
		t.Error("preview did not render the page script")
	}
}
