package server

import (
	"context"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/DemonGiggle/qwork/internal/llm"
)

type followUpRecorder struct{ req llm.Request }

func (*followUpRecorder) Name() string { return "echo" }
func (p *followUpRecorder) Complete(_ context.Context, req llm.Request, emit llm.StreamCallback) (llm.Response, error) {
	p.req = req
	emit("answer")
	return llm.Response{Message: llm.Message{Role: "assistant", Content: "answer"}}, nil
}

func TestFollowUpIsolatedAtSelectedReply(t *testing.T) {
	s, err := New(testConfig(), t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	p := &followUpRecorder{}
	s.settings.entry("echo").client = p
	sess, err := s.store.Create("Main")
	if err != nil {
		t.Fatal(err)
	}
	sess.Messages = []llm.Message{
		{Role: "user", Content: "original question"},
		{Role: "assistant", Content: "original reply"},
		{Role: "user", Content: "later question"},
		{Role: "assistant", Content: "later reply"},
	}
	if err := s.store.Save(sess); err != nil {
		t.Fatal(err)
	}
	before, err := s.store.Get(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	post := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest("POST", "/api/sessions/"+sess.ID+"/follow-up", strings.NewReader(body)))
		return w
	}
	for _, body := range []string{`{"index":-1,"prompt":"why"}`, `{"index":4,"prompt":"why"}`, `{"index":2,"prompt":"why"}`, `{"index":1,"prompt":" "}`} {
		if w := post(body); w.Code != 400 {
			t.Fatal(body, w.Code)
		}
	}
	if len(p.req.Messages) > 0 {
		t.Fatal("invalid input reached provider")
	}
	w := post(`{"index":1,"prompt":"why","turns":[{"question":"detail","answer":"explanation"}]}`)
	if w.Code != 200 || w.Body.String() != "{\"delta\":\"answer\"}\n{\"answer\":\"answer\"}\n" {
		t.Fatal(w.Code, w.Body)
	}
	var got []string
	for _, m := range p.req.Messages {
		if m.Role != "system" {
			got = append(got, m.Content)
		}
	}
	if !reflect.DeepEqual(got, []string{"original question", "original reply", "detail", "explanation", "why"}) || len(p.req.Tools) != 0 {
		t.Fatal(got, p.req.Tools)
	}
	after, err := s.store.Get(sess.ID)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("parent changed", err)
	}
	list, err := s.store.List()
	if err != nil || len(list) != 1 {
		t.Fatal("unexpected sidebar session", list, err)
	}
}
