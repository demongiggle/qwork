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

func TestOllamaSVGStream(t *testing.T) {
	const start = "<svg xmlns=\"http://www.w3.org/2000/svg\"><rect/>"
	const end = "<circle/></svg>"
	var emitted strings.Builder
	var partial string
	stream := ollamaSVGStream{text: func(d string) { emitted.WriteString(d) }, observe: func(id, name, args string) {
		if id == "" || name != "generate_svg" {
			t.Fatal(id, name)
		}
		partial = args
	}}
	chunks := []string{"\n``", "`qwork", "-svg test.svg\n", start, end, "\n```"}
	for _, chunk := range chunks[:4] {
		stream.write(chunk)
	}
	if !strings.Contains(partial, "rect") || strings.Contains(partial, "circle") || emitted.Len() != 0 {
		t.Fatal(partial, emitted.String())
	}
	for _, chunk := range chunks[4:] {
		stream.write(chunk)
	}
	msg := Message{Content: strings.Join(chunks, "")}
	stream.finish(&msg)
	if len(msg.ToolCalls) != 1 || msg.Content != "" || emitted.Len() != 0 {
		t.Fatal(msg)
	}
	var args map[string]string
	if json.Unmarshal(msg.ToolCalls[0].Arguments, &args) != nil || args["svg"] != start+end || args["filename"] != "test.svg" {
		t.Fatal(args)
	}
	for _, content := range []string{"```svg\n<svg/>\n```", "hello", "``", ollamaSVGMarker + " test.svg\n<svg/>"} {
		emitted.Reset()
		s := ollamaSVGStream{text: stream.text, observe: stream.observe}
		for _, r := range content {
			s.write(string(r))
		}
		m := Message{Content: content}
		s.finish(&m)
		if len(m.ToolCalls) != 0 || emitted.String() != content {
			t.Fatal(content, emitted.String())
		}
	}
}

func TestOllamaSVGWebRequest(t *testing.T) {
	const content = ollamaSVGMarker + " diagram.svg\n<svg><rect/></svg>\n```"
	data, _ := json.Marshal(map[string]any{"message": map[string]string{"content": content}, "done": true})
	srv := ollamaServer(t, string(data), 200, func(t *testing.T, r *http.Request, body map[string]any) {
		messages := body["messages"].([]any)
		system := messages[0].(map[string]any)["content"].(string)
		if !strings.Contains(system, ollamaSVGMarker) || body["tools"] != nil {
			t.Errorf("unexpected SVG request: %v", body)
		}
	})
	defer srv.Close()
	var observed bool
	req := Request{Model: "test", Messages: []Message{{Role: "system", Content: "test"}}, Tools: []Tool{{Name: "generate_svg"}}, OnToolArguments: func(id, name, args string) { observed = strings.Contains(args, "rect") }}
	resp, err := NewOllama(srv.URL).Complete(context.Background(), req, func(delta string) { t.Errorf("leaked markup %q", delta) })
	if err != nil || !observed || len(resp.Message.ToolCalls) != 1 || resp.Message.ToolCalls[0].Name != "generate_svg" {
		t.Fatalf("result %+v, err %v", resp, err)
	}
}
