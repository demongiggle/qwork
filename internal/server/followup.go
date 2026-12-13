package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/DemonGiggle/qwork/internal/sessions"
	"io"
	"net/http"
	"slices"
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
	BranchID string `json:"branch_id"`
	ParentID string `json:"parent_id"`
	Index    int    `json:"index"`
	Revision int    `json:"revision"`
	Prompt   string `json:"prompt"`
}

// Walk up to the main reply, then replay only the selected prefix of
// each ancestor. Later answers and sibling branches never enter context.
func branchHistory(messages []llm.Message, all []sessions.Branch, in followUpRequest) (sessions.Branch, []llm.Message, error) {
	byID := make(map[string]sessions.Branch, len(all))
	for _, b := range all {
		byID[b.ID] = b
	}
	branch := sessions.Branch{ParentID: in.ParentID, Index: in.Index}
	if in.BranchID != "" {
		var ok bool
		branch, ok = byID[in.BranchID]
		if !ok || len(branch.Turns) != in.Revision {
			return branch, nil, sessions.ErrBranchChanged
		}
	}
	invalid := errors.New("select a completed assistant reply")
	parts := [][]sessions.BranchTurn{branch.Turns}
	cursor := branch
	for cursor.ParentID != "" {
		parent, ok := byID[cursor.ParentID]
		i := cursor.Index
		if !ok || i < 0 || i >= len(parent.Turns) || parent.Turns[i].Answer == "" || len(parts) > len(all) {
			return branch, nil, invalid
		}
		parts = append(parts, parent.Turns[:i+1])
		cursor = parent
	}
	if cursor.Index < 0 || cursor.Index >= len(messages) {
		return branch, nil, invalid
	}
	anchor := messages[cursor.Index]
	if anchor.Role != "assistant" || len(anchor.ToolCalls) > 0 || strings.TrimSpace(anchor.Content) == "" {
		return branch, nil, invalid
	}
	var history []llm.Message
	for _, m := range messages[:cursor.Index+1] {
		if (m.Role == "user" || m.Role == "assistant") && len(m.ToolCalls) == 0 && m.Content != "" {
			history = append(history, llm.Message{Role: m.Role, Content: m.Content})
		}
	}
	slices.Reverse(parts)
	for _, turns := range parts {
		for _, turn := range turns {
			if turn.Answer != "" {
				history = append(history, llm.Message{Role: "user", Content: turn.Question}, llm.Message{Role: "assistant", Content: turn.Answer})
			}
		}
	}
	return branch, history, nil
}

func (s *Server) handleFollowUp(w http.ResponseWriter, r *http.Request, id string) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET, POST")
		writeErr(w, 405, errors.New("method not allowed"))
		return
	}
	all, err := s.store.Branches(id)
	if err != nil {
		writeErr(w, 404, errors.New("could not load follow-ups"))
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, 200, all)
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
	branch, history, err := branchHistory(sess.Messages, all, in)
	if err != nil {
		if errors.Is(err, sessions.ErrBranchChanged) {
			writeErr(w, 409, err)
		} else {
			writeErr(w, 400, err)
		}
		return
	}
	branch, err = s.store.BeginBranchTurn(id, branch, in.Prompt)
	if err != nil {
		if errors.Is(err, sessions.ErrBranchChanged) {
			writeErr(w, 409, err)
		} else {
			writeErr(w, 500, errors.New("could not save question"))
		}
		return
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
	send("branch_id", branch.ID)
	answer, err := ag.RunStreaming(r.Context(), in.Prompt, func(delta string) { send("delta", delta) })
	if err != nil || strings.TrimSpace(answer) == "" {
		send("error", fmt.Sprintf("No answer from %s. Please try again.", choice.Provider))
		return
	}
	if err := s.store.FinishBranchTurn(id, branch.ID, len(branch.Turns)-1, answer); err != nil {
		send("error", "Could not save this answer.")
		return
	}
	send("answer", answer)
}
