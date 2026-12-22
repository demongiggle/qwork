package llm

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestNormalizeThinkingLevel(t *testing.T) {
	cases := map[string]string{
		"":        "",
		"  ":      "",
		"off":     "off",
		"OFF":     "off",
		"none":    "off",
		"NONE":    "off",
		"minimal": "minimal",
		"Low":     "low",
		"MEDIUM":  "medium",
		"high":    "high",
		"xhigh":   "xhigh",
	}
	for in, want := range cases {
		got, err := NormalizeThinkingLevel(in)
		if err != nil {
			t.Fatalf("Normalize(%q): %v", in, err)
		}
		if got != want {
			t.Fatalf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
	for _, bad := range []string{"ultra", "max", "0", "low-medium"} {
		if _, err := NormalizeThinkingLevel(bad); err == nil {
			t.Fatalf("Normalize(%q) should fail", bad)
		}
	}
}

func TestOpenAIReasoningEffort(t *testing.T) {
	if _, ok := OpenAIReasoningEffort(""); ok {
		t.Fatal("empty should omit")
	}
	if _, ok := OpenAIReasoningEffort("off"); ok {
		t.Fatal("off should omit")
	}
	for _, lvl := range []string{"minimal", "low", "medium", "high", "xhigh"} {
		effort, ok := OpenAIReasoningEffort(lvl)
		if !ok || effort != lvl {
			t.Fatalf("level %q -> %q,%v", lvl, effort, ok)
		}
	}
}

func TestOllamaThinkValue(t *testing.T) {
	if _, ok := OllamaThinkValue(""); ok {
		t.Fatal("empty should omit")
	}
	if v, ok := OllamaThinkValue("off"); !ok || v != false {
		t.Fatalf("off -> %v,%v want false,true", v, ok)
	}
	if v, ok := OllamaThinkValue("low"); !ok || v != "low" {
		t.Fatalf("low -> %v,%v", v, ok)
	}
	if v, ok := OllamaThinkValue("minimal"); !ok || v != "low" {
		t.Fatalf("minimal -> %v,%v want low", v, ok)
	}
	if v, ok := OllamaThinkValue("medium"); !ok || v != "medium" {
		t.Fatalf("medium -> %v,%v", v, ok)
	}
	if v, ok := OllamaThinkValue("xhigh"); !ok || v != "high" {
		t.Fatalf("xhigh -> %v,%v want high", v, ok)
	}
}

func TestOpenAIThinkingWire(t *testing.T) {
	srv := openAITestServer(t, func(t *testing.T, r *http.Request, body map[string]any) {
		if body["reasoning_effort"] != "low" {
			t.Errorf("reasoning_effort = %v, want low", body["reasoning_effort"])
		}
	}, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`, 0)
	defer srv.Close()

	p := NewOpenAI(srv.URL, "k")
	if err := p.SetThinkingLevel("low"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Complete(context.Background(), Request{Model: "m"}, nil); err != nil {
		t.Fatal(err)
	}
	// Per-request overrides provider default.
	srv2 := openAITestServer(t, func(t *testing.T, r *http.Request, body map[string]any) {
		if body["reasoning_effort"] != "high" {
			t.Errorf("reasoning_effort = %v, want high (request override)", body["reasoning_effort"])
		}
	}, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`, 0)
	defer srv2.Close()
	p2 := NewOpenAI(srv2.URL, "k")
	_ = p2.SetThinkingLevel("low")
	if _, err := p2.Complete(context.Background(), Request{Model: "m", ThinkingLevel: "high"}, nil); err != nil {
		t.Fatal(err)
	}
	// Default omits the field.
	srv3 := openAITestServer(t, func(t *testing.T, r *http.Request, body map[string]any) {
		if _, ok := body["reasoning_effort"]; ok {
			t.Errorf("default should omit reasoning_effort, got %v", body["reasoning_effort"])
		}
	}, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`, 0)
	defer srv3.Close()
	if _, err := NewOpenAI(srv3.URL, "k").Complete(context.Background(), Request{Model: "m"}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestOllamaThinkingWire(t *testing.T) {
	srv := ollamaServer(t, `{"message":{"role":"assistant","content":"yo"}}`, 0,
		func(t *testing.T, r *http.Request, body map[string]any) {
			if body["think"] != "medium" {
				t.Errorf("think = %v, want medium", body["think"])
			}
		})
	defer srv.Close()
	p := NewOllama(srv.URL)
	if err := p.SetThinkingLevel("medium"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Complete(context.Background(), Request{Model: "m"}, nil); err != nil {
		t.Fatal(err)
	}

	srv2 := ollamaServer(t, `{"message":{"role":"assistant","content":"yo"}}`, 0,
		func(t *testing.T, r *http.Request, body map[string]any) {
			if body["think"] != false {
				t.Errorf("think = %v, want false", body["think"])
			}
		})
	defer srv2.Close()
	p2 := NewOllama(srv2.URL)
	_ = p2.SetThinkingLevel("off")
	if _, err := p2.Complete(context.Background(), Request{Model: "m"}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestFactoryWithThinking(t *testing.T) {
	p, _, err := NewProviderWithThinking("openai", "m", "k", "", "high")
	if err != nil {
		t.Fatal(err)
	}
	oc, ok := p.(*OpenAICompatible)
	if !ok || oc.ThinkingLevel() != "high" {
		t.Fatalf("openai thinking = %+v", p)
	}
	p, _, err = NewProviderWithThinking("ollama", "", "", "", "Low")
	if err != nil {
		t.Fatal(err)
	}
	if o, ok := p.(*Ollama); !ok || o.ThinkingLevel() != "low" {
		t.Fatalf("ollama thinking not normalized: %+v", p)
	}
	// Echo validates but ignores.
	if _, _, err := NewProviderWithThinking("echo", "", "", "", "medium"); err != nil {
		t.Fatalf("echo should accept thinking: %v", err)
	}
	if _, _, err := NewProviderWithThinking("openai", "m", "k", "", "ultra"); err == nil {
		t.Fatal("invalid thinking should fail")
	}
	if _, _, err := NewProviderWithThinking("ollama", "m", "", "", "ultra"); err == nil {
		t.Fatal("invalid thinking should fail")
	}
}

func TestOllamaThinkingStatusAndDurations(t *testing.T) {
	for _, thinking := range []string{"", "hidden"} {
		chunks := strings.Repeat(`{"message":{"thinking":"`+thinking+`"},"done":false}`, 2) + `{"message":{"content":"visible"},"done":true,"load_duration":0,"prompt_eval_duration":2000000,"eval_duration":3000000000}`
		var events string
		resp, _, err := readOllamaResponse(strings.NewReader(chunks), func(s string) { events += s }, false, func() { events += "status " })
		if err != nil {
			t.Fatal(err)
		}
		want := "visible"
		if thinking != "" {
			want = "status visible"
		}
		if events != want || resp.Message.Content != "visible" {
			t.Fatalf("unexpected stream %q", events)
		}
		if got := resp.Timings.String(); got != " load=0s prompt_eval=2ms generation=3s" {
			t.Fatal(got)
		}
	}
}
