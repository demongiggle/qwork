package server

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
		b, err := os.ReadFile(filepath.Join(root, "workspace", path))
		if err != nil || !bytes.Equal(b, []byte{byte(i), 255}) || !strings.Contains(saved.Messages[1].Content, path) {
			t.Fatalf("attachment %s: content %v, error %v, reply %s", path, b, err, saved.Messages[1].Content)
		}
	}
	w = post("ok.txt", "bad:name.txt")
	if w.Code != 400 {
		t.Fatalf("invalid upload: %d", w.Code)
	}
	batches, err := os.ReadDir(filepath.Join(root, "workspace", "uploads"))
	if err != nil || len(batches) != 1 {
		t.Fatalf("incomplete upload left files: %v, %v", batches, err)
	}
}
