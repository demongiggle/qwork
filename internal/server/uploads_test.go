package server

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DemonGiggle/qwork/internal/llm"
)

func TestChatAttachments(t *testing.T) {
	root := t.TempDir()
	s, err := New(testConfig(), root, "test")
	if err != nil {
		t.Fatal(err)
	}
	session, err := s.store.Create("")
	if err != nil {
		t.Fatal(err)
	}
	post := func(names ...string) *httptest.ResponseRecorder {
		t.Helper()
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		if err := writer.WriteField("prompt", "Compare these"); err != nil {
			t.Fatal(err)
		}
		for i, name := range names {
			part, err := writer.CreateFormFile("files", name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write([]byte{byte(i), 255}); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/api/sessions/"+session.ID+"/chat?stream=0", &body)
		r.Header.Set("Content-Type", writer.FormDataContentType())
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	w := post("data.csv", "data.csv")
	if w.Code != 200 {
		t.Fatalf("send %d: %s", w.Code, w.Body.String())
	}
	saved, err := s.store.Get(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	msg := saved.Messages[0]
	if msg.Content != "Compare these" || len(msg.Attachments) != 2 {
		t.Fatalf("saved prompt: %+v", msg)
	}
	for i, path := range msg.Attachments {
		b, err := os.ReadFile(filepath.Join(root, "workspace", session.ID, path))
		if err != nil || !bytes.Equal(b, []byte{byte(i), 255}) || !strings.Contains(saved.Messages[1].Content, path) {
			t.Fatalf("attachment %s: content %v, error %v, reply %s", path, b, err, saved.Messages[1].Content)
		}
	}
	w = post("ok.txt", "bad:name.txt")
	if w.Code != 400 {
		t.Fatalf("invalid upload: %d", w.Code)
	}
	batches, err := os.ReadDir(filepath.Join(root, "workspace", session.ID, "uploads"))
	if err != nil || len(batches) != 1 {
		t.Fatalf("incomplete upload left files: %v, %v", batches, err)
	}
}

type captureProvider struct {
	reqs []llm.Request
}

func (c *captureProvider) Name() string { return "capture" }
func (c *captureProvider) Complete(_ context.Context, req llm.Request, onText llm.StreamCallback) (llm.Response, error) {
	c.reqs = append(c.reqs, req)
	if onText != nil {
		onText("ok")
	}
	return llm.Response{Message: llm.Message{Role: "assistant", Content: "ok"}}, nil
}

func TestChatAttachmentsInformModelFirstTurnSSEAndJSON(t *testing.T) {
	for _, tc := range []struct {
		name   string
		url    string
		accept string
	}{
		{name: "json", url: "/chat?stream=0", accept: "application/json"},
		{name: "sse", url: "/chat", accept: "text/event-stream"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			s, err := New(testConfig(), root, "test")
			if err != nil {
				t.Fatal(err)
			}
			capProv := &captureProvider{}
			s.settings.providers[0].client = capProv
			session, err := s.store.Create("")
			if err != nil {
				t.Fatal(err)
			}

			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			if err := writer.WriteField("prompt", "Summarize report.csv"); err != nil {
				t.Fatal(err)
			}
			part, err := writer.CreateFormFile("files", "report.csv")
			if err != nil {
				t.Fatal(err)
			}
			payload := []byte("col1,col2\n1,2\n")
			if _, err := part.Write(payload); err != nil {
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}

			r := httptest.NewRequest(http.MethodPost, "/api/sessions/"+session.ID+tc.url, &body)
			r.Header.Set("Content-Type", writer.FormDataContentType())
			r.Header.Set("Accept", tc.accept)
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, r)
			if w.Code != 200 {
				t.Fatalf("%s status=%d body=%s", tc.name, w.Code, w.Body.String())
			}

			if len(capProv.reqs) != 1 {
				t.Fatalf("expected 1 LLM request, got %d", len(capProv.reqs))
			}
			saved, err := s.store.Get(session.ID)
			if err != nil {
				t.Fatal(err)
			}
			rel := saved.Messages[0].Attachments[0]
			wsDir := filepath.Join(root, "workspace", session.ID)
			abs := filepath.Join(wsDir, filepath.FromSlash(rel))

			req := capProv.reqs[0]
			if strings.Contains(req.Messages[0].Content, wsDir) {
				t.Fatalf("system prompt leaked host workspace dir %q: %q", wsDir, req.Messages[0].Content)
			}
			if !strings.Contains(req.Messages[0].Content, "$TMPDIR/filename") {
				t.Fatalf("system prompt missing symbolic scratch dir: %q", req.Messages[0].Content)
			}
			userText := req.Messages[1].Content
			if strings.Contains(userText, abs) {
				t.Fatalf("first-turn LLM user message leaked host absolute path %q:\n%s", abs, userText)
			}
			for _, want := range []string{"Summarize report.csv", "report.csv", rel, "14 bytes"} {
				if !strings.Contains(userText, want) {
					t.Fatalf("first-turn LLM user message missing %q:\n%s", want, userText)
				}
			}

			// Persisted transcript remains portable (no absolute path stored).
			rawSession, err := os.ReadFile(filepath.Join(root, ".qwork", "sessions", session.ID+".json"))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(rawSession), abs) {
				t.Fatalf("session file leaked absolute path %q", abs)
			}
		})
	}
}

func TestLargeAttachmentStreamsToWorkspace(t *testing.T) {
	root := t.TempDir()
	s, err := New(testConfig(), root, "test")
	if err != nil {
		t.Fatal(err)
	}
	session, err := s.store.Create("")
	if err != nil {
		t.Fatal(err)
	}
	registry, err := s.tools.ForSession(session.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Stream enough data to exceed both the old attachment and request limits.
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if _, err := writer.CreateFormFile("files", "large.pdf"); err != nil {
		t.Fatal(err)
	}
	prefix := body.String()
	body.Reset()
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	const size = 38 << 20
	chunk := make([]byte, 1<<20)
	parts := []io.Reader{strings.NewReader(prefix)}
	for n := 0; n < size; n += len(chunk) {
		parts = append(parts, bytes.NewReader(chunk))
	}
	r := httptest.NewRequest(http.MethodPost, "/", io.MultiReader(append(parts, &body)...))
	r.Header.Set("Content-Type", writer.FormDataContentType())
	msg, cleanup, err := s.readChatMessage(httptest.NewRecorder(), r, registry)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup(false)
	if len(msg.Attachments) != 1 {
		t.Fatalf("attachments: %v", msg.Attachments)
	}
	info, err := os.Stat(filepath.Join(root, "workspace", session.ID, msg.Attachments[0]))
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != size {
		t.Fatalf("stored %d bytes, want %d", info.Size(), size)
	}
}
