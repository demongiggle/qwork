package server

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/DemonGiggle/qwork/internal/docx"
)

func docxRequest(s *Server, method string, data []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/preview/docx", bytes.NewReader(data))
	r.RemoteAddr = "127.0.0.1:12001"
	r.Header.Set("Content-Type", docxMIME)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

func TestDOCXPreviewRouting(t *testing.T) {
	s, err := New(testConfig(), t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	s.officePath = ""
	if got := docxRequest(s, "HEAD", nil); got.Code != 204 {
		t.Fatalf("missing office: %d", got.Code)
	}
	s.officePath = "unavailable"
	if got := docxRequest(s, "HEAD", nil); got.Code != 200 {
		t.Fatalf("installed: %d", got.Code)
	}
	if got := docxRequest(s, "POST", []byte("invalid")); got.Code != 422 {
		t.Fatalf("invalid: %d", got.Code)
	}
	r := httptest.NewRequest("POST", "/api/preview/docx", nil)
	r.RemoteAddr = "192.0.2.1:4000"
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatalf("remote: %d", w.Code)
	}
	r.RemoteAddr = "[::1]:1234"
	w = httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 415 {
		t.Fatalf("wrong MIME: %d", w.Code)
	}
	s.officeBusy.Lock()
	defer s.officeBusy.Unlock()
	if got := docxRequest(s, "POST", nil); got.Code != 503 {
		t.Fatalf("busy: %d", got.Code)
	}
}

func TestDOCXPreviewRejectsActiveParts(t *testing.T) {
	for _, tc := range []struct {
		name, target, kind string
		allowed            bool
	}{
		{"word/styles.xml", "https://example.com", "hyperlink", true},
		{"word/vbaProject.bin", "https://example.com", "hyperlink", false},
		{"word/embeddings/demo.xml", "https://example.com", "hyperlink", false},
		{"word/styles.xml", "https://example.com", "image", false},
		{"word/styles.xml", "file:///local", "hyperlink", false},
	} {
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		for _, n := range []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml", tc.name, "word/_rels/document.xml.rels"} {
			w, err := z.Create(n)
			if err != nil {
				t.Fatal(err)
			}
			if n == "word/_rels/document.xml.rels" {
				w.Write([]byte(`<Relationships><Relationship Type="example/` + tc.kind + `" TargetMode="External" Target="` + tc.target + `"/></Relationships>`))
			} else {
				w.Write([]byte(`<root/>`))
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		if previewableDOCX(buf.Bytes()) != tc.allowed {
			t.Errorf("wrong eligibility: %+v", tc)
		}
	}
}

func TestDOCXPreviewMissingAndFailedConverter(t *testing.T) {
	t.Setenv("QWORK_LIBREOFFICE", "off")
	s, err := New(testConfig(), t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	if got := docxRequest(s, http.MethodHead, nil); got.Code != http.StatusNoContent {
		t.Fatalf("disabled converter: %d", got.Code)
	}
	s.officePath = filepath.Join(t.TempDir(), "missing-converter")
	data, err := (docx.Document{Title: "Test", Blocks: []docx.Block{{Type: "paragraph", Text: "Data"}}}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	if got := docxRequest(s, http.MethodPost, data); got.Code != http.StatusUnprocessableEntity {
		t.Fatalf("conversion failure: %d", got.Code)
	}
	if files, err := os.ReadDir(s.tools.TmpDir()); err != nil || len(files) != 0 {
		t.Fatalf("failed conversion left temporary files: %v %v", files, err)
	}
}

func TestDOCXPreviewLibreOffice(t *testing.T) {
	s, err := New(testConfig(), t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	if s.officePath == "" && os.Getenv("QWORK_TEST_PREVIEWS") == "1" && !testing.Short() {
		t.Fatal("LibreOffice is required for the preview integration suite")
	}
	if s.officePath == "" || testing.Short() {
		t.Skip("optional LibreOffice integration")
	}
	t.Setenv("OPENAI_API_KEY", "dummy-provider-value")
	t.Setenv("CUSTOM_VENDOR_AUTH", "dummy-vendor-value")
	data, err := (docx.Document{Title: "Test", Blocks: []docx.Block{{Type: "paragraph", Text: "測試 Data"}}}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	w := docxRequest(s, http.MethodPost, data)
	if w.Code != 200 || !bytes.HasPrefix(w.Body.Bytes(), []byte("%PDF-")) || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Type") != "application/pdf" {
		t.Fatalf("conversion: %d %v", w.Code, w.Header())
	}
	files, err := os.ReadDir(s.tools.TmpDir())
	if err != nil || len(files) != 0 {
		t.Fatalf("temporary profile not cleaned up: %v %v", files, err)
	}
}
