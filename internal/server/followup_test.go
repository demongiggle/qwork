package server

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	root := t.TempDir()
	s, err := New(testConfig(), root, "test")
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
	w := post(`{"index":1,"prompt":"detail"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `{"answer":"answer"}`) {
		t.Fatal(w.Code, w.Body)
	}
	branches, err := s.store.Branches(sess.ID)
	if err != nil || len(branches) != 1 {
		t.Fatal(err, branches)
	}
	parent := branches[0].ID
	s, err = New(testConfig(), root, "restart")
	if err != nil {
		t.Fatal(err)
	}
	s.settings.entry("echo").client = p
	if w = post(fmt.Sprintf(`{"branch_id":%q,"revision":1,"prompt":"later follow-up"}`, parent)); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if w = post(fmt.Sprintf(`{"branch_id":%q,"revision":1,"prompt":"stale"}`, parent)); w.Code != 409 {
		t.Fatal(w.Code, w.Body)
	}
	if w = post(fmt.Sprintf(`{"parent_id":%q,"index":0,"prompt":"why"}`, parent)); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	branches, err = s.store.Branches(sess.ID)
	if err != nil || len(branches) != 2 || len(branches[0].Turns) != 2 || branches[1].ParentID != parent || branches[1].Index != 0 || len(branches[1].Turns) != 1 {
		t.Fatal(err, branches)
	}
	var got []string
	for _, m := range p.req.Messages {
		if m.Role != "system" {
			got = append(got, m.Content)
		}
	}
	if !reflect.DeepEqual(got, []string{"original question", "original reply", "detail", "answer", "why"}) || len(p.req.Tools) != 0 {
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

	if err := s.store.Delete(sess.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.store.Dir(), sess.ID+".json.branches")); !os.IsNotExist(err) {
		t.Fatal("branch file retained", err)
	}
	if err := s.store.FinishBranchTurn(sess.ID, parent, 0, "late"); err == nil {
		t.Fatal("late write after delete")
	}
}
