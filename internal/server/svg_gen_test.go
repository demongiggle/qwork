package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DemonGiggle/qwork/internal/llm"
)

const svgFixture = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 60" width="100" height="60"><rect x="5" y="10" width="40" height="40" fill="red"/><text x="10" y="20">Hi</text></svg>`

func TestGenerateSVGServesPreviewAndDownload(t *testing.T) {
	s, err := New(testConfig(), t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := s.store.Create("svg chart")
	if err != nil {
		t.Fatal(err)
	}
	reg, err := s.tools.ForSession(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reg.RequiresToolApproval("generate_svg") {
		t.Fatal("generate_svg must not enter the ConfirmImages approval path")
	}
	args, _ := json.Marshal(map[string]string{"svg": svgFixture, "filename": "bar-chart.svg"})
	res, err := reg.ExecuteDetailed(context.Background(), llm.ToolCall{Name: "generate_svg", Arguments: args})
	if err != nil || res.IsError {
		t.Fatalf("generate_svg: %+v err=%v", res, err)
	}
	if res.Content != "bar-chart.svg" {
		t.Fatalf("result content = %q, want the bare filename for auto-display", res.Content)
	}
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}
	media := get("/api/sessions/" + sess.ID + "/media/bar-chart.svg")
	if media.Code != 200 || media.Header().Get("Content-Type") != "image/svg+xml" || media.Body.String() != svgFixture {
		t.Fatalf("media: code=%d type=%q body=%q", media.Code, media.Header().Get("Content-Type"), media.Body.String())
	}
	download := get("/api/sessions/" + sess.ID + "/files/bar-chart.svg")
	if download.Code != 200 || !strings.Contains(download.Header().Get("Content-Disposition"), "bar-chart.svg") || download.Body.String() != svgFixture {
		t.Fatalf("download: code=%d disposition=%q", download.Code, download.Header().Get("Content-Disposition"))
	}
	if app := get("/app.js"); app.Code != 200 || !strings.Contains(app.Body.String(), "generate_svg") || !strings.Contains(app.Body.String(), "Download SVG") {
		t.Fatalf("/app.js: code=%d, missing generate_svg auto-display", app.Code)
	}
}

func TestGenerateSVGAvailableWithoutImageConfig(t *testing.T) {
	s, err := New(testConfig(), t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	if s.tools.ImageModel() != "" {
		t.Fatal("fixture unexpectedly configured an image provider")
	}
	found := false
	for _, tool := range s.tools.EnabledSchemas() {
		if tool.Name == "generate_svg" {
			found = true
		}
		if tool.Name == "generate_image" {
			t.Fatal("generate_image should stay hidden without a provider")
		}
	}
	if !found {
		t.Fatal("generate_svg should be available with no provider configured")
	}
}
