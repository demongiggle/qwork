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
