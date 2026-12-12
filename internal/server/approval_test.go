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
		done <- s.waitToolApproval(ctx, "s1", llm.ToolCall{ID: "write"}, func(event string, payload any) bool {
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
