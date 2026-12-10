// Package llm — echo provider used so `qwork` compiles and runs
// without an API key. It answers the first turn directly, and echoes
// tool results back as the final answer. Replace with a real
// OpenAI/Anthropic/Ollama adapter ported from qcode/internal/llm.
package llm

import (
	"context"
	"fmt"
	"strings"
)

// EchoProvider is a no-network stub: no tool calls, just a final message.
// Useful for `go build` smoke tests and tool-loop unit tests.
type EchoProvider struct{}

func (EchoProvider) Name() string { return "echo" }

func (EchoProvider) Complete(_ context.Context, req Request, onText StreamCallback) (Response, error) {
	last := ""
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" {
			last = req.Messages[i].Content
			break
		}
	}
	// If the last turn already contains tool results, summarize them.
	for i := len(req.Messages) - 1; i >= 0; i-- {
		m := req.Messages[i]
		if m.Role == "tool" {
			text := fmt.Sprintf("ok, got tool result (%d chars). echo of %q", len(m.Content), last)
			if onText != nil {
				onText(text)
			}
			return Response{Message: Message{Role: "assistant", Content: text}}, nil
		}
	}
	text := "echo: " + strings.TrimSpace(last)
	if text == "echo: " {
		text = "echo: (empty prompt) — qwork core loop ready"
	}
	if onText != nil {
		onText(text)
	}
	return Response{Message: Message{Role: "assistant", Content: text}}, nil
}
