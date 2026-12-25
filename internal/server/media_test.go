package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceMedia(t *testing.T) {
	dir := t.TempDir()
	s, err := New(testConfig(), dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	sess1, err := s.store.Create("one")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.tools.ForSession(sess1.ID); err != nil {
		t.Fatal(err)
	}
	sess2, err := s.store.Create("two")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.tools.ForSession(sess2.ID); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		filepath.Join("workspace", sess1.ID, "movie clip.mp4"),
		filepath.Join("workspace", sess1.ID, "private.html"),
		filepath.Join("workspace", sess2.ID, "other.png"),
		filepath.Join("tmp", sess1.ID, "scratch.png"),
		filepath.Join("tools", "tool.png"),
		"config.png",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("0123456789"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	get := func(url string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, url, nil)
		r.Header.Set("Range", "bytes=2-5")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	base := "/api/sessions/" + sess1.ID + "/media/"
	w := get(base + "movie%20clip.mp4")
	if w.Code != 206 || w.Body.String() != "2345" || w.Header().Get("Content-Type") != "video/mp4" {
		t.Fatalf("range response %d %v %q", w.Code, w.Header(), w.Body.String())
	}
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatal("missing media document sandbox")
	}
	for _, url := range []string{
		base + "private.html",
		base + "other.png",
		base + "..%2f" + sess2.ID + "%2fother.png",
		base + "..%2f..%2ftmp%2f" + sess1.ID + "%2fscratch.png",
		base + "..%2f..%2ftools%2ftool.png",
		base + "%2e%2e%2f%2e%2e%2fconfig.png",
		base + "missing.svg",
		"/api/sessions/missing-session/media/movie%20clip.mp4",
		"/api/media/movie%20clip.mp4",
	} {
		if w := get(url); w.Code != 404 {
			t.Errorf("%s: got %d, want 404", url, w.Code)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "workspace", "missing-session")); !os.IsNotExist(err) {
		t.Fatalf("media 404 created workspace dir for missing-session: %v", err)
	}
	if err := os.Symlink(filepath.Join(dir, "config.png"), filepath.Join(dir, "workspace", sess1.ID, "link.png")); err == nil {
		if w := get(base + "link.png"); w.Code != 404 {
			t.Errorf("external symlink: got %d", w.Code)
		}
	}
}

func TestWorkspaceFileDownload(t *testing.T) {
	dir := t.TempDir()
	s, err := New(testConfig(), dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	sess1, err := s.store.Create("one")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.tools.ForSession(sess1.ID); err != nil {
		t.Fatal(err)
	}
	sess2, err := s.store.Create("two")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.tools.ForSession(sess2.ID); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		filepath.Join("workspace", sess1.ID, "report.csv"),
		filepath.Join("workspace", sess1.ID, "my slides.pdf"),
		filepath.Join("workspace", sess1.ID, "page.html"),
		filepath.Join("workspace", sess1.ID, "data.bin"),
		filepath.Join("workspace", sess2.ID, "secret.csv"),
		filepath.Join("tmp", sess1.ID, "scratch.txt"),
		"config.md",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("0123456789"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	get := func(url, method string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, url, nil)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	base := "/api/sessions/" + sess1.ID + "/files/"
	for _, tc := range []struct{ url, disposition string }{
		{base + "report.csv", "attachment; filename=report.csv"},
		{base + "my%20slides.pdf", "attachment"},
		{base + "page.html", "attachment; filename=page.html"},
		{base + "data.bin", "attachment; filename=data.bin"},
	} {
		w := get(tc.url, http.MethodGet)
		if w.Code != 200 || w.Body.String() != "0123456789" {
			t.Errorf("%s: got %d %q", tc.url, w.Code, w.Body.String())
		}
		if cd := w.Header().Get("Content-Disposition"); !strings.Contains(cd, tc.disposition) {
			t.Errorf("%s: Content-Disposition %q, want %q", tc.url, cd, tc.disposition)
		}
		if ct := w.Header().Get("Content-Type"); ct != "application/octet-stream" {
			t.Errorf("%s: Content-Type %q, want application/octet-stream", tc.url, ct)
		}
		if w.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
			t.Errorf("%s: missing nosniff/sandbox headers: %v", tc.url, w.Header())
		}
	}
	// HEAD works (range-less metadata fetch) and POST is rejected.
	if w := get(base+"report.csv", http.MethodHead); w.Code != 200 || w.Body.Len() != 0 {
		t.Errorf("HEAD: got %d body %q", w.Code, w.Body.String())
	}
	if w := get(base+"report.csv", http.MethodPost); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: got %d, want 405", w.Code)
	}
	// Session workspace confines downloads: cross-session, outside workspace/, traversal, missing, legacy global route.
	for _, url := range []string{
		base + "secret.csv",
		base + "..%2f" + sess2.ID + "%2fsecret.csv",
		base + "..%2f..%2ftmp%2f" + sess1.ID + "%2fscratch.txt",
		base + "%2e%2e%2f%2e%2e%2fconfig.md",
		base + "missing.csv",
		base,
		"/api/sessions/missing-session/files/report.csv",
		"/api/files/report.csv",
	} {
		if w := get(url, http.MethodGet); w.Code != 404 {
			t.Errorf("%s: got %d, want 404", url, w.Code)
		}
	}
	if err := os.Symlink(filepath.Join(dir, "config.md"), filepath.Join(dir, "workspace", sess1.ID, "link.csv")); err == nil {
		if w := get(base+"link.csv", http.MethodGet); w.Code != 404 {
			t.Errorf("external symlink: got %d, want 404", w.Code)
		}
	}
	// The page assets ship session-scoped download-link rendering and the web prompt
	// tells the model to link generated files.
	rich := get("/rich.js", http.MethodGet)
	if rich.Code != 200 || !strings.Contains(rich.Body.String(), "/api/sessions/") || !strings.Contains(rich.Body.String(), `"/files/"`) || !strings.Contains(rich.Body.String(), "workspacePath") {
		t.Fatalf("/rich.js: got %d, missing session-scoped file-download rendering", rich.Code)
	}
	app := get("/app.js", http.MethodGet)
	if app.Code != 200 || !strings.Contains(app.Body.String(), `"/files/"`) || !strings.Contains(app.Body.String(), `"/media/"`) {
		t.Fatalf("/app.js: got %d, missing session-scoped attachment rendering", app.Code)
	}
	if !strings.Contains(webSystem, "[report.csv](report.csv)") || !strings.Contains(webSystem, "do not prefix it with workspace/") {
		t.Fatalf("webSystem missing download-link guidance:\n%s", webSystem)
	}
}

func TestWebSystemPrefersInlineResults(t *testing.T) {
	for _, guidance := range []string{
		"present the primary result inline",
		"```widget\n<button",
		"The sandbox blocks network requests",
		"Never give only a download link",
		"unless the user explicitly asks for a file only",
		"show a meaningful preview or summary",
	} {
		if !strings.Contains(webSystem, guidance) {
			t.Errorf("webSystem missing guidance %q", guidance)
		}
	}
}

func TestChatRejectsCrossOriginWrites(t *testing.T) {
	s, err := New(testConfig(), t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/sessions", strings.NewReader("{}"))
	r.Header.Set("Origin", "null")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("opaque origin POST got %d", w.Code)
	}
}

func TestDocumentViewerAssets(t *testing.T) {
	s, err := New(testConfig(), t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ironcalc-0.9.1/wasm_bg.wasm", nil))
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/wasm" || !strings.HasPrefix(w.Body.String(), "\x00asm") {
		t.Error("missing formula engine")
	}
	for _, name := range []string{"viewer.js", "office-worker.js", "sheet-drawings.js", "word-view.js", "mammoth-1.13.1.js", "purify-3.5.1.js", "xlsx-0.20.3.js", "ironcalc-0.9.1/wasm.js", "ironcalc-0.9.1/snippets/ironcalc_base-2500202885b2b58f/inline0.js", "pdf-6.5.438.mjs", "pdf.worker-6.5.438.mjs"} {
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/"+name, nil))
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/javascript") || w.Body.Len() < 100 || w.Body.Bytes()[0] == 0x1f {
			t.Errorf("missing or invalid script %q", name)
		}
	}
}
