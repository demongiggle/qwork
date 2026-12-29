package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DemonGiggle/qwork/internal/llm"
)

type followUpRecorder struct{ req llm.Request }

func (*followUpRecorder) Name() string { return "echo" }
func (p *followUpRecorder) Complete(_ context.Context, req llm.Request, emit llm.StreamCallback) (llm.Response, error) {
	p.req = req
	emit("answer")
	return llm.Response{Message: llm.Message{Role: "assistant", Content: "answer"}}, nil
}

type scriptedFollowUpProvider struct {
	step func(ctx context.Context, req llm.Request, emit llm.StreamCallback) (llm.Response, error)
}

func (*scriptedFollowUpProvider) Name() string { return "echo" }
func (p *scriptedFollowUpProvider) Complete(ctx context.Context, req llm.Request, emit llm.StreamCallback) (llm.Response, error) {
	return p.step(ctx, req, emit)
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
	if !reflect.DeepEqual(got, []string{"original question", "original reply", "detail", "answer", "why"}) || len(p.req.Tools) == 0 {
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
	if err := s.store.FinishBranchTurn(sess.ID, parent, 0, "late", nil); err == nil {
		t.Fatal("late write after delete")
	}
}

func TestFollowUpAttachments(t *testing.T) {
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
	}
	if err := s.store.Save(sess); err != nil {
		t.Fatal(err)
	}

	type upload struct{ name, content string }
	post := func(fields [][2]string, files []upload) *httptest.ResponseRecorder {
		t.Helper()
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		for _, f := range fields {
			if err := writer.WriteField(f[0], f[1]); err != nil {
				t.Fatal(err)
			}
		}
		for _, f := range files {
			part, err := writer.CreateFormFile("files", f.name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write([]byte(f.content)); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "/api/sessions/"+sess.ID+"/follow-up", &body)
		r.Header.Set("Content-Type", writer.FormDataContentType())
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}

	w := post([][2]string{{"index", "1"}, {"prompt", "compare"}}, []upload{{"report.csv", "a,b\n1,2\n"}, {"report.csv", "c,d\n"}})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `{"answer":"answer"}`) {
		t.Fatalf("attachment follow-up: %d %s", w.Code, w.Body.String())
	}
	branches, err := s.store.Branches(sess.ID)
	if err != nil || len(branches) != 1 || len(branches[0].Turns) != 1 {
		t.Fatalf("branches: %v %+v", err, branches)
	}
	branchID := branches[0].ID
	turn := branches[0].Turns[0]
	if turn.Question != "compare" || len(turn.Messages) == 0 {
		t.Fatalf("turn: %+v", turn)
	}
	user := turn.Messages[0]
	if user.Role != "user" || user.Content != "compare" || len(user.Attachments) != 2 || user.Snapshot == "" {
		t.Fatalf("saved user message: %+v", user)
	}
	last := p.req.Messages[len(p.req.Messages)-1]
	for i, rel := range user.Attachments {
		data, err := os.ReadFile(filepath.Join(s.branchRoot(sess.ID), "workspace", branchID, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("attachment %s: %v", rel, err)
		}
		if want := []string{"a,b\n1,2\n", "c,d\n"}[i]; string(data) != want {
			t.Fatalf("attachment %s = %q, want %q", rel, data, want)
		}
		if !strings.Contains(last.Content, rel) {
			t.Fatalf("provider request missing attachment path %s:\n%s", rel, last.Content)
		}
	}

	// A continuing branch accepts a file with no prompt text.
	w = post([][2]string{{"branch_id", branchID}, {"revision", "1"}}, []upload{{"notes.txt", "hello"}})
	if w.Code != 200 {
		t.Fatalf("file-only follow-up: %d %s", w.Code, w.Body.String())
	}
	branches, _ = s.store.Branches(sess.ID)
	if len(branches) != 1 || len(branches[0].Turns) != 2 {
		t.Fatalf("branches after file-only follow-up: %+v", branches)
	}
	second := branches[0].Turns[1].Messages[0]
	if second.Content != "" || len(second.Attachments) != 1 {
		t.Fatalf("second user message: %+v", second)
	}

	// A bad second file rejects the whole post without creating a turn,
	// so the same revision can be retried (and no ghost branch appears).
	w = post([][2]string{{"branch_id", branchID}, {"revision", "2"}, {"prompt", "retry"}}, []upload{{"ok.txt", "1"}, {"bad:name.txt", "x"}})
	if w.Code != 400 {
		t.Fatalf("second invalid attachment: %d %s", w.Code, w.Body.String())
	}
	branches, _ = s.store.Branches(sess.ID)
	if len(branches) != 1 || len(branches[0].Turns) != 2 {
		t.Fatalf("rejected upload appended a turn: %+v", branches)
	}
	w = post([][2]string{{"index", "1"}, {"prompt", "ghost"}}, []upload{{"ok.txt", "1"}, {"bad:name.txt", "x"}})
	if w.Code != 400 {
		t.Fatalf("new-branch second invalid attachment: %d %s", w.Code, w.Body.String())
	}
	branches, _ = s.store.Branches(sess.ID)
	if len(branches) != 1 {
		t.Fatalf("rejected upload created a branch: %+v", branches)
	}
	w = post([][2]string{{"branch_id", branchID}, {"revision", "2"}, {"prompt", "again"}}, []upload{{"ok.txt", "1"}})
	if w.Code != 200 {
		t.Fatalf("retry after rejected upload: %d %s", w.Code, w.Body.String())
	}
	branches, _ = s.store.Branches(sess.ID)
	if len(branches) != 1 || len(branches[0].Turns) != 3 {
		t.Fatalf("branches after retry: %+v", branches)
	}

	// Invalid filenames and empty multipart posts create no new branch.
	w = post([][2]string{{"index", "1"}, {"prompt", "bad"}}, []upload{{"bad:name.txt", "x"}})
	if w.Code != 400 {
		t.Fatalf("invalid attachment: %d %s", w.Code, w.Body.String())
	}
	if w = post([][2]string{{"index", "1"}}, nil); w.Code != 400 {
		t.Fatalf("empty multipart follow-up: %d %s", w.Code, w.Body.String())
	}
	branches, _ = s.store.Branches(sess.ID)
	if len(branches) != 1 {
		t.Fatalf("rejected uploads created branches: %+v", branches)
	}
}

func TestFollowUpAttachUIServed(t *testing.T) {
	s, err := New(testConfig(), t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	get := func(p string) string {
		t.Helper()
		r := httptest.NewRequest("GET", p, nil)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("%s = %d", p, w.Code)
		}
		return w.Body.String()
	}
	for _, want := range []string{"follow-attachments", "btn-attach"} {
		if !strings.Contains(get("/"), want) {
			t.Fatalf("/ missing follow-up attach markup %q", want)
		}
	}
	for _, want := range []string{"btn-attach", "follow-attachments", `body.append("files"`, "showSentFiles"} {
		if !strings.Contains(get("/followup.js"), want) {
			t.Fatalf("/followup.js missing follow-up attach wiring %q", want)
		}
	}
}

func TestFollowUpExecutesToolsAndPersistsHistory(t *testing.T) {
	root := t.TempDir()
	s, err := New(testConfig(), root, "test")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := s.store.Create("WithTools")
	if err != nil {
		t.Fatal(err)
	}
	reg, err := s.tools.ForSession(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(reg.WorkspaceDir(), "uploads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(reg.WorkspaceDir(), "uploads", "data.csv"), []byte("a,b\n1,2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(reg.WorkspaceDir(), "note.txt"), []byte("secret-value-42\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sess.Messages = []llm.Message{
		{Role: "user", Content: "check data", Attachments: []string{"uploads/data.csv"}},
		{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "main_1", Name: "read", Arguments: json.RawMessage(`{"path":"uploads/data.csv"}`)}}},
		{Role: "tool", Name: "read", ToolCallID: "main_1", Content: "a,b\n1,2\n"},
		{Role: "assistant", Content: "I read data.csv."},
		{Role: "user", Content: "unrelated later turn"},
		{Role: "assistant", Content: "later reply"},
	}
	if err := s.store.Save(sess); err != nil {
		t.Fatal(err)
	}

	var calls int
	var seenReqs []llm.Request
	p := &scriptedFollowUpProvider{
		step: func(_ context.Context, req llm.Request, emit llm.StreamCallback) (llm.Response, error) {
			calls++
			seenReqs = append(seenReqs, req)
			switch calls {
			case 1:
				return llm.Response{Message: llm.Message{
					Role: "assistant",
					ToolCalls: []llm.ToolCall{{
						ID:        "fu_1",
						Name:      "read",
						Arguments: json.RawMessage(`{"path":"note.txt"}`),
					}},
				}}, nil
			case 2:
				emit("found 42")
				return llm.Response{Message: llm.Message{Role: "assistant", Content: "found 42"}}, nil
			default:
				emit("continued")
				return llm.Response{Message: llm.Message{Role: "assistant", Content: "continued"}}, nil
			}
		},
	}
	s.settings.entry("echo").client = p

	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest("POST", "/api/sessions/"+sess.ID+"/follow-up",
		strings.NewReader(`{"index":3,"prompt":"read note.txt"}`)))
	if w.Code != 200 {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}

	// Verify NDJSON events include branch_id, tool_start, tool_end, delta, and answer.
	var sawBranch, sawToolStart, sawToolEnd, sawAnswer bool
	var branchID string
	for _, line := range strings.Split(strings.TrimSpace(w.Body.String()), "\n") {
		var ev map[string]any
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("bad ndjson line %q: %v", line, err)
		}
		if id, ok := ev["branch_id"].(string); ok {
			sawBranch = true
			branchID = id
		}
		if ts, ok := ev["tool_start"].(map[string]any); ok {
			if ts["name"] == "read" && ts["id"] == "fu_1" {
				sawToolStart = true
			}
		}
		if te, ok := ev["tool_end"].(map[string]any); ok {
			if te["name"] == "read" && te["ok"] == true && strings.Contains(fmt.Sprint(te["content"]), "secret-value-42") {
				sawToolEnd = true
			}
		}
		if ans, ok := ev["answer"].(string); ok && ans == "found 42" {
			sawAnswer = true
		}
	}
	if !sawBranch || !sawToolStart || !sawToolEnd || !sawAnswer {
		t.Fatalf("missing stream events: branch=%v start=%v end=%v answer=%v body=%s",
			sawBranch, sawToolStart, sawToolEnd, sawAnswer, w.Body.String())
	}

	// Step 1 should receive tools and the main prefix (attachment + main tool call/result), without later turns.
	if len(seenReqs) != 2 {
		t.Fatalf("want 2 provider calls, got %d", len(seenReqs))
	}
	hasRead := false
	for _, tool := range seenReqs[0].Tools {
		if tool.Name == "read" {
			hasRead = true
		}
	}
	if !hasRead {
		t.Fatalf("read tool missing from follow-up request: %+v", seenReqs[0].Tools)
	}
	var sawAttachment, sawMainTool, sawLater bool
	for _, m := range seenReqs[0].Messages {
		if m.Role == "user" && strings.Contains(m.Content, "uploads/data.csv") {
			sawAttachment = true
		}
		if m.Role == "tool" && m.ToolCallID == "main_1" && strings.Contains(m.Content, "a,b") {
			sawMainTool = true
		}
		if strings.Contains(m.Content, "unrelated later turn") {
			sawLater = true
		}
	}
	if !sawAttachment || !sawMainTool || sawLater {
		t.Fatalf("unexpected prefix context: attachment=%v mainTool=%v later=%v", sawAttachment, sawMainTool, sawLater)
	}

	// Persisted branch turn should keep the full tool call + result messages.
	branches, err := s.store.Branches(sess.ID)
	if err != nil || len(branches) != 1 || len(branches[0].Turns) != 1 {
		t.Fatalf("branches=%+v err=%v", branches, err)
	}
	turn := branches[0].Turns[0]
	if turn.Answer != "found 42" || len(turn.Messages) != 4 {
		t.Fatalf("turn=%+v", turn)
	}

	// Continue the branch after a restart and confirm prior follow-up tool results replay into context.
	s, err = New(testConfig(), root, "restart")
	if err != nil {
		t.Fatal(err)
	}
	s.settings.entry("echo").client = p
	w2 := httptest.NewRecorder()
	s.Handler().ServeHTTP(w2, httptest.NewRequest("POST", "/api/sessions/"+sess.ID+"/follow-up",
		strings.NewReader(fmt.Sprintf(`{"branch_id":%q,"revision":1,"prompt":"what was it?"}`, branchID))))
	if w2.Code != 200 || !strings.Contains(w2.Body.String(), `{"answer":"continued"}`) {
		t.Fatalf("continue failed: code=%d body=%s", w2.Code, w2.Body.String())
	}
	var replayedFollowUpTool bool
	for _, m := range seenReqs[2].Messages {
		if m.Role == "tool" && m.ToolCallID == "fu_1" && strings.Contains(m.Content, "secret-value-42") {
			replayedFollowUpTool = true
		}
	}
	if !replayedFollowUpTool {
		t.Fatalf("follow-up tool history not replayed: %+v", seenReqs[2].Messages)
	}
}

func TestFollowUpToolApprovalFlow(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.Mkdir(filepath.Join(home, "Desktop"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "Desktop", "sales.csv"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	s, err := New(testConfig(), root, "test")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := s.store.Create("Approval")
	if err != nil {
		t.Fatal(err)
	}
	sess.Messages = []llm.Message{
		{Role: "user", Content: "hi"},
		{Role: "assistant", Content: "hello"},
	}
	if err := s.store.Save(sess); err != nil {
		t.Fatal(err)
	}

	// Save a reusable tool so delete_tool has something valid to delete once approved.
	reg, err := s.tools.ForSession(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	saveRes, err := reg.ExecuteDetailed(context.Background(), llm.ToolCall{
		ID:        "save_1",
		Name:      "save_tool",
		Arguments: json.RawMessage(`{"name":"temp_tool.sh","description":"tmp","usage":"sh temp_tool.sh","content":"echo hi"}`),
	})
	if err != nil || saveRes.IsError {
		t.Fatalf("save_tool failed: %+v %v", saveRes, err)
	}

	calls := 0
	s.settings.entry("echo").client = &scriptedFollowUpProvider{
		step: func(_ context.Context, req llm.Request, emit llm.StreamCallback) (llm.Response, error) {
			calls++
			if calls == 1 {
				return llm.Response{Message: llm.Message{
					Role: "assistant",
					ToolCalls: []llm.ToolCall{{
						ID:        "del_1",
						Name:      "delete_tool",
						Arguments: json.RawMessage(`{"name":"temp_tool.sh"}`),
					}, {
						ID: "import_1", Name: "import_document", Arguments: json.RawMessage(`{"folder":"Desktop","file":"sales.csv"}`),
					}},
				}}, nil
			}
			emit("deleted")
			return llm.Response{Message: llm.Message{Role: "assistant", Content: "deleted"}}, nil
		},
	}

	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	// Also hold a concurrent main-chat approval for the same session to verify scoped approvals don't collide.
	mainCtx, mainCancel := context.WithCancel(context.Background())
	defer mainCancel()
	mainNonceCh := make(chan string, 1)
	go func() {
		s.waitToolApproval(mainCtx, sess.ID, sess.ID, llm.ToolCall{ID: "main_gate"}, true, nil, func(_ string, payload any) bool {
			mainNonceCh <- payload.(map[string]string)["nonce"]
			return true
		})
	}()
	select {
	case <-mainNonceCh:
	case <-time.After(2 * time.Second):
		t.Fatal("main approval did not register")
	}

	req, err := http.NewRequest("POST", ts.URL+"/api/sessions/"+sess.ID+"/follow-up",
		strings.NewReader(`{"index":1,"prompt":"delete temp_tool.sh"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", ts.URL)
	res, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("status=%d", res.StatusCode)
	}

	scanner := bufio.NewScanner(res.Body)
	var sawApproval, sawToolOK, sawAnswer, reviewed, imported bool
	for scanner.Scan() {
		var ev map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &ev); err != nil {
			t.Fatalf("bad event: %v", err)
		}
		if ap, ok := ev["tool_approval"].(map[string]any); ok {
			sawApproval = true
			if ap["name"] == "import_document" {
				reviewed = ap["access"] != "" && strings.Contains(fmt.Sprint(ap["arguments"]), "sales.csv")
			}
			nonce := fmt.Sprint(ap["nonce"])
			apReq, err := http.NewRequest("POST", ts.URL+"/api/sessions/"+sess.ID+"/tool-approval",
				strings.NewReader(fmt.Sprintf(`{"nonce":%q,"allow":true}`, nonce)))
			if err != nil {
				t.Fatal(err)
			}
			apReq.Header.Set("Origin", ts.URL)
			apReq.Header.Set("X-Qwork-Approval", "1")
			apReq.Header.Set("Content-Type", "application/json")
			apRes, err := ts.Client().Do(apReq)
			if err != nil {
				t.Fatal(err)
			}
			apRes.Body.Close()
			if apRes.StatusCode != http.StatusNoContent {
				t.Fatalf("approval status=%d", apRes.StatusCode)
			}
		}
		if te, ok := ev["tool_end"].(map[string]any); ok && te["name"] == "delete_tool" && te["ok"] == true {
			sawToolOK = true
		}
		if te, ok := ev["tool_end"].(map[string]any); ok && te["name"] == "import_document" {
			imported = te["ok"] == true && reviewed
		}
		if ans, ok := ev["answer"].(string); ok && ans == "deleted" {
			sawAnswer = true
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if !imported {
		t.Fatal("expected approved document import in follow-up")
	}
	if !sawApproval || !sawToolOK || !sawAnswer {
		t.Fatalf("approval=%v toolOK=%v answer=%v", sawApproval, sawToolOK, sawAnswer)
	}
}

func TestFollowUpBlocksSessionDeleteWhileRunning(t *testing.T) {
	s, err := New(testConfig(), t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := s.store.Create("Busy")
	if err != nil {
		t.Fatal(err)
	}
	sess.Messages = []llm.Message{
		{Role: "user", Content: "hi"},
		{Role: "assistant", Content: "hello"},
	}
	if err := s.store.Save(sess); err != nil {
		t.Fatal(err)
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	s.settings.entry("echo").client = &scriptedFollowUpProvider{
		step: func(_ context.Context, _ llm.Request, emit llm.StreamCallback) (llm.Response, error) {
			close(entered)
			<-release
			emit("done")
			return llm.Response{Message: llm.Message{Role: "assistant", Content: "done"}}, nil
		},
	}

	done := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest("POST", "/api/sessions/"+sess.ID+"/follow-up",
			strings.NewReader(`{"index":1,"prompt":"wait"}`)))
		done <- w.Code
	}()

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("follow-up did not start")
	}

	delBusy := httptest.NewRecorder()
	s.Handler().ServeHTTP(delBusy, httptest.NewRequest("DELETE", "/api/sessions/"+sess.ID, nil))
	if delBusy.Code != http.StatusConflict {
		t.Fatalf("want 409 while follow-up active, got %d", delBusy.Code)
	}

	close(release)
	if code := <-done; code != 200 {
		t.Fatalf("follow-up status=%d", code)
	}

	delOK := httptest.NewRecorder()
	s.Handler().ServeHTTP(delOK, httptest.NewRequest("DELETE", "/api/sessions/"+sess.ID, nil))
	if delOK.Code != 200 {
		t.Fatalf("want 200 after follow-up finished, got %d", delOK.Code)
	}
}
