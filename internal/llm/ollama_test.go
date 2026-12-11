package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func ollamaServer(t *testing.T, respBody string, status int, check func(t *testing.T, r *http.Request, body map[string]any)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/api/chat") {
			t.Errorf("path = %q", r.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode: %v", err)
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

func TestOllamaTextAndUsage(t *testing.T) {
	srv := ollamaServer(t, `{"message":{"role":"assistant","content":"yo"},"prompt_eval_count":3,"eval_count":5}`, 0,
		func(t *testing.T, r *http.Request, body map[string]any) {
			if body["stream"] != true {
				t.Errorf("stream should be true with a text callback")
			}
			if body["model"] != "llama3.1" {
				t.Errorf("model = %v", body["model"])
			}
		})
	defer srv.Close()

	p := NewOllama(srv.URL)
	var streamed string
	resp, err := p.Complete(context.Background(), Request{
		Model:    "llama3.1",
		Messages: []Message{{Role: "user", Content: "hi"}},
	}, func(d string) { streamed += d })
	if err != nil {
		t.Fatal(err)
	}
	if resp.Message.Content != "yo" || streamed != "yo" {
		t.Fatalf("content=%q streamed=%q", resp.Message.Content, streamed)
	}
	if in, ok := resp.Usage.KnownInput(); !ok || in != 3 {
		t.Fatalf("usage input = %+v", resp.Usage)
	}
	if out, ok := resp.Usage.KnownOutput(); !ok || out != 5 {
		t.Fatalf("usage = %+v", resp.Usage)
	}
	if p.Name() != "ollama" {
		t.Fatalf("name = %q", p.Name())
	}
}

func TestOllamaToolCallsAndStringArgs(t *testing.T) {
	// Second tool's arguments arrive as a JSON-encoded string (some models do this).
	srv := ollamaServer(t, `{"message":{"role":"assistant","content":"","tool_calls":[
		{"function":{"name":"read","arguments":{"path":"a.txt"}}},
		{"function":{"name":"shell","arguments":"{\"command\":\"ls\"}"}}
	]}}`, 0, nil)
	defer srv.Close()

	resp, err := NewOllama(srv.URL).Complete(context.Background(), Request{Model: "m"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Message.ToolCalls) != 2 {
		t.Fatalf("toolcalls = %+v", resp.Message.ToolCalls)
	}
	if string(resp.Message.ToolCalls[1].Arguments) != `{"command":"ls"}` {
		t.Fatalf("string args not unwrapped: %s", resp.Message.ToolCalls[1].Arguments)
	}
}

func TestOllamaSendsImages(t *testing.T) {
	srv := ollamaServer(t, `{"message":{"role":"assistant","content":"seen"}}`, 0,
		func(t *testing.T, r *http.Request, body map[string]any) {
			messages, _ := body["messages"].([]any)
			if len(messages) != 1 {
				t.Fatalf("messages = %v", body["messages"])
			}
			msg, _ := messages[0].(map[string]any)
			images, _ := msg["images"].([]any)
			if len(images) != 1 || images[0] != "AQID" {
				t.Fatalf("images = %v", msg["images"])
			}
		})
	defer srv.Close()

	resp, err := NewOllama(srv.URL).Complete(context.Background(), Request{
		Model: "m",
		Messages: []Message{{
			Role: "user", Content: "describe", Images: []Image{{MediaType: "image/png", Data: []byte{1, 2, 3}}},
		}},
	}, nil)
	if err != nil || resp.Message.Content != "seen" {
		t.Fatalf("resp = %+v, %v", resp, err)
	}
}

func TestOllamaErrors(t *testing.T) {
	srv := ollamaServer(t, `{"error":"model not found"}`, 0, nil)
	defer srv.Close()
	if _, err := NewOllama(srv.URL).Complete(context.Background(), Request{Model: "m"}, nil); err == nil {
		t.Fatal("want error field surfaced")
	}

	srv2 := ollamaServer(t, `nope`, 500, nil)
	defer srv2.Close()
	if _, err := NewOllama(srv2.URL).Complete(context.Background(), Request{Model: "m"}, nil); err == nil {
		t.Fatal("want error for 500")
	}

	if NewOllama("").baseURL != DefaultOllamaBaseURL {
		t.Fatal("default baseURL not applied")
	}
}
