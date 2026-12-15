package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DemonGiggle/qwork/internal/llm"
	"github.com/DemonGiggle/qwork/internal/sessions"
	"github.com/DemonGiggle/qwork/internal/vault"
)

func TestSaveAndRestoreArtifactWithoutChat(t *testing.T) {
	s, e := New(testConfig(), t.TempDir(), "test")
	vaultCheck(t, e)
	call := func(method, path, body string, code int, out any) {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		s.Handler().ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		if out != nil {
			vaultCheck(t, json.Unmarshal(w.Body.Bytes(), out))
		}
	}
	var sess sessions.Session
	call("POST", "/api/sessions", "{}", 200, &sess)
	var snap vault.Snapshot
	scan := func(text string) string {
		vaultCheck(t, os.WriteFile(filepath.Join(s.mainDir(sess.ID), "result.csv"), []byte(text), 0600))
		call("POST", "/api/vault/scan", fmt.Sprintf(`{"scope":%q}`, sess.ID), 200, &snap)
		return snap.Files["result.csv"]
	}
	source := scan("one")
	const path = "/api/vault/artifacts"
	var a vault.Artifact
	call("POST", path, fmt.Sprintf(`{"title":"Sales","revision":%q}`, source), 400, nil)
	call("POST", path, fmt.Sprintf(`{"title":"Sales","description":"Months","revision":%q}`, source), 200, &a)
	first := a.Current
	item := path + "/" + a.ID
	call("POST", item+"/versions", fmt.Sprintf(`{"revision":%q,"change":"Added June","expected":%q}`, scan("two"), a.Token), 200, &a)
	call("DELETE", "/api/sessions/"+sess.ID, "", 200, nil)
	call("POST", item+"/details", fmt.Sprintf(`{"title":"Summary","description":"Monthly totals","expected":%q}`, a.Token), 200, &a)
	restore := fmt.Sprintf(`{"revision":%q,"expected":%q}`, first, a.Token)
	call("POST", item+"/restore", restore, 200, &a)
	call("POST", item+"/restore", restore, 409, nil)
	if a.Current != first || a.Title != "Summary" || len(a.Versions) != 2 {
		t.Fatal(a)
	}
	call("DELETE", item+"?expected="+a.Token, "", 200, nil)
	call("GET", "/api/vault/revisions/"+first+"/files", "", 404, nil)
	call("GET", "/api/vault/revisions/"+source+"/files", "", 200, nil)
}

func TestAgentPublishesOnlyExplicitDeliverables(t *testing.T) {
	s, e := New(testConfig(), t.TempDir(), "test")
	vaultCheck(t, e)
	reg, e := s.tools.ForSession("example")
	vaultCheck(t, e)
	cleanup, e := s.prepareTurn("example", reg)
	vaultCheck(t, e)
	defer cleanup()
	run := func(name, args string, fail bool) string {
		t.Helper()
		res, e := reg.ExecuteDetailed(context.Background(), llm.ToolCall{Name: name, Arguments: json.RawMessage(args)})
		vaultCheck(t, e)
		if res.IsError != fail {
			t.Fatal(res)
		}
		return res.Content
	}
	run("write", `{"path":"result.txt","content":"one"}`, false)
	run("create_artifact", `{"path":"../result.txt","title":"Result","description":"Test"}`, true)
	run("create_artifact", `{"path":"result.txt","title":"Result"}`, true)
	text := run("create_artifact", `{"path":"result.txt","title":"Result","description":"Examples"}`, false)
	c, e := s.vault.Read()
	vaultCheck(t, e)
	if len(c.Artifacts) != 1 {
		t.Fatal(c.Artifacts)
	}
	for _, a := range c.Artifacts {
		if !strings.Contains(text, a.ID) || !strings.Contains(text, a.Token) {
			t.Fatal(text)
		}
		run("write", `{"path":"result.txt","content":"two"}`, false)
		run("save_artifact_version", fmt.Sprintf(`{"artifact_id":%q,"token":%q,"path":"result.txt","change":"Second example"}`, a.ID, a.Token), false)
		c, e = s.vault.Read()
		vaultCheck(t, e)
		if len(c.Artifacts[a.ID].Versions) != 2 {
			t.Fatal(c.Artifacts)
		}
	}
}
