package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DemonGiggle/qwork/internal/config"
	"github.com/DemonGiggle/qwork/internal/llm"
)

type imageTransport func(*http.Request) (*http.Response, error)

func (f imageTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestImageGenerationSession(t *testing.T) {
	cfg := testConfig()
	cfg.ImageGen = config.ImageGen{Provider: "openai", Providers: map[string]config.ImageProvider{"openai": {Model: "future-openai-image", Key: "fixture-secret"}}}
	s, err := New(cfg, t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := s.store.Create("image")
	if err != nil {
		t.Fatal(err)
	}
	reg, err := s.tools.ForSession(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reg.RequiresToolApproval("generate_image") {
		t.Fatal("missing authorization gate")
	}
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(reg.WorkspaceDir(), "cat.png")
	if err := os.WriteFile(path, data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	reg.BindImageReferences([]string{"cat.png"})
	if err := os.WriteFile(path, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	calls := 0
	http.DefaultTransport = imageTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != "https://api.openai.com/v1/images/edits" || r.Header.Get("Authorization") != "Bearer fixture-secret" {
			t.Fatal("unexpected provider or credential")
		}
		f, _, err := r.FormFile("image")
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		b, err := io.ReadAll(f)
		if err != nil || !bytes.Equal(b, data.Bytes()) || r.FormValue("n") != "1" || r.FormValue("size") != "1536x1024" || r.FormValue("model") != "future-openai-image" {
			t.Fatal("wrong reference, size or model")
		}
		body := fmt.Sprintf(`{"data":[{"b64_json":"%s"}]}`, base64.StdEncoding.EncodeToString(data.Bytes()))
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	run := func(args string) llm.ToolResult {
		result, err := reg.ExecuteDetailed(context.Background(), llm.ToolCall{Name: "generate_image", Arguments: json.RawMessage(args)})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	for _, args := range []string{`{"prompt":"cat","aspect_ratio":"16:9"}`, `{"prompt":"cat","reference":"old.png"}`, `{"prompt":"cat","seed":5}`} {
		if !run(args).IsError || calls != 0 {
			t.Fatal("unexpected submission", args)
		}
	}
	result := run(`{"prompt":"blue background","reference":"cat.png","aspect_ratio":"3:2"}`)
	if result.IsError || calls != 1 {
		t.Fatal(result)
	}
	for _, route := range []string{"media", "files"} {
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/sessions/"+sess.ID+"/"+route+"/"+result.Content, nil))
		if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data.Bytes()) {
			t.Fatal(route, w.Code)
		}
	}
	reg, err = s.tools.ForSession(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	http.DefaultTransport = imageTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path != "/v1/images/generations" {
			t.Fatal(r.URL.Path)
		}
		var payload struct {
			Model string
			N     int
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Model != "future-openai-image" || payload.N != 1 {
			t.Fatal("wrong generation model")
		}
		return nil, io.ErrUnexpectedEOF
	})
	for range 2 {
		if !run(`{"prompt":"draw a cat"}`).IsError {
			t.Fatal("expected failed submission")
		}
	}
	if calls != 2 {
		t.Fatal("unexpected retry", calls)
	}
}

func TestImageGenerationDisabled(t *testing.T) {
	cfg := testConfig()
	for _, g := range []config.ImageGen{
		{},
		{Provider: "openai", Providers: map[string]config.ImageProvider{"openai": {Model: "gpt-image-1.5"}}},
		{Provider: "gemini", Providers: map[string]config.ImageProvider{"gemini": {Key: "fixture-key"}}},
		{Provider: "other", Providers: map[string]config.ImageProvider{"other": {Model: "future-model", Key: "fixture-key"}}},
	} {
		cfg.ImageGen = g
		s, err := New(cfg, t.TempDir(), "test")
		if err != nil {
			t.Fatal(err)
		}
		if s.tools.ImageModel() != "" {
			t.Fatal("unexpected indicator")
		}
		for _, tool := range s.tools.EnabledSchemas() {
			if tool.Name == "generate_image" {
				t.Fatal("unexpected schema")
			}
		}
	}
}

func TestGeminiGeneration(t *testing.T) {
	cfg := testConfig()
	cfg.ImageGen = config.ImageGen{Provider: "gemini", Providers: map[string]config.ImageProvider{"gemini": {Model: "future/image?test#1", Key: "fixture-key"}}}
	s, err := New(cfg, t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	reg, err := s.tools.ForSession("gemini")
	if err != nil {
		t.Fatal(err)
	}
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = imageTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://generativelanguage.googleapis.com/v1beta/models/future%2Fimage%3Ftest%231:generateContent" || r.Header.Get("x-goog-api-key") != "fixture-key" {
			t.Fatal("wrong Gemini request")
		}
		var in struct {
			Contents         []struct{ Parts []struct{ Text string } }
			GenerationConfig struct {
				CandidateCount int
				ImageConfig    struct{ AspectRatio string }
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || len(in.Contents) != 1 || len(in.Contents[0].Parts) != 1 || in.Contents[0].Parts[0].Text != "Draw a tortoiseshell cat" || in.GenerationConfig.CandidateCount != 1 || in.GenerationConfig.ImageConfig.AspectRatio != "16:9" {
			t.Fatal("wrong generation parameters")
		}
		var data bytes.Buffer
		if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
			t.Fatal(err)
		}
		body := fmt.Sprintf(`{"candidates":[{"content":{"parts":[{"inlineData":{"data":"%s"}}]}}]}`, base64.StdEncoding.EncodeToString(data.Bytes()))
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	res, err := reg.ExecuteDetailed(context.Background(), llm.ToolCall{Name: "generate_image", Arguments: json.RawMessage(`{"prompt":"Draw a tortoiseshell cat","aspect_ratio":"16:9"}`)})
	if err != nil || res.IsError || !strings.HasSuffix(res.Content, ".png") {
		t.Fatal(res, err)
	}
}
