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
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DemonGiggle/qwork/internal/approval"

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
		tc := llm.ToolCall{Name: "generate_image", Arguments: json.RawMessage(args)}
		ctx := approval.WithGrant(t.Context(), reg, tc, time.Now().Add(time.Minute))
		result, err := reg.ExecuteDetailed(ctx, tc)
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
	tc := llm.ToolCall{Name: "generate_image", Arguments: json.RawMessage(`{"prompt":"Draw a tortoiseshell cat","aspect_ratio":"16:9"}`)}
	ctx := approval.WithGrant(t.Context(), reg, tc, time.Now().Add(time.Minute))
	res, err := reg.ExecuteDetailed(ctx, tc)
	if err != nil || res.IsError || !strings.HasSuffix(res.Content, ".png") {
		t.Fatal(res, err)
	}
}

func TestImageEditHistory(t *testing.T) {
	cfg := testConfig()
	cfg.ImageGen = config.ImageGen{Provider: "openai", Providers: map[string]config.ImageProvider{
		"openai": {Model: "test", Key: "fixture"}, "gemini": {Model: "test", Key: "fixture"},
	}}
	s, err := NewWithLogger(cfg, t.TempDir(), "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := s.store.Create("Rooms")
	if err != nil {
		t.Fatal(err)
	}
	s.imageGrants = map[string]bool{sess.ID: true}
	var base, result string
	turn := 0
	s.settings.entry("echo").client = &scriptedFollowUpProvider{step: func(_ context.Context, req llm.Request, emit llm.StreamCallback) (llm.Response, error) {
		last := req.Messages[len(req.Messages)-1]
		if last.Role == "tool" {
			if !strings.Contains(last.Content, "image-") {
				t.Fatal(last.Content)
			}
			emit("done")
			return llm.Response{Message: llm.Message{Role: "assistant", Content: "done"}}, nil
		}
		var paths []string
		switch turn {
		case 1:
			paths = last.Attachments
			base = paths[0]
		case 2:
			paths = []string{base, last.Attachments[0]}
		case 3:
			paths = []string{result}
		}
		args, _ := json.Marshal(map[string]any{"prompt": "edit", "references": paths})
		return llm.Response{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: fmt.Sprint(turn), Name: "generate_image", Arguments: args}}}}, nil
	}}
	picture := func(width int) []byte {
		var b bytes.Buffer
		if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, width, 1))); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	a, b, c, out := picture(1), picture(2), picture(3), picture(4)
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	calls := 0
	http.DefaultTransport = imageTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		encoded := base64.StdEncoding.EncodeToString(out)
		body := fmt.Sprintf(`{"data":[{"b64_json":"%s"}]}`, encoded)
		if turn == 2 {
			var in struct {
				Contents []struct {
					Parts []struct{ InlineData struct{ Data []byte } }
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Fatal(err)
			}
			parts := in.Contents[0].Parts
			if len(parts) != 3 || !bytes.Equal(parts[1].InlineData.Data, a) || !bytes.Equal(parts[2].InlineData.Data, c) {
				t.Fatal("expected original and replacement room in order")
			}
			body = fmt.Sprintf(`{"candidates":[{"content":{"parts":[{"inlineData":{"data":"%s"}}]}}]}`, encoded)
		} else {
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Fatal(err)
			}
			files, want := r.MultipartForm.File["image[]"], [][]byte{a, b}
			if turn == 3 {
				files, want = r.MultipartForm.File["image"], [][]byte{out}
			}
			if len(files) != len(want) {
				t.Fatalf("turn %d: wrong image count %d", turn, len(files))
			}
			for i, h := range files {
				f, err := h.Open()
				if err != nil {
					t.Fatal(err)
				}
				got, err := io.ReadAll(f)
				f.Close()
				if err != nil || !bytes.Equal(got, want[i]) {
					t.Fatalf("wrong image %d", i)
				}
			}
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	post := func(path, typ string, body io.Reader) {
		t.Helper()
		turn++
		r := httptest.NewRequest("POST", "http://localhost/api/sessions/"+sess.ID+path, body)
		r.RemoteAddr = "127.0.0.1:9000"
		r.Header.Set("Origin", "http://localhost")
		r.Header.Set("Accept", "text/event-stream")
		r.Header.Set("Content-Type", typ)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != 200 || calls != turn {
			t.Fatalf("turn %d: %d %s", turn, w.Code, w.Body)
		}
	}
	chat := func(prompt string, images ...[]byte) {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		w.WriteField("prompt", prompt)
		for _, img := range images {
			part, err := w.CreateFormFile("files", "photo.png")
			if err != nil {
				t.Fatal(err)
			}
			part.Write(img)
		}
		w.Close()
		post("/chat", w.FormDataContentType(), &buf)
	}
	chat("use the second room", a, b)
	s.settings.state.Image = "gemini/test"
	chat("use this room instead", c)
	saved, err := s.store.Get(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	idx := len(saved.Messages) - 1
	result = saved.Messages[idx-1].Content
	s.settings.state.Image = "openai/test"
	post("/follow-up", "application/json", strings.NewReader(fmt.Sprintf(`{"index":%d,"prompt":"warmer lighting"}`, idx)))
}

func TestImageReferencePreviews(t *testing.T) {
	cfg := testConfig()
	cfg.ImageGen = config.ImageGen{Provider: "openai", Providers: map[string]config.ImageProvider{"openai": {Model: "test", Key: "fixture"}}}
	s, err := NewWithLogger(cfg, t.TempDir(), "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := s.tools.ForSession("chat")
	if err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"image-allowed.png", "image-other.png"} {
		if err := os.WriteFile(filepath.Join(reg.WorkspaceDir(), name), data.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
	reg.BindImageHistory([]llm.Message{
		{Role: "tool", Name: "generate_image", Content: "image-allowed.png"},
		{Role: "assistant", Content: "image-other.png"},
	})
	call := llm.ToolCall{Name: "generate_image"}
	for _, bad := range []string{`[]`, `["image-other.png"]`, `["image-allowed.png","missing.png"]`, `["image-allowed.png","image-allowed.png"]`, `["../other/image-allowed.png"]`, `["image-allowed.png"],"reference":"image-allowed.png"`} {
		call.Arguments = json.RawMessage(`{"prompt":"edit","references":` + bad + `}`)
		if reg.ValidateProposal(call) == nil {
			t.Fatal("accepted", bad)
		}
	}
	call.Arguments = json.RawMessage(`{"prompt":"edit","references":["image-allowed.png"]}`)
	if err := reg.ValidateProposal(call); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(reg.WorkspaceDir(), "image-allowed.png"), []byte("replaced"), 0600); err != nil {
		t.Fatal(err)
	}
	var url string
	get := func(path string, code int) {
		t.Helper()
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != code || code == 200 && (!bytes.Equal(w.Body.Bytes(), data.Bytes()) || w.Header().Get("Cache-Control") != "no-store") {
			t.Fatal(path, w.Code)
		}
	}
	s.waitToolApproval(context.Background(), "chat", "chat", call, true, reg.ImagePreviews(), func(_ string, payload any) bool {
		d := payload.(map[string]string)
		if d["preview"] == "" || d["preview"] == d["nonce"] {
			t.Fatal("expected a separate preview ID")
		}
		url = "/api/sessions/chat/image-preview/" + d["preview"] + "/0"
		get(url, 200)
		get(strings.Replace(url, "/chat/", "/other/", 1), 404)
		return false
	})
	if url == "" {
		t.Fatal("no preview requested")
	}
	get(url, 404)
}
