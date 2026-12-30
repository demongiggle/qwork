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
	for _, want := range []string{"follow-attachments", "btn-attach", "edit-prompt", "edit-heading", "follow-selection-popup", "Ask follow-up", "follow-selection"} {
		if !strings.Contains(get("/"), want) {
			t.Fatalf("/ missing follow-up/edit markup %q", want)
		}
	}
	for _, want := range []string{"btn-attach", "follow-attachments", `body.append("files"`, "showSentFiles", "attachEdit", `meta.kind = tab.kind`, `meta.selection = tab.selection`, "follow-selection-popup", "selectionAssistantMessage", "selectionPopupPosition"} {
		if !strings.Contains(get("/followup.js"), want) {
			t.Fatalf("/followup.js missing follow-up/edit wiring %q", want)
		}
	}
	if !strings.Contains(get("/style.css"), "#follow-selection-popup") {
		t.Fatalf("/style.css missing #follow-selection-popup styling")
	}
	for _, want := range []string{"attachEdit", "activeUsage", "promptIndex"} {
		if !strings.Contains(get("/app.js"), want) {
			t.Fatalf("/app.js missing edit/cache wiring %q", want)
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

func TestEditPromptForksWithWarmPromptCacheAndWorkspaceAsIs(t *testing.T) {
	root := t.TempDir()
	s, err := New(testConfig(), root, "test")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := s.store.Create("Edit cache")
	if err != nil {
		t.Fatal(err)
	}

	var seenReqs []llm.Request
	s.settings.entry("echo").client = &scriptedFollowUpProvider{
		step: func(_ context.Context, req llm.Request, emit llm.StreamCallback) (llm.Response, error) {
			seenReqs = append(seenReqs, req)
			last := req.Messages[len(req.Messages)-1].Content
			ans := "reply:" + last
			if emit != nil {
				emit(ans)
			}
			return llm.Response{
				Message: llm.Message{Role: "assistant", Content: ans},
				Usage:   &llm.Usage{InputTokens: llm.IntPtr(120), OutputTokens: llm.IntPtr(20), CacheReadTokens: llm.IntPtr(100)},
			}, nil
		},
	}

	// Turn 1 in main chat with an uploaded attachment.
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("prompt", "first prompt"); err != nil {
		t.Fatal(err)
	}
	part, err := mw.CreateFormFile("files", "notes.csv")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("k,v\na,1\n")); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	r1 := httptest.NewRequest("POST", "/api/sessions/"+sess.ID+"/chat?stream=0", &body)
	r1.Header.Set("Content-Type", mw.FormDataContentType())
	w1 := httptest.NewRecorder()
	s.Handler().ServeHTTP(w1, r1)
	if w1.Code != 200 {
		t.Fatalf("main turn 1: %d %s", w1.Code, w1.Body.String())
	}

	// Turn 2 in main chat, plus a workspace file created after Turn 1.
	w2 := httptest.NewRecorder()
	s.Handler().ServeHTTP(w2, httptest.NewRequest("POST", "/api/sessions/"+sess.ID+"/chat?stream=0",
		strings.NewReader(`{"prompt":"second prompt"}`)))
	if w2.Code != 200 {
		t.Fatalf("main turn 2: %d %s", w2.Code, w2.Body.String())
	}
	reg, err := s.tools.ForSession(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(reg.WorkspaceDir(), "later.txt"), []byte("keep-me"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Edit Turn 2 (index 2 in main) -> forks into an edit branch.
	wEdit2 := httptest.NewRecorder()
	s.Handler().ServeHTTP(wEdit2, httptest.NewRequest("POST", "/api/sessions/"+sess.ID+"/follow-up",
		strings.NewReader(`{"kind":"edit","index":2,"prompt":"second prompt edited"}`)))
	if wEdit2.Code != 200 {
		t.Fatalf("edit turn 2: %d %s", wEdit2.Code, wEdit2.Body.String())
	}
	if len(seenReqs) != 3 {
		t.Fatalf("requests = %d, want 3", len(seenReqs))
	}
	mainTurn2Req := seenReqs[1]
	editTurn2Req := seenReqs[2]

	// Prompt cache contract: identical PromptCacheKey and byte-for-byte identical prefix [0..len-2].
	if editTurn2Req.PromptCacheKey == "" || editTurn2Req.PromptCacheKey != mainTurn2Req.PromptCacheKey {
		t.Fatalf("PromptCacheKey mismatch: main=%q edit=%q", mainTurn2Req.PromptCacheKey, editTurn2Req.PromptCacheKey)
	}
	if len(editTurn2Req.Messages) != len(mainTurn2Req.Messages) {
		t.Fatalf("message count mismatch: main=%d edit=%d", len(mainTurn2Req.Messages), len(editTurn2Req.Messages))
	}
	for i := 0; i < len(mainTurn2Req.Messages)-1; i++ {
		a, _ := json.Marshal(mainTurn2Req.Messages[i])
		b, _ := json.Marshal(editTurn2Req.Messages[i])
		if string(a) != string(b) {
			t.Fatalf("prefix message %d diverged:\nmain: %s\nedit: %s", i, a, b)
		}
	}
	if got := editTurn2Req.Messages[len(editTurn2Req.Messages)-1].Content; got != "second prompt edited" {
		t.Fatalf("edited prompt = %q", got)
	}

	// Main transcript must remain untouched.
	savedMain, err := s.store.Get(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(savedMain.Messages) != 4 || savedMain.Messages[2].Content != "second prompt" {
		t.Fatalf("main transcript mutated: %+v", savedMain.Messages)
	}

	// Edit branch workspace must keep later.txt as-is and isolate branch writes from main.
	branches, err := s.store.Branches(sess.ID)
	if err != nil || len(branches) != 1 || branches[0].Kind != "edit" || branches[0].Index != 2 {
		t.Fatalf("branches = %+v, err=%v", branches, err)
	}
	branchWS := filepath.Join(s.branchRoot(sess.ID), "workspace", branches[0].ID)
	if got, err := os.ReadFile(filepath.Join(branchWS, "later.txt")); err != nil || string(got) != "keep-me" {
		t.Fatalf("edit branch missing later workspace file: %q %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(branchWS, "later.txt"), []byte("branch-only"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(reg.WorkspaceDir(), "later.txt")); err != nil || string(got) != "keep-me" {
		t.Fatalf("branch write leaked to main workspace: %q %v", got, err)
	}

	// Edit Turn 1 (index 0, with attachment) -> keeps existing attachment & clears prior history.
	wEdit1 := httptest.NewRecorder()
	s.Handler().ServeHTTP(wEdit1, httptest.NewRequest("POST", "/api/sessions/"+sess.ID+"/follow-up",
		strings.NewReader(`{"kind":"edit","index":0,"prompt":"first prompt revised"}`)))
	if wEdit1.Code != 200 {
		t.Fatalf("edit turn 1: %d %s", wEdit1.Code, wEdit1.Body.String())
	}
	editTurn1Req := seenReqs[3]
	if editTurn1Req.PromptCacheKey != mainTurn2Req.PromptCacheKey {
		t.Fatalf("edit turn 1 PromptCacheKey = %q, want %q", editTurn1Req.PromptCacheKey, mainTurn2Req.PromptCacheKey)
	}
	if editTurn1Req.Messages[0].Content != mainTurn2Req.Messages[0].Content {
		t.Fatalf("edit turn 1 system prompt diverged from main")
	}
	lastMsg := editTurn1Req.Messages[len(editTurn1Req.Messages)-1]
	if !strings.Contains(lastMsg.Content, "first prompt revised") || !strings.Contains(lastMsg.Content, "notes.csv") {
		t.Fatalf("edit turn 1 lost prompt or attachment: %q", lastMsg.Content)
	}

	// Nested edit: edit Turn 0 of the edit branch -> preserves attachment across repeated edits.
	branches, _ = s.store.Branches(sess.ID)
	edit1ID := branches[1].ID
	wNested := httptest.NewRecorder()
	s.Handler().ServeHTTP(wNested, httptest.NewRequest("POST", "/api/sessions/"+sess.ID+"/follow-up",
		strings.NewReader(fmt.Sprintf(`{"kind":"edit","parent_id":%q,"index":0,"prompt":"first prompt v3"}`, edit1ID))))
	if wNested.Code != 200 {
		t.Fatalf("nested edit: %d %s", wNested.Code, wNested.Body.String())
	}
	nestedReq := seenReqs[4]
	nestedLast := nestedReq.Messages[len(nestedReq.Messages)-1]
	if !strings.Contains(nestedLast.Content, "first prompt v3") || !strings.Contains(nestedLast.Content, "notes.csv") {
		t.Fatalf("nested edit lost preserved attachment: %q", nestedLast.Content)
	}

	// Invalid edit anchors: assistant reply index and internal tool-image user message.
	wBad := httptest.NewRecorder()
	s.Handler().ServeHTTP(wBad, httptest.NewRequest("POST", "/api/sessions/"+sess.ID+"/follow-up",
		strings.NewReader(`{"kind":"edit","index":1,"prompt":"cannot edit assistant"}`)))
	if wBad.Code != 400 {
		t.Fatalf("editing assistant reply returned %d, want 400", wBad.Code)
	}
}

func TestEditPromptCompactionInheritance(t *testing.T) {
	s, err := New(testConfig(), t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := s.store.Create("Compact edit")
	if err != nil {
		t.Fatal(err)
	}
	sess.Messages = []llm.Message{
		{Role: "user", Content: "u0"},
		{Role: "assistant", Content: "a0"},
		{Role: "user", Content: "u1"},
		{Role: "assistant", Content: "a1"},
		{Role: "user", Content: "u2"},
		{Role: "assistant", Content: "a2"},
	}
	sess.Compaction = &llm.Compaction{
		SummaryUpTo: 2,
		Summary:     "Summary of turn 0.",
		PruneUpTo:   4,
		AtCount:     6,
	}
	if err := s.store.Save(sess); err != nil {
		t.Fatal(err)
	}

	var seenReqs []llm.Request
	s.settings.entry("echo").client = &scriptedFollowUpProvider{
		step: func(_ context.Context, req llm.Request, emit llm.StreamCallback) (llm.Response, error) {
			seenReqs = append(seenReqs, req)
			emit("ok")
			return llm.Response{Message: llm.Message{Role: "assistant", Content: "ok"}}, nil
		},
	}

	// Edit u2 (index 4 >= SummaryUpTo 2, PruneUpTo 4): inherits Summary + PruneUpTo=4.
	wAfter := httptest.NewRecorder()
	s.Handler().ServeHTTP(wAfter, httptest.NewRequest("POST", "/api/sessions/"+sess.ID+"/follow-up",
		strings.NewReader(`{"kind":"edit","index":4,"prompt":"u2-edited"}`)))
	if wAfter.Code != 200 {
		t.Fatalf("edit after summary: %d %s", wAfter.Code, wAfter.Body.String())
	}
	foundSummary := false
	for _, m := range seenReqs[0].Messages {
		if strings.Contains(m.Content, "Summary of turn 0.") {
			foundSummary = true
		}
		if m.Content == "u0" {
			t.Fatalf("expected summarized turn 0 to remain compacted")
		}
	}
	if !foundSummary {
		t.Fatalf("edit branch after SummaryUpTo did not inherit compaction summary: %+v", seenReqs[0].Messages)
	}

	// Edit u0 (index 0 < SummaryUpTo 2): must discard Summary so old turn 0 cannot leak.
	wBefore := httptest.NewRecorder()
	s.Handler().ServeHTTP(wBefore, httptest.NewRequest("POST", "/api/sessions/"+sess.ID+"/follow-up",
		strings.NewReader(`{"kind":"edit","index":0,"prompt":"u0-edited"}`)))
	if wBefore.Code != 200 {
		t.Fatalf("edit before summary: %d %s", wBefore.Code, wBefore.Body.String())
	}
	for _, m := range seenReqs[1].Messages {
		if strings.Contains(m.Content, "Summary of turn 0.") {
			t.Fatalf("edit branch before SummaryUpTo leaked old summary: %+v", seenReqs[1].Messages)
		}
	}
	branches, _ := s.store.Branches(sess.ID)
	if len(branches) != 2 || branches[0].Compaction == nil || branches[1].Compaction != nil {
		t.Fatalf("unexpected branch compactions: b0=%+v b1=%+v", branches[0].Compaction, branches[1].Compaction)
	}
}

func TestFollowUpSelectionFocus(t *testing.T) {
	root := t.TempDir()
	s, err := New(testConfig(), root, "test")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := s.store.Create("Selection follow-up")
	if err != nil {
		t.Fatal(err)
	}
	sess.Messages = []llm.Message{
		{Role: "user", Content: "Compare merge sort and quicksort."},
		{Role: "assistant", Content: "Merge sort is O(n log n) worst-case and stable. Quicksort is O(n log n) average and in-place."},
		{Role: "user", Content: "unrelated later turn"},
		{Role: "assistant", Content: "unrelated later answer"},
	}
	if err := s.store.Save(sess); err != nil {
		t.Fatal(err)
	}

	var seen []llm.Request
	s.settings.entry("echo").client = &scriptedFollowUpProvider{
		step: func(_ context.Context, req llm.Request, emit llm.StreamCallback) (llm.Response, error) {
			seen = append(seen, req)
			emit("focused answer")
			return llm.Response{Message: llm.Message{Role: "assistant", Content: "focused answer"}}, nil
		},
	}

	// Turn 1: JSON follow-up with a selected excerpt inherits full prefix and focuses on the selection.
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest("POST", "/api/sessions/"+sess.ID+"/follow-up",
		strings.NewReader(`{"index":1,"prompt":"Why is it stable?","selection":"Merge sort is O(n log n) worst-case and stable."}`)))
	if w.Code != 200 {
		t.Fatalf("selection follow-up = %d %s", w.Code, w.Body.String())
	}
	if len(seen) != 1 {
		t.Fatalf("expected 1 model request, got %d", len(seen))
	}
	msgs := seen[0].Messages
	if len(msgs) != 4 || msgs[1].Content != "Compare merge sort and quicksort." || !strings.Contains(msgs[2].Content, "Quicksort") {
		t.Fatalf("expected inherited context prefix before focused follow-up: %+v", msgs)
	}
	if !strings.Contains(msgs[3].Content, "> Merge sort is O(n log n) worst-case and stable.") || !strings.Contains(msgs[3].Content, "Why is it stable?") {
		t.Fatalf("expected outbound user prompt to include selection focus and user question, got: %q", msgs[3].Content)
	}

	// Saved branch keeps Selection separate from clean user Question/Content and survives GET.
	branches, err := s.store.Branches(sess.ID)
	if err != nil || len(branches) != 1 {
		t.Fatalf("branches = %+v, err = %v", branches, err)
	}
	b := branches[0]
	if b.Selection != "Merge sort is O(n log n) worst-case and stable." {
		t.Fatalf("branch.Selection = %q", b.Selection)
	}
	if b.Turns[0].Question != "Why is it stable?" {
		t.Fatalf("turn question polluted: %q", b.Turns[0].Question)
	}
	if b.Turns[0].Messages[0].Content != "Why is it stable?" || b.Turns[0].Messages[0].Selection != b.Selection {
		t.Fatalf("saved user message unexpected: %+v", b.Turns[0].Messages[0])
	}

	// Turn 2: continuing in the same tab replays Turn 1's selection focus without repeating it on Turn 2.
	w2 := httptest.NewRecorder()
	s.Handler().ServeHTTP(w2, httptest.NewRequest("POST", "/api/sessions/"+sess.ID+"/follow-up",
		strings.NewReader(fmt.Sprintf(`{"branch_id":%q,"index":1,"revision":1,"prompt":"Show a trace."}`, b.ID))))
	if w2.Code != 200 {
		t.Fatalf("turn 2 = %d %s", w2.Code, w2.Body.String())
	}
	msgs2 := seen[1].Messages
	if len(msgs2) != 6 {
		t.Fatalf("expected 6 messages on turn 2, got %d: %+v", len(msgs2), msgs2)
	}
	if msgs2[3].Content != msgs[3].Content {
		t.Fatalf("turn 1 prompt formatting drifted between turns (breaks prompt cache):\nwant: %q\ngot:  %q", msgs[3].Content, msgs2[3].Content)
	}
	if msgs2[5].Content != "Show a trace." {
		t.Fatalf("turn 2 should not repeat selection wrapper: %q", msgs2[5].Content)
	}

	// Editing Turn 0 of a selection follow-up inherits the selection focus.
	wEdit := httptest.NewRecorder()
	s.Handler().ServeHTTP(wEdit, httptest.NewRequest("POST", "/api/sessions/"+sess.ID+"/follow-up",
		strings.NewReader(fmt.Sprintf(`{"kind":"edit","parent_id":%q,"index":0,"prompt":"What about memory?"}`, b.ID))))
	if wEdit.Code != 200 {
		t.Fatalf("edit turn 0 = %d %s", wEdit.Code, wEdit.Body.String())
	}
	msgsEdit := seen[2].Messages
	if !strings.Contains(msgsEdit[3].Content, "> Merge sort is O(n log n) worst-case and stable.") || !strings.Contains(msgsEdit[3].Content, "What about memory?") {
		t.Fatalf("edited turn 0 did not preserve selection focus: %q", msgsEdit[3].Content)
	}

	// Multipart upload follow-up also accepts the selection field.
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for _, kv := range [][2]string{
		{"index", "1"},
		{"prompt", "Compare with my notes"},
		{"selection", "Quicksort is O(n log n) average and in-place."},
	} {
		if err := mw.WriteField(kv[0], kv[1]); err != nil {
			t.Fatal(err)
		}
	}
	part, err := mw.CreateFormFile("files", "notes.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("sort notes\n"))
	_ = mw.Close()
	req := httptest.NewRequest("POST", "/api/sessions/"+sess.ID+"/follow-up", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	wMP := httptest.NewRecorder()
	s.Handler().ServeHTTP(wMP, req)
	if wMP.Code != 200 {
		t.Fatalf("multipart selection follow-up = %d %s", wMP.Code, wMP.Body.String())
	}
	msgsMP := seen[3].Messages
	if !strings.Contains(msgsMP[3].Content, "> Quicksort is O(n log n) average and in-place.") ||
		!strings.Contains(msgsMP[3].Content, "Compare with my notes") ||
		!strings.Contains(msgsMP[3].Content, "notes.txt") {
		t.Fatalf("multipart selection follow-up missing selection/prompt/attachment: %q", msgsMP[3].Content)
	}
}
