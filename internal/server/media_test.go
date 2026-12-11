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
	for _, name := range []string{"workspace/movie clip.mp4", "workspace/private.html", "tmp/scratch.png", "tools/tool.png", "config.png"} {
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
	w := get("/api/media/movie%20clip.mp4")
	if w.Code != 206 || w.Body.String() != "2345" || w.Header().Get("Content-Type") != "video/mp4" {
		t.Fatalf("range response %d %v %q", w.Code, w.Header(), w.Body.String())
	}
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatal("missing media document sandbox")
	}
	for _, url := range []string{"/api/media/private.html", "/api/media/..%2ftmp%2fscratch.png", "/api/media/..%2ftools%2ftool.png", "/api/media/%2e%2e%2fconfig.png", "/api/media/missing.svg"} {
		if w := get(url); w.Code != 404 {
			t.Errorf("%s: got %d, want 404", url, w.Code)
		}
	}
	if err := os.Symlink(filepath.Join(dir, "config.png"), filepath.Join(dir, "workspace", "link.png")); err == nil {
		if w := get("/api/media/link.png"); w.Code != 404 {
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
	for _, name := range []string{"workspace/report.csv", "workspace/my slides.pdf", "workspace/page.html", "workspace/data.bin", "tmp/scratch.txt", "config.md"} {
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
	for _, tc := range []struct{ url, disposition string }{
		{"/api/files/report.csv", "attachment; filename=report.csv"},
		{"/api/files/my%20slides.pdf", "attachment"},
		{"/api/files/page.html", "attachment; filename=page.html"},
		{"/api/files/data.bin", "attachment; filename=data.bin"},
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
	if w := get("/api/files/report.csv", http.MethodHead); w.Code != 200 || w.Body.Len() != 0 {
		t.Errorf("HEAD: got %d body %q", w.Code, w.Body.String())
	}
	if w := get("/api/files/report.csv", http.MethodPost); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: got %d, want 405", w.Code)
	}
	// Workspace confines downloads: outside workspace/, traversal, missing.
	for _, url := range []string{"/api/files/..%2ftmp%2fscratch.txt", "/api/files/%2e%2e%2fconfig.md", "/api/files/missing.csv", "/api/files/"} {
		if w := get(url, http.MethodGet); w.Code != 404 {
			t.Errorf("%s: got %d, want 404", url, w.Code)
		}
	}
	if err := os.Symlink(filepath.Join(dir, "config.md"), filepath.Join(dir, "workspace", "link.csv")); err == nil {
		if w := get("/api/files/link.csv", http.MethodGet); w.Code != 404 {
			t.Errorf("external symlink: got %d, want 404", w.Code)
		}
	}
	// The page assets ship the download-link rendering and the web prompt
	// tells the model to link generated files.
	rich := get("/rich.js", http.MethodGet)
	if rich.Code != 200 || !strings.Contains(rich.Body.String(), "/api/files/") || !strings.Contains(rich.Body.String(), "workspacePath") {
		t.Fatalf("/rich.js: got %d, missing file-download rendering", rich.Code)
	}
	app := get("/app.js", http.MethodGet)
	if app.Code != 200 || !strings.Contains(app.Body.String(), "/api/files/") {
		t.Fatalf("/app.js: got %d, missing attachment download rendering", app.Code)
	}
	if !strings.Contains(webSystem, "[report.csv](report.csv)") || !strings.Contains(webSystem, "do not prefix it with workspace/") {
		t.Fatalf("webSystem missing download-link guidance:\n%s", webSystem)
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
