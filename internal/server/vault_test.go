package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/DemonGiggle/qwork/internal/llm"
	"github.com/DemonGiggle/qwork/internal/sessions"
	"github.com/DemonGiggle/qwork/internal/tools"
)

func vaultCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestVaultForkRetentionAndReuse(t *testing.T) {
	root := t.TempDir()
	s, e := New(testConfig(), root, "test")
	vaultCheck(t, e)
	request := func(method, path, body string, code int) string {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		s.Handler().ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	var sess sessions.Session
	create := func() { vaultCheck(t, json.Unmarshal([]byte(request("POST", "/api/sessions", "{}", 200)), &sess)) }
	create()
	id := sess.ID
	base := "/api/sessions/" + id
	file := filepath.Join(s.mainDir(id), "note.txt")
	vaultCheck(t, os.WriteFile(file, []byte("first"), 0600))
	vaultCheck(t, json.Unmarshal([]byte(request("POST", base+"/chat", `{"prompt":"hello"}`, 200)), &sess))
	anchor := sess.Messages[len(sess.Messages)-1].Snapshot
	if anchor == "" {
		t.Fatal("missing reply checkpoint")
	}
	vaultCheck(t, os.WriteFile(file, []byte("second"), 0600))
	request("POST", base+"/chat", `{"prompt":"again"}`, 200)
	var wg sync.WaitGroup
	for _, name := range []string{"left", "right"} {
		wg.Go(func() {
			r := httptest.NewRequest("POST", base+"/follow-up", strings.NewReader(fmt.Sprintf(`{"index":1,"prompt":%q}`, name)))
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, r)
			if w.Code != 200 || !strings.Contains(w.Body.String(), `"answer"`) {
				t.Error(w.Code, w.Body.String())
			}
		})
	}
	wg.Wait()
	branches, e := s.store.Branches(id)
	vaultCheck(t, e)
	if len(branches) != 2 {
		t.Fatal(branches)
	}
	for _, b := range branches {
		path := filepath.Join(s.branchRoot(id), "workspace", b.ID, "note.txt")
		data, e := os.ReadFile(path)
		vaultCheck(t, e)
		if string(data) != "first" {
			t.Fatal(string(data))
		}
		vaultCheck(t, os.WriteFile(path, []byte(b.ID), 0600))
	}
	data, e := os.ReadFile(file)
	vaultCheck(t, e)
	if string(data) != "second" {
		t.Fatal(string(data))
	}
	// Continuing captures the edits. A nested fork of the first answer must
	// still use its old snapshot, even after restarting the server.
	parent := branches[0].ID
	request("POST", base+"/follow-up", fmt.Sprintf(`{"branch_id":%q,"revision":1,"prompt":"continue"}`, parent), 200)
	s, e = New(testConfig(), root, "restart")
	vaultCheck(t, e)
	request("POST", base+"/follow-up", fmt.Sprintf(`{"parent_id":%q,"index":0,"prompt":"nested"}`, parent), 200)
	all, e := s.store.Branches(id)
	vaultCheck(t, e)
	if len(all) != 3 {
		t.Fatal(all)
	}
	nested, e := os.ReadFile(filepath.Join(s.branchRoot(id), "workspace", all[2].ID, "note.txt"))
	vaultCheck(t, e)
	if string(nested) != "first" {
		t.Fatal("nested branch inherited later changes", string(nested))
	}
	request("DELETE", base, "", 200)
	if _, e = os.Stat(s.branchRoot(id)); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	if got := request("GET", "/api/vault/snapshots/"+anchor+"/files/note.txt", "", 200); got != "first" {
		t.Fatal(got)
	}
	c, e := s.vault.Read()
	vaultCheck(t, e)
	for _, b := range branches {
		head := c.Snapshots[c.Heads[id+"/"+b.ID]]
		got := request("GET", "/api/vault/revisions/"+head.Files["note.txt"]+"/files", "", 200)
		if got != b.ID {
			t.Fatal(got)
		}
	}
	create()
	body := fmt.Sprintf(`{"scope":%q,"revision":%q}`, sess.ID, c.Snapshots[anchor].Files["note.txt"])
	request("POST", "/api/vault/restore", body, 200)
	request("POST", "/api/vault/restore", body, 409)
	data, e = os.ReadFile(filepath.Join(s.mainDir(sess.ID), "note.txt"))
	vaultCheck(t, e)
	if string(data) != "first" {
		t.Fatal(string(data))
	}
}

func TestVaultToolPinAndRollback(t *testing.T) {
	s, e := New(testConfig(), t.TempDir(), "test")
	vaultCheck(t, e)
	reg, e := s.tools.ForSession("alpha")
	vaultCheck(t, e)
	file := filepath.Join(s.tools.ToolsDir(), "job.py")
	vaultCheck(t, os.WriteFile(file, []byte("v1"), 0600))
	cleanup, e := s.prepareTurn("alpha", reg)
	vaultCheck(t, e)
	defer cleanup()
	before, e := s.vault.Read()
	vaultCheck(t, e)
	res, e := reg.ExecuteDetailed(context.Background(), llm.ToolCall{Name: "save_tool", Arguments: json.RawMessage(`{"name":"job.py","description":"demo","usage":"python job.py","content":"v2"}`)})
	vaultCheck(t, e)
	if res.IsError {
		t.Fatal(res.Content)
	}
	assertFile := func(path, text string) {
		b, e := os.ReadFile(path)
		vaultCheck(t, e)
		if string(b) != text {
			t.Fatal(string(b))
		}
	}
	assertFile(filepath.Join(reg.ToolsDir(), "job.py"), "v1")
	assertFile(file, "v2")
	after, e := s.vault.Read()
	vaultCheck(t, e)
	vaultCheck(t, s.tools.RestoreTool(s.vault, "job.py", before.Heads["tools"], after.Heads["tools"]))
	assertFile(file, "v1")
	if _, e = os.Stat(filepath.Join(s.tools.ToolsDir(), "manifest.json")); !os.IsNotExist(e) {
		t.Fatal("manifest rollback", e)
	}
}

func TestVaultDeleteFailsClosed(t *testing.T) {
	root := t.TempDir()
	s, e := New(testConfig(), root, "test")
	vaultCheck(t, e)
	sess, e := s.store.Create("safe")
	vaultCheck(t, e)
	reg, e := s.tools.ForSession(sess.ID)
	vaultCheck(t, e)
	path := filepath.Join(reg.WorkspaceDir(), "keep")
	vaultCheck(t, os.WriteFile(path, []byte("saved"), 0600))
	vaultCheck(t, os.Mkdir(filepath.Join(root, ".qwork", "vault", "transactions", "pending.json"), 0700))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest("DELETE", "/api/sessions/"+sess.ID, nil))
	if w.Code != 500 {
		t.Fatal(w.Code)
	}
	_, e = s.store.Get(sess.ID)
	vaultCheck(t, e)
	_, e = os.Stat(path)
	vaultCheck(t, e)
}

func TestVaultMutations(t *testing.T) {
	s, e := New(testConfig(), t.TempDir(), "test")
	vaultCheck(t, e)
	reg, e := s.tools.ForSession("capture")
	vaultCheck(t, e)
	cleanup, e := s.prepareTurn("capture", reg)
	vaultCheck(t, e)
	defer cleanup()
	var checkpoints []string
	for _, call := range []llm.ToolCall{
		{Name: "write", Arguments: json.RawMessage(`{"path":"file.txt","content":"first"}`)},
		{Name: "edit", Arguments: json.RawMessage(`{"path":"file.txt","old_text":"first","new_text":"second"}`)},
		{Name: "shell", Arguments: json.RawMessage(`{"command":"echo third > file.txt"}`)},
	} {
		res, e := reg.ExecuteDetailed(context.Background(), call)
		vaultCheck(t, e)
		if res.IsError || res.Snapshot == "" {
			t.Fatalf("%s: %+v", call.Name, res)
		}
		checkpoints = append(checkpoints, res.Snapshot)
	}
	for i, want := range []string{"first", "second", "third"} {
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/vault/snapshots/"+checkpoints[i]+"/files/file.txt", nil))
		if w.Code != 200 || strings.TrimSpace(w.Body.String()) != want {
			t.Fatal(i, w.Code, w.Body.String())
		}
	}
}

func TestToolHistoryAndIndividualRestore(t *testing.T) {
	s, err := New(testConfig(), t.TempDir(), "test")
	vaultCheck(t, err)
	request := func(method, body string, want int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, "/api/vault/tools", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("got %d, want %d: %s", w.Code, want, w.Body)
		}
		return w.Body.Bytes()
	}
	type catalog struct {
		Head  string
		Tools map[string]tools.ToolHistory
	}
	read := func() catalog {
		t.Helper()
		var c catalog
		vaultCheck(t, json.Unmarshal(request("GET", "", 200), &c))
		return c
	}
	file := func(name string) string { return filepath.Join(s.tools.ToolsDir(), name) }
	write := func(name, text string) { t.Helper(); vaultCheck(t, os.WriteFile(file(name), []byte(text), 0600)) }
	write("a.py", "first")
	write("manifest.json", `{"version":1,"tools":[{"file":"a.py","description":"original","usage":"python a.py","tags":["one"]}]}`)
	first := read()
	write("a.py", "second")
	write("b.py", "unrelated")
	write("manifest.json", `{"version":1,"tools":[{"file":"a.py","description":"changed"},{"file":"b.py","description":"keep"}]}`)
	second := read()
	write("manifest.json", `{"version":1,"tools":[{"file":"a.py","description":"only metadata changed"},{"file":"b.py","description":"keep"}]}`)
	third := read()
	if len(third.Tools) != 2 || third.Tools["a.py"].Current != 3 || third.Tools["b.py"].Current != 1 {
		t.Fatal(third)
	}
	restore := func(name, expected string, want int) {
		t.Helper()
		request("POST", fmt.Sprintf(`{"path":%q,"snapshot":%q,"expected":%q}`, name, first.Head, expected), want)
	}
	restore("a.py", second.Head, 409)
	restore("manifest.json", third.Head, 400)
	restore("b.py", third.Head, 400)
	restore("a.py", third.Head, 200)
	c := read()
	if a := c.Tools["a.py"]; a.Current != 1 || len(a.Versions) != 3 {
		t.Fatal(a)
	}
	saved, err := s.tools.ListSavedTools()
	vaultCheck(t, err)
	if len(saved) != 2 || saved[0].Description != "original" || saved[0].Usage != "python a.py" || strings.Join(saved[0].Tags, ",") != "one" || saved[1].Description != "keep" {
		t.Fatal(saved)
	}
	for name, want := range map[string]string{"a.py": "first", "b.py": "unrelated"} {
		got, err := os.ReadFile(file(name))
		vaultCheck(t, err)
		if string(got) != want {
			t.Fatal(name, string(got))
		}
	}
	vaultCheck(t, os.Remove(file("a.py")))
	removed := read()
	if removed.Tools["a.py"].Current != 0 {
		t.Fatal("removed tool still active")
	}
	restore("a.py", removed.Head, 200)
	if a := read().Tools["a.py"]; a.Current != 1 || len(a.Versions) != 3 {
		t.Fatal(a)
	}
}
