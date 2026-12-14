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
	for _, activate := range []bool{false, true} {
		_, e = s.syncTools(func() error {
			return s.vault.SelectTools(s.tools.ToolsDir(), before.Heads["tools"], after.Heads["tools"], activate)
		})
		vaultCheck(t, e)
		if !activate {
			assertFile(file, "v2")
		}
	}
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
