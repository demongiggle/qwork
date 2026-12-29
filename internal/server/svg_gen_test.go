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

func TestSVGStreamsBeforeToolExecution(t *testing.T) {
	for _, route := range []string{"chat", "follow-up"} {
		t.Run(route, func(t *testing.T) {
			s, err := New(testConfig(), t.TempDir(), "test")
			if err != nil {
				t.Fatal(err)
			}
			sess, err := s.store.Create("test")
			if err != nil {
				t.Fatal(err)
			}
			sess.Messages = []llm.Message{{Role: "user", Content: "initial"}, {Role: "assistant", Content: "reply"}}
			if err := s.store.Save(sess); err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			s.settings.providers[0].client = &scriptedFollowUpProvider{step: func(_ context.Context, req llm.Request, emit llm.StreamCallback) (llm.Response, error) {
				if req.Messages[len(req.Messages)-1].Role == "tool" {
					emit("done")
					return llm.Response{Message: llm.Message{Role: "assistant", Content: "done"}}, nil
				}
				if req.OnToolArguments == nil {
					t.Fatal("missing observer")
				}
				const start = `{"svg":"<svg xmlns=\"http://www.w3.org/2000/svg\">`
				req.OnToolArguments("other", "read", start+`<rect/>`)
				req.OnToolArguments("bad", "generate_svg", start+`<script/>`)
				if strings.Contains(w.Body.String(), "svg_preview") {
					t.Fatal("unexpected draft")
				}
				req.OnToolArguments("chart", "generate_svg", start)
				req.OnToolArguments("chart", "generate_svg", start+`<circle/><path d=\"unfinished`)
				if !w.Flushed || !strings.Contains(w.Body.String(), "svg_preview") || !strings.Contains(w.Body.String(), "circle") || strings.Contains(w.Body.String(), "unfinished") {
					t.Fatalf("preview before completion: %s", w.Body)
				}
				args, _ := json.Marshal(map[string]string{"svg": svgFixture, "filename": "chart.svg"})
				return llm.Response{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "chart", Name: "generate_svg", Arguments: args}}}}, nil
			}}
			r := httptest.NewRequest("POST", "/api/sessions/"+sess.ID+"/"+route, strings.NewReader(`{"index":1,"prompt":"draw"}`))
			r.Header.Set("Accept", "text/event-stream")
			s.Handler().ServeHTTP(w, r)
			if !strings.Contains(w.Body.String(), "tool_end") || !strings.Contains(w.Body.String(), `"content":"chart.svg"`) {
				t.Fatal(w.Body)
			}
		})
	}
}
