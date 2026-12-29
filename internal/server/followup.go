package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/DemonGiggle/qwork/internal/agent"
	"github.com/DemonGiggle/qwork/internal/llm"
	"github.com/DemonGiggle/qwork/internal/qlog"
	"github.com/DemonGiggle/qwork/internal/sessions"
	"github.com/DemonGiggle/qwork/internal/tools"
)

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
		if m.Role == "system" {
			continue
		}
		history = append(history, m)
	}
	slices.Reverse(parts)
	for _, turns := range parts {
		for _, turn := range turns {
			if turn.Answer == "" {
				continue
			}
			if len(turn.Messages) > 0 {
				for _, m := range turn.Messages {
					if m.Role != "system" {
						history = append(history, m)
					}
				}
			} else {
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
		c, e := s.vault.Read()
		if e != nil {
			writeErr(w, 500, e)
			return
		}
		base := baseline(c, id)
		for i, b := range all {
			for j, t := range b.Turns {
				if t.Answer != "" && t.Snapshot == "" {
					all[i].Turns[j].Snapshot = base
				}
			}
		}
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
	if !s.beginFollowUp(id) {
		writeErr(w, 409, errors.New("session is being deleted"))
		return
	}
	defer s.endFollowUp(id)
	lease, err := s.vault.Lease("session/"+id, false, true)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	defer lease.Close()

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
	meta, err := s.vault.Lease("metadata/"+id, true)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	var run *os.File
	if branch.ID != "" {
		run, err = s.vault.Lease("run/"+id+"/"+branch.ID, false)
		if err != nil {
			meta.Close()
			writeErr(w, 409, err)
			return
		}
		defer run.Close()
	}
	branch, err = s.store.BeginBranchTurn(id, branch, in.Prompt)
	scope := id + "/" + branch.ID
	if err == nil && run == nil {
		run, err = s.vault.Lease("run/"+scope, false)
		if err == nil {
			defer run.Close()
		}
	}
	meta.Close()
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	sessionTools, err := s.branchTools(sess, branch, all)
	if err != nil {
		writeErr(w, 500, errors.New("could not prepare session tools"))
		return
	}
	choice, client, secrets := s.settings.capture()
	s.applyImageChoice(sessionTools, choice.Image)
	sessionTools.BindImageHistory(history)

	release, err := s.prepareTurn(scope, sessionTools)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	defer release()
	if _, err := s.vault.Capture(scope, sessionTools.WorkspaceDir(), "prompt"); err != nil {
		writeErr(w, 500, err)
		return
	}
	ag := agent.New(client, choice.Model, sessionTools, nil, s.cfg.Agent.MaxSteps, webSystem)
	ag.SetHistory(history)
	baseLen := len(ag.Messages())
	ag.SetThinkingLevel(choice.ThinkingLevel)
	ag.SetSensitiveValues(secrets)
	ag.SetLogger(s.log)

	start := time.Now()
	s.log.Chatf("followup start session=%s branch=%s prompt=%q history=%d provider=%s model=%s thinking=%q",
		id, branch.ID, qlog.Preview(in.Prompt, 120), len(history), choice.Provider, choice.Model, choice.ThinkingLevel)

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	enc := json.NewEncoder(w)
	var writeMu sync.Mutex
	sendObj := func(v any) bool {
		writeMu.Lock()
		defer writeMu.Unlock()
		if err := enc.Encode(v); err != nil {
			return false
		}
		_ = http.NewResponseController(w).Flush()
		return true
	}
	send := func(key, value string) {
		sendObj(map[string]string{key: value})
	}
	unregister := s.registerSteering(w, id, ag, func(prompt string) { send("steer", prompt) })
	defer unregister()
	send("branch_id", branch.ID)

	imageModel := sessionTools.ImageModel()
	sessionTools.OnWebProgress = func(p tools.WebProgress) { sendObj(map[string]any{"web_progress": p}) }
	ag.SetToolArgumentsObserver(svgPreviews(sessionTools, func(frame map[string]string) { sendObj(map[string]any{"svg_preview": frame}) }))
	ag.SetThinkingObserver(func() { sendObj(map[string]bool{"thinking": true}) })
	ag.SetToolObserver(
		func(tc llm.ToolCall) {
			sendObj(map[string]any{"tool_start": map[string]any{
				"name":        tc.Name,
				"id":          tc.ID,
				"args":        string(tc.Arguments),
				"image_model": imageModel,
			}})
		},
		func(tc llm.ToolCall, res llm.ToolResult) {
			sendObj(map[string]any{"tool_end": map[string]any{
				"name":    tc.Name,
				"id":      tc.ID,
				"ok":      !res.IsError,
				"content": res.Content, "snapshot": res.Snapshot, "web_preview": res.WebPreview,
			}})
		},
	)
	ag.SetToolApprover(func(ctx context.Context, tc llm.ToolCall) bool {
		return s.waitToolApproval(ctx, id, id+"/"+branch.ID, tc, localUIRequest(r), sessionTools.ImagePreviews(), func(event string, payload any) bool {
			return sendObj(map[string]any{event: payload})
		})
	})

	answer, err := ag.RunStreaming(r.Context(), in.Prompt, func(delta string) {
		if r.Context().Err() != nil {
			return
		}
		send("delta", delta)
	})
	kind := "reply"
	if err != nil || strings.TrimSpace(answer) == "" {
		kind = "interrupted"
	}
	snap, captureErr := s.vault.Capture(scope, sessionTools.WorkspaceDir(), kind)
	if captureErr != nil {
		send("error", captureErr.Error())
		return
	}
	metadata, lockErr := s.vault.Lease("metadata/"+id, true)
	if lockErr != nil {
		send("error", lockErr.Error())
		return
	}
	defer metadata.Close()
	turnIdx := len(branch.Turns) - 1
	turnMsgs := ag.Messages()[baseLen:]
	if err != nil {
		_ = s.store.FinishBranchTurn(id, branch.ID, turnIdx, "", turnMsgs, snap.ID)
		if r.Context().Err() != nil || isCancelErr(err) {
			s.log.Chatf("followup cancelled session=%s branch=%s took=%s err=%v", id, branch.ID, time.Since(start).Round(time.Millisecond), err)
			return
		}
		s.log.Chatf("followup error session=%s branch=%s took=%s err=%v", id, branch.ID, time.Since(start).Round(time.Millisecond), err)
		send("error", err.Error())
		return
	}
	if strings.TrimSpace(answer) == "" {
		_ = s.store.FinishBranchTurn(id, branch.ID, turnIdx, "", turnMsgs, snap.ID)
		send("error", fmt.Sprintf("No answer from %s. Please try again.", choice.Provider))
		return
	}
	if err := s.store.FinishBranchTurn(id, branch.ID, turnIdx, answer, turnMsgs, snap.ID); err != nil {
		send("error", "Could not save this answer.")
		return
	}
	s.log.Chatf("followup done session=%s branch=%s answer=%dchars msgs=%d took=%s",
		id, branch.ID, len(answer), len(turnMsgs), time.Since(start).Round(time.Millisecond))
	send("snapshot", snap.ID)
	send("answer", answer)
}
