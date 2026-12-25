package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DemonGiggle/qwork/internal/llm"
)

func TestToolApprovalIsLocalSessionBoundAndOneUse(t *testing.T) {
	s := &Server{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	nonce := make(chan string, 1)
	done := make(chan bool, 1)
	go func() {
		done <- s.waitToolApproval(ctx, "s1", "s1", llm.ToolCall{ID: "write"}, true, nil, func(event string, payload any) bool {
			if event != "tool_approval" {
				return false
			}
			nonce <- payload.(map[string]string)["nonce"]
			return true
		})
	}()
	var key string
	select {
	case key = <-nonce:
	case <-time.After(time.Second):
		t.Fatal("no approval proposal")
	}
	request := func(session, origin, token, remote string) int {
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8765/api/sessions/"+session+"/tool-approval",
			strings.NewReader(fmt.Sprintf(`{"nonce":%q,"allow":true}`, token)))
		r.Header.Set("Origin", origin)
		r.Header.Set("X-Qwork-Approval", "1")
		r.RemoteAddr = remote
		w := httptest.NewRecorder()
		s.handleToolApproval(w, r, session)
		return w.Code
	}
	const local = "http://127.0.0.1:8765"
	const peer = "127.0.0.1:9000"
	if got := request("s1", "https://example.org", key, peer); got != http.StatusForbidden {
		t.Fatalf("cross-origin got %d", got)
	}
	if got := request("s1", local, key, "192.0.2.1:9000"); got != http.StatusForbidden {
		t.Fatalf("remote peer got %d", got)
	}
	if got := request("s2", local, key, peer); got != http.StatusConflict {
		t.Fatalf("wrong session got %d", got)
	}
	if got := request("s1", local, strings.Repeat("0", 48), peer); got != http.StatusConflict {
		t.Fatalf("wrong nonce got %d", got)
	}
	if got := request("s1", local, key, peer); got != http.StatusNoContent {
		t.Fatalf("correct decision got %d", got)
	}
	if got := request("s1", local, key, peer); got != http.StatusConflict {
		t.Fatalf("replay got %d", got)
	}
	select {
	case allow := <-done:
		if !allow {
			t.Fatal("valid decision rejected")
		}
	case <-time.After(time.Second):
		t.Fatal("approval did not unblock")
	}
}

func TestImageApprovalScopes(t *testing.T) {
	root := t.TempDir()
	start := func() *Server {
		s, err := NewWithLogger(testConfig(), root, "test", nil)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := start()
	local := func(method, path, body string) int {
		t.Helper()
		r := httptest.NewRequest(method, "http://127.0.0.1:8765"+path, strings.NewReader(body))
		r.Header.Set("Origin", "http://127.0.0.1:8765")
		r.Header.Set("X-Qwork-Approval", "1")
		r.RemoteAddr = "127.0.0.1:9000"
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w.Code
	}
	const image = "generate_image"
	check := func(id, tool string, localUI bool, decision string, want bool) {
		t.Helper()
		asked := false
		got := s.waitToolApproval(context.Background(), id, id+"/branch", llm.ToolCall{Name: tool}, localUI, nil, func(_ string, payload any) bool {
			asked = true
			if decision == "" {
				return false
			}
			body := fmt.Sprintf(`{"nonce":%q,%s}`, payload.(map[string]string)["nonce"], decision)
			code := local("POST", "/api/sessions/"+id+"/tool-approval", body)
			if code == 400 && tool != image {
				return false
			}
			if code != 204 {
				t.Fatalf("approval HTTP %d", code)
			}
			return true
		})
		if got != want || asked != (decision != "") {
			t.Fatalf("%s %s decision=%q: asked=%v allowed=%v", id, tool, decision, asked, got)
		}
	}
	const once = `"allow":true`
	const session = `"allow":true,"session":true`
	const deny = `"allow":false`
	check("one", image, true, once, true)
	check("one", image, true, deny, false)
	check("one", "delete_tool", true, session, false)
	check("one", image, true, session, true)
	check("one", image, true, "", true)
	check("one", image, false, "", false)
	check("two", image, true, deny, false)
	check("one", "delete_tool", true, deny, false)
	if !s.waitToolApproval(context.Background(), "one", "one", llm.ToolCall{Name: image}, true, nil, func(string, any) bool { return false }) {
		t.Fatal("main chat did not share the follow-up grant")
	}
	s = start()
	check("one", image, true, deny, false)
	const prefix = `{"provider":"echo","model":"echo","confirm_images":`
	if configRequest(s, "PUT", prefix+"false}").Code != 403 {
		t.Fatal("untrusted request disabled confirmation")
	}
	if local("PUT", "/api/config", prefix+"false}") != 200 || configRequest(s, "PUT", `{"provider":"echo","model":"echo"}`).Code != 200 {
		t.Fatal("settings update failed")
	}
	s = start()
	check("two", image, true, "", true)
	check("two", "delete_tool", true, deny, false)
	check("two", image, false, "", false)
	if local("PUT", "/api/config", prefix+"true}") != 200 {
		t.Fatal("could not restore confirmation")
	}
	check("two", image, true, deny, false)
	check("two", image, true, session, true)
	if local("PUT", "/api/config", prefix+"false}") != 200 || local("PUT", "/api/config", prefix+"true}") != 200 {
		t.Fatal("could not reset session approvals")
	}
	check("two", image, true, deny, false)
}

func TestPrivilegedReviewExpiresAndRequiresUI(t *testing.T) {
	s := &Server{}
	call := llm.ToolCall{ID: "exact", Name: "upload_file", Arguments: []byte(`{"url":"https://example.org/report","file":"report.pdf"}`)}
	sent := false
	send := func(event string, raw any) bool {
		payload := raw.(map[string]string)
		if event != "tool_approval" || payload["name"] != call.Name || payload["arguments"] != string(call.Arguments) || !strings.Contains(payload["access"], "POST") || payload["expires"] == "" {
			t.Fatal("missing review details")
		}
		sent = true
		return true
	}
	if s.waitToolApproval(t.Context(), "main", "main", call, false, nil, send) || sent {
		t.Fatal("offered a grant without a local UI")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if s.waitToolApproval(ctx, "main", "main/branch", call, true, nil, send) || !sent || len(s.approvals) != 0 {
		t.Fatal("expired review survived")
	}
}
