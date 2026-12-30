package llm

import (
	"context"
	"encoding/json"

	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/DemonGiggle/qwork/internal/chatgptoauth"
	"github.com/DemonGiggle/qwork/internal/testutil"
)

type wsReceivedFrame struct {
	ConnID int
	Auth   string
	Body   map[string]any
}

type scriptedWSServer struct {
	mu         sync.Mutex
	server     *httptest.Server
	connSeq    atomic.Int64
	httpCalls  atomic.Int64
	wsUpgrades atomic.Int64
	frames     []wsReceivedFrame
	onUpgrade  func(w http.ResponseWriter, r *http.Request) bool // return true if handled (rejected)
	onHTTPPost func(w http.ResponseWriter, r *http.Request)
	onFrame    func(connID int, conn *websocket.Conn, frame map[string]any) bool // return true to keep reading on same conn
}

func newScriptedWSServer(t *testing.T) *scriptedWSServer {
	t.Helper()
	s := &scriptedWSServer{}
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			s.wsUpgrades.Add(1)
			if s.onUpgrade != nil && s.onUpgrade(w, r) {
				return
			}
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			conn.SetReadLimit(chatGPTWSReadLimit)
			connID := int(s.connSeq.Add(1))
			auth := r.Header.Get("Authorization")
			defer conn.Close(websocket.StatusNormalClosure, "server done")
			for {
				_, raw, err := conn.Read(r.Context())
				if err != nil {
					return
				}
				var frame map[string]any
				if err := json.Unmarshal(raw, &frame); err != nil {
					return
				}
				s.mu.Lock()
				s.frames = append(s.frames, wsReceivedFrame{ConnID: connID, Auth: auth, Body: frame})
				s.mu.Unlock()
				if s.onFrame != nil {
					if !s.onFrame(connID, conn, frame) {
						return
					}
				}
			}
		}
		s.httpCalls.Add(1)
		if s.onHTTPPost != nil {
			s.onHTTPPost(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(s.server.Close)
	return s
}

func (s *scriptedWSServer) recordedFrames() []wsReceivedFrame {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]wsReceivedFrame, len(s.frames))
	copy(out, s.frames)
	return out
}

func writeWSJSON(conn *websocket.Conn, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return conn.Write(context.Background(), websocket.MessageText, data)
}

func TestChatGPTWSContinuationMultiTurnAndToolLoop(t *testing.T) {
	srv := newScriptedWSServer(t)
	turn := 0
	srv.onFrame = func(connID int, conn *websocket.Conn, frame map[string]any) bool {
		turn++
		// Emit internal WS metadata events to ensure they are silently ignored.
		_ = writeWSJSON(conn, map[string]any{"type": "codex.response.metadata", "turn_state": "opaque"})
		_ = writeWSJSON(conn, map[string]any{"type": "response.metadata", "moderation": "ok"})
		switch turn {
		case 1:
			// Simulate SIWC emitting items via output_item.done with empty completed output.
			_ = writeWSJSON(conn, map[string]any{
				"type":         "response.output_item.done",
				"output_index": 0,
				"item":         map[string]any{"type": "reasoning", "encrypted_content": "enc_1"},
			})
			_ = writeWSJSON(conn, map[string]any{
				"type":         "response.output_item.done",
				"output_index": 1,
				"item":         map[string]any{"type": "function_call", "id": "fc_1", "call_id": "call_1", "name": "read", "arguments": `{"path":"a.go"}`},
			})
			_ = writeWSJSON(conn, map[string]any{
				"type": "response.completed",
				"response": map[string]any{
					"id":     "resp_1",
					"status": "completed",
					"output": []any{},
					"usage":  map[string]any{"input_tokens": 200, "output_tokens": 20, "input_tokens_details": map[string]any{"cached_tokens": 0}},
				},
			})
		case 2:
			_ = writeWSJSON(conn, map[string]any{"type": "response.output_text.delta", "delta": "done"})
			_ = writeWSJSON(conn, map[string]any{
				"type": "response.completed",
				"response": map[string]any{
					"id":     "resp_2",
					"status": "completed",
					"output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "done"}}}},
					"usage":  map[string]any{"input_tokens": 260, "output_tokens": 10, "input_tokens_details": map[string]any{"cached_tokens": 200}},
				},
			})
		case 3:
			_ = writeWSJSON(conn, map[string]any{"type": "response.output_text.delta", "delta": "acknowledged"})
			_ = writeWSJSON(conn, map[string]any{
				"type": "response.completed",
				"response": map[string]any{
					"id":     "resp_3",
					"status": "completed",
					"output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "acknowledged"}}}},
					"usage":  map[string]any{"input_tokens": 300, "output_tokens": 12, "input_tokens_details": map[string]any{"cached_tokens": 260}},
				},
			})
		}
		return true
	}

	p := newTestWSChatGPTProvider(t, srv.server.URL, chatgptoauth.Tokens{AccessToken: "tok_1", RefreshToken: "ref_1"})
	tools := []Tool{{Name: "read", Description: "read file", Parameters: map[string]any{"type": "object"}}}

	// Turn 1: initial full context.
	history := []Message{
		{Role: "system", Content: "durable instructions"},
		{Role: "user", Content: "inspect a.go"},
	}
	resp1, err := p.Complete(context.Background(), Request{Model: "gpt-6.2-sol", Messages: history, Tools: tools, PromptCacheKey: "chat-lane-1"}, nil)
	if err != nil {
		t.Fatalf("turn 1: %v", err)
	}
	if resp1.ResponseID != "resp_1" || len(resp1.Message.ToolCalls) != 1 || resp1.Message.ToolCalls[0].ID != "call_1" {
		t.Fatalf("unexpected turn 1 response: %+v", resp1)
	}

	// Turn 2: tool result appended — should send ONLY function_call_output + previous_response_id.
	history = append(history, resp1.Message, Message{Role: "tool", ToolCallID: "call_1", Content: "package main"})
	resp2, err := p.Complete(context.Background(), Request{Model: "gpt-6.2-sol", Messages: history, Tools: tools, PromptCacheKey: "chat-lane-1"}, nil)
	if err != nil {
		t.Fatalf("turn 2: %v", err)
	}
	if resp2.ResponseID != "resp_2" || resp2.Message.Content != "done" {
		t.Fatalf("unexpected turn 2 response: %+v", resp2)
	}
	if cached, ok := resp2.Usage.KnownCacheRead(); !ok || cached != 200 {
		t.Fatalf("turn 2 cached tokens = %d,%v want 200,true", cached, ok)
	}

	// Turn 3: append-only developer context update + user replying with exact same text "done" as assistant.
	history = append(history, resp2.Message, Message{Role: "developer", Content: "cwd /repo"}, Message{Role: "user", Content: "done"})
	resp3, err := p.Complete(context.Background(), Request{Model: "gpt-6.2-sol", Messages: history, Tools: tools, PromptCacheKey: "chat-lane-1"}, nil)
	if err != nil {
		t.Fatalf("turn 3: %v", err)
	}
	if resp3.Message.Content != "acknowledged" {
		t.Fatalf("unexpected turn 3 content: %q", resp3.Message.Content)
	}

	frames := srv.recordedFrames()
	if len(frames) != 3 {
		t.Fatalf("frames = %d, want 3", len(frames))
	}
	if srv.wsUpgrades.Load() != 1 || srv.httpCalls.Load() != 0 {
		t.Fatalf("upgrades=%d http=%d, want 1 and 0", srv.wsUpgrades.Load(), srv.httpCalls.Load())
	}

	// Frame 1: full context, store:false, no stream/stream_id/previous_response_id.
	f1 := frames[0]
	if f1.Auth != "Bearer tok_1" || f1.Body["type"] != "response.create" || f1.Body["store"] != false {
		t.Fatalf("bad frame 1 header/contract: %+v", f1)
	}
	for _, forbidden := range []string{"stream", "stream_options", "stream_id", "previous_response_id", "prompt_cache_key"} {
		if _, ok := f1.Body[forbidden]; ok {
			t.Fatalf("frame 1 must omit %q: %v", forbidden, f1.Body)
		}
	}
	if in1 := f1.Body["input"].([]any); len(in1) != 2 {
		t.Fatalf("frame 1 input len = %d, want 2", len(in1))
	}

	// Frame 2: delta continuation on same connection, only tool output.
	f2 := frames[1]
	if f2.ConnID != f1.ConnID || f2.Body["previous_response_id"] != "resp_1" {
		t.Fatalf("frame 2 should continue resp_1 on same conn: %+v", f2)
	}
	in2 := f2.Body["input"].([]any)
	if len(in2) != 1 || in2[0].(map[string]any)["type"] != "function_call_output" {
		t.Fatalf("frame 2 input should only carry tool result: %+v", in2)
	}

	// Frame 3: delta continuation carrying developer cwd update + user "done" (not stripped!).
	f3 := frames[2]
	if f3.ConnID != f1.ConnID || f3.Body["previous_response_id"] != "resp_2" {
		t.Fatalf("frame 3 should continue resp_2 on same conn: %+v", f3)
	}
	in3 := f3.Body["input"].([]any)
	if len(in3) != 2 || in3[0].(map[string]any)["role"] != "developer" || in3[1].(map[string]any)["role"] != "user" {
		t.Fatalf("frame 3 input should carry [developer, user]: %+v", in3)
	}
}

func TestChatGPTWSContinuationEditedPromptAndBranchSwitch(t *testing.T) {
	srv := newScriptedWSServer(t)
	turn := 0
	sendCompleted := func(conn *websocket.Conn, id, text string) {
		_ = writeWSJSON(conn, map[string]any{"type": "response.output_text.delta", "delta": text})
		_ = writeWSJSON(conn, map[string]any{
			"type": "response.completed",
			"response": map[string]any{
				"id":     id,
				"status": "completed",
				"output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": text}}}},
			},
		})
	}
	srv.onFrame = func(connID int, conn *websocket.Conn, frame map[string]any) bool {
		turn++
		sendCompleted(conn, "resp_"+string(rune('0'+turn)), "answer-"+string(rune('0'+turn)))
		return true
	}

	p := newTestWSChatGPTProvider(t, srv.server.URL, chatgptoauth.Tokens{AccessToken: "tok_1", RefreshToken: "ref_1"})
	const cacheKey = "shared-session-cache-key"

	// Turn 1 (main): [dev, u1] -> resp_1 (answer-1)
	main1 := []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "u1"}}
	r1, err := p.Complete(context.Background(), Request{Model: "gpt-6.2-sol", Messages: main1, PromptCacheKey: cacheKey}, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Turn 2 (main): [dev, u1, answer-1, u2] -> resp_2 (answer-2)
	main2 := append(append([]Message(nil), main1...), r1.Message, Message{Role: "user", Content: "u2"})
	r2, err := p.Complete(context.Background(), Request{Model: "gpt-6.2-sol", Messages: main2, PromptCacheKey: cacheKey}, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Turn 3 (edited u2 in forked branch, same PromptCacheKey): [dev, u1, answer-1, u2-edited]
	// Must continue off resp_1 sending ONLY [u2-edited].
	edit2 := append(append([]Message(nil), main1...), r1.Message, Message{Role: "user", Content: "u2-edited"})
	if _, err := p.Complete(context.Background(), Request{Model: "gpt-6.2-sol", Messages: edit2, PromptCacheKey: cacheKey}, nil); err != nil {
		t.Fatal(err)
	}

	// Turn 4 (switch back to main Turn 3): [dev, u1, answer-1, u2, answer-2, u3]
	// Must still find resp_2 checkpoint and continue sending ONLY [u3].
	main3 := append(append([]Message(nil), main2...), r2.Message, Message{Role: "user", Content: "u3"})
	if _, err := p.Complete(context.Background(), Request{Model: "gpt-6.2-sol", Messages: main3, PromptCacheKey: cacheKey}, nil); err != nil {
		t.Fatal(err)
	}

	// Turn 5 (edited u1 at index 0): [dev, u1-edited]
	// No prior checkpoint matches -> full input without previous_response_id.
	edit1 := []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "u1-edited"}}
	if _, err := p.Complete(context.Background(), Request{Model: "gpt-6.2-sol", Messages: edit1, PromptCacheKey: cacheKey}, nil); err != nil {
		t.Fatal(err)
	}

	frames := srv.recordedFrames()
	if len(frames) != 5 {
		t.Fatalf("frames = %d, want 5", len(frames))
	}
	if frames[2].Body["previous_response_id"] != "resp_1" {
		t.Fatalf("edited u2 frame previous_response_id = %v, want resp_1", frames[2].Body["previous_response_id"])
	}
	if in := frames[2].Body["input"].([]any); len(in) != 1 {
		t.Fatalf("edited u2 input len = %d, want 1: %+v", len(in), in)
	}
	if frames[3].Body["previous_response_id"] != "resp_2" {
		t.Fatalf("main turn 3 frame previous_response_id = %v, want resp_2", frames[3].Body["previous_response_id"])
	}
	if in := frames[3].Body["input"].([]any); len(in) != 1 {
		t.Fatalf("main turn 3 input len = %d, want 1: %+v", len(in), in)
	}
	if _, hasPrev := frames[4].Body["previous_response_id"]; hasPrev {
		t.Fatalf("edited u1 frame should omit previous_response_id: %+v", frames[4].Body)
	}
	if in := frames[4].Body["input"].([]any); len(in) != 2 {
		t.Fatalf("edited u1 input len = %d, want 2: %+v", len(in), in)
	}
}

func newTestWSChatGPTProvider(t *testing.T, url string, tokens chatgptoauth.Tokens) *chatGPTProvider {
	testutil.FakeStore(t)
	t.Helper()
	p := newChatGPT("")
	p.ws.baseURL = url
	p.path = filepath.Join(t.TempDir(), "test.json")
	tokens.ClientID = "oaiapp_test"
	tokens.ExpiresAt = time.Now().Add(time.Hour).Unix()
	tokens.Scopes = []string{chatgptoauth.PlanScope}
	if err := chatgptoauth.Save(p.path, tokens); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	return p
}

type chatGPTTestTransport func(*http.Request) (*http.Response, error)

func (f chatGPTTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestChatGPTFallback(t *testing.T) {
	p := newTestWSChatGPTProvider(t, "invalid", chatgptoauth.Tokens{AccessToken: "test", RefreshToken: "refresh"})
	var calls int
	p.client.Transport = chatGPTTestTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Authorization") != "Bearer test" || r.URL.Host != "api.openai.com" {
			t.Fatal("unexpected authorization or host")
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["store"] != false || body["previous_response_id"] != nil || body["input"].([]any)[0].(map[string]any)["role"] != "developer" {
			t.Fatal(body)
		}
		if calls == 1 {
			if body["prompt_cache_key"] != "stable" {
				t.Fatal(body)
			}
			return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader("unsupported prompt_cache_key"))}, nil
		}
		if body["prompt_cache_key"] != nil {
			t.Fatal(body)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`data: {"type":"response.completed","response":{"id":"resp_ok","status":"completed"}}

`))}, nil
	})
	resp, err := p.Complete(context.Background(), Request{Model: "gpt-5.4", PromptCacheKey: "stable", Messages: []Message{{Role: "system", Content: "rules"}, {Role: "user", Content: "question"}}}, nil)
	if err != nil || resp.ResponseID != "resp_ok" || calls != 2 {
		t.Fatalf("%v %v %d", resp, err, calls)
	}
}

func TestChatGPTModelEfforts(t *testing.T) {
	p := newTestWSChatGPTProvider(t, "invalid", chatgptoauth.Tokens{AccessToken: "test", RefreshToken: "refresh"})
	var want string
	lookups := 0
	p.client.Transport = chatGPTTestTransport(func(r *http.Request) (*http.Response, error) {
		reply := `data: {"type":"response.completed","response":{"id":"resp_ok","status":"completed"}}

`
		if r.URL.Path == "/v1/models" {
			lookups++
			reply = `{"models":[{"slug":"a","supported_reasoning_levels":[{"effort":"future_effort"},{"effort":"future_effort"}]},{"slug":"b","supported_reasoning_levels":[{"effort":"minimal"}]},{"slug":"c"}]}`
		} else {
			var body struct{ Reasoning *struct{ Effort string } }
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if want == "" {
				if body.Reasoning != nil {
					t.Fatal("expected default reasoning")
				}
			} else if body.Reasoning == nil || body.Reasoning.Effort != want {
				t.Fatalf("want %q got %+v", want, body.Reasoning)
			}
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply))}, nil
	})
	for _, tc := range []struct{ model, level, sent string }{
		{"a", "minimal", ""}, {"a", "future_effort", "future_effort"}, {"b", "minimal", "minimal"}, {"c", "high", ""}, {"b", "", ""},
	} {
		want = tc.sent
		if _, err := p.Complete(context.Background(), Request{Model: tc.model, ThinkingLevel: tc.level, Messages: []Message{{Role: "user", Content: "hello"}}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if lookups != 1 || len(p.ThinkingLevels()["a"]) != 1 {
		t.Fatal(lookups, p.ThinkingLevels())
	}
}
