package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func openAITestServer(t *testing.T, check func(t *testing.T, r *http.Request, body map[string]any), respBody string, status int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			t.Errorf("path = %q", r.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		if check != nil {
			check(t, r, body)
		}
		w.Header().Set("Content-Type", "application/json")
		if status != 0 {
			w.WriteHeader(status)
		}
		_, _ = w.Write([]byte(respBody))
	}))
}

func TestOpenAICompleteText(t *testing.T) {
	var gotAuth, gotUA, gotSession string
	srv := openAITestServer(t, func(t *testing.T, r *http.Request, body map[string]any) {
		gotAuth = r.Header.Get("Authorization")
		gotUA = r.Header.Get("User-Agent")
		gotSession = r.Header.Get("x-opencode-session")
		if body["model"] != "gpt-5-mini" {
			t.Errorf("model = %v", body["model"])
		}
		if body["stream"] != true {
			t.Errorf("stream should be true with a text callback")
		}
	}, `{"choices":[{"message":{"role":"assistant","content":"hi there"}}]}`, 0)
	defer srv.Close()

	p := NewOpenAI(srv.URL, "sk-test")
	var streamed string
	resp, err := p.Complete(context.Background(), Request{
		Model:    "gpt-5-mini",
		Messages: []Message{{Role: "user", Content: "hi"}},
	}, func(d string) { streamed += d })
	if err != nil {
		t.Fatal(err)
	}
	if resp.Message.Content != "hi there" {
		t.Fatalf("content = %q", resp.Message.Content)
	}
	if streamed != "hi there" {
		t.Fatalf("streamed = %q", streamed)
	}
	if gotAuth != "Bearer sk-test" {
		t.Fatalf("auth = %q", gotAuth)
	}
	if gotUA == "qwork" {
		t.Fatalf("plain openai should not send qwork User-Agent, got %q", gotUA)
	}
	if gotSession != "" {
		t.Fatalf("plain openai should not send session, got %q", gotSession)
	}
}

func TestOpenAICompleteToolCalls(t *testing.T) {
	srv := openAITestServer(t, func(t *testing.T, r *http.Request, body map[string]any) {
		tools, _ := body["tools"].([]any)
		if len(tools) != 1 {
			t.Errorf("tools = %v", body["tools"])
		}
		if body["tool_choice"] != "auto" {
			t.Errorf("tool_choice = %v", body["tool_choice"])
		}
	}, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[
		{"id":"c1","type":"function","function":{"name":"read","arguments":"{\"path\":\"a.txt\"}"}}
	]}}]}`, 0)
	defer srv.Close()

	p := NewOpenAI(srv.URL, "k")
	resp, err := p.Complete(context.Background(), Request{
		Model:    "m",
		Messages: []Message{{Role: "user", Content: "read"}},
		Tools:    []Tool{{Name: "read", Description: "r", Parameters: map[string]any{"type": "object"}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Message.ToolCalls) != 1 {
		t.Fatalf("toolcalls = %+v", resp.Message.ToolCalls)
	}
	if resp.Message.ToolCalls[0].Name != "read" || resp.Message.ToolCalls[0].ID != "c1" {
		t.Fatalf("toolcall = %+v", resp.Message.ToolCalls[0])
	}
}

func TestOpenAIHandlesBadArgsAndEmptyChoices(t *testing.T) {
	// Garbage arguments fall back to {}.
	srv := openAITestServer(t, nil, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[
		{"id":"c1","type":"function","function":{"name":"read","arguments":"not-json"}}
	]}}]}`, 0)
	defer srv.Close()
	p := NewOpenAI(srv.URL, "k")
	resp, err := p.Complete(context.Background(), Request{Model: "m"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(resp.Message.ToolCalls[0].Arguments) != "{}" {
		t.Fatalf("args = %s", resp.Message.ToolCalls[0].Arguments)
	}

	// Empty choices is an error.
	srv2 := openAITestServer(t, nil, `{"choices":[]}`, 0)
	defer srv2.Close()
	if _, err := NewOpenAI(srv2.URL, "k").Complete(context.Background(), Request{Model: "m"}, nil); err == nil {
		t.Fatal("want error for empty choices")
	}

	// Non-2xx is an error with status.
	srv3 := openAITestServer(t, nil, `{"error":"nope"}`, 401)
	defer srv3.Close()
	if _, err := NewOpenAI(srv3.URL, "k").Complete(context.Background(), Request{Model: "m"}, nil); err == nil {
		t.Fatal("want error for 401")
	}
}

func TestOpenAISendsImageParts(t *testing.T) {
	srv := openAITestServer(t, func(t *testing.T, r *http.Request, body map[string]any) {
		messages, _ := body["messages"].([]any)
		if len(messages) != 1 {
			t.Fatalf("messages = %v", body["messages"])
		}
		msg, _ := messages[0].(map[string]any)
		parts, ok := msg["content"].([]any)
		if !ok || len(parts) != 2 {
			t.Fatalf("content = %v", msg["content"])
		}
		text, _ := parts[0].(map[string]any)
		if text["type"] != "text" || text["text"] != "describe" {
			t.Fatalf("text part = %v", parts[0])
		}
		image, _ := parts[1].(map[string]any)
		imageURL, _ := image["image_url"].(map[string]any)
		if image["type"] != "image_url" || imageURL["url"] != "data:image/png;base64,AQID" {
			t.Fatalf("image part = %v", parts[1])
		}
	}, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`, 0)
	defer srv.Close()

	resp, err := NewOpenAI(srv.URL, "k").Complete(context.Background(), Request{
		Model: "m",
		Messages: []Message{{
			Role: "user", Content: "describe", Images: []Image{{MediaType: "image/png", Data: []byte{1, 2, 3}}},
		}},
	}, nil)
	if err != nil || resp.Message.Content != "ok" {
		t.Fatalf("resp = %+v, %v", resp, err)
	}
}

func TestOpenAICompatibleKind(t *testing.T) {
	p := NewOpenAICompatible("gateway", "http://x", "k")
	if p.Name() != "gateway" || p.Kind() != "gateway" {
		t.Fatalf("kind = %q %q", p.Name(), p.Kind())
	}
	if NewOpenAI("", "k").baseURL != DefaultOpenAIBaseURL {
		t.Fatal("default baseURL not applied")
	}
}
