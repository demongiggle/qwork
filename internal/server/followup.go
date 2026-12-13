package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/DemonGiggle/qwork/internal/agent"
	"github.com/DemonGiggle/qwork/internal/llm"
)

// Follow-ups answer questions without side effects in the parent workspace.
type noFollowUpTools struct{}

func (noFollowUpTools) Schemas() []llm.Tool        { return nil }
func (noFollowUpTools) EnabledSchemas() []llm.Tool { return nil }
func (noFollowUpTools) ExecuteDetailed(context.Context, llm.ToolCall) (llm.ToolResult, error) {
	return llm.ToolResult{}, errors.New("tools are unavailable in follow-ups")
}

type followUpRequest struct {
	Index  int    `json:"index"`
	Prompt string `json:"prompt"`
	Turns  []struct {
		Question string `json:"question"`
		Answer   string `json:"answer"`
	} `json:"turns"`
}

// The client holds only its own tab's turns. Resolve the original branch
// point from the stored transcript, without saving or touching the session.
func (s *Server) handleFollowUp(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeErr(w, 405, errors.New("POST required"))
		return
	}
	var in followUpRequest
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPromptBytes))
	if err != nil {
		writeErr(w, 413, errors.New("follow-up too large"))
		return
	}
	if json.Unmarshal(data, &in) != nil || strings.TrimSpace(in.Prompt) == "" {
		writeErr(w, 400, errors.New("enter a question"))
		return
	}
	sess, err := s.store.Get(id)
	if err != nil {
		writeErr(w, 404, errors.New("original chat unavailable"))
		return
	}
	if in.Index < 0 || in.Index >= len(sess.Messages) {
		writeErr(w, 400, errors.New("unknown reply"))
		return
	}
	anchor := sess.Messages[in.Index]
	if anchor.Role != "assistant" || len(anchor.ToolCalls) > 0 || strings.TrimSpace(anchor.Content) == "" {
		writeErr(w, 400, errors.New("select a completed assistant reply"))
		return
	}
	var history []llm.Message
	for _, m := range sess.Messages[:in.Index+1] {
		if (m.Role == "user" || m.Role == "assistant") && len(m.ToolCalls) == 0 && m.Content != "" {
			history = append(history, llm.Message{Role: m.Role, Content: m.Content})
		}
	}
	for _, turn := range in.Turns {
		history = append(history, llm.Message{Role: "user", Content: turn.Question}, llm.Message{Role: "assistant", Content: turn.Answer})
	}
	choice := s.settings.snapshot()
	ag := agent.New(s.settings.entry(choice.Provider).client, choice.Model, noFollowUpTools{}, nil, 1, "Answer the follow-up using the preceding conversation. You have text context only and cannot run tools or change files.")
	ag.SetHistory(history)
	ag.SetThinkingLevel(choice.ThinkingLevel)
	ag.SetSensitiveValues(s.cfg.ProviderSecrets())
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	enc := json.NewEncoder(w)
	send := func(key, value string) {
		if err := enc.Encode(map[string]string{key: value}); err == nil {
			http.NewResponseController(w).Flush()
		}
	}
	answer, err := ag.RunStreaming(r.Context(), in.Prompt, func(delta string) { send("delta", delta) })
	if err != nil || strings.TrimSpace(answer) == "" {
		send("error", fmt.Sprintf("No answer from %s. Please try again.", choice.Provider))
		return
	}
	send("answer", answer)
}
