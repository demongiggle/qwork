package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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
	ModelChoice *selection `json:"model_choice,omitempty"`
	BranchID    string     `json:"branch_id"`
	ParentID    string     `json:"parent_id"`
	Kind        string     `json:"kind"`
	Index       int        `json:"index"`
	Revision    int        `json:"revision"`
	Prompt      string     `json:"prompt"`
	Selection   string     `json:"selection,omitempty"`
}

func branchTurnAttachments(turn sessions.BranchTurn) []string {
	for _, m := range turn.Messages {
		if m.Role == "user" && !m.Internal {
			return slices.Clone(m.Attachments)
		}
	}
	return nil
}

// Walk up to the main conversation, then replay only the selected prefix of
// each ancestor. Later answers and sibling branches never enter context.
// Follow-up branches include their anchor reply/turn; edit branches exclude
// the replaced user prompt/turn while returning its original attachments.
func branchHistory(messages []llm.Message, all []sessions.Branch, in followUpRequest) (sessions.Branch, []llm.Message, []string, *llm.Compaction, error) {
	if in.Kind != sessions.BranchKindFollowUp && in.Kind != sessions.BranchKindEdit {
		return sessions.Branch{}, nil, nil, nil, errors.New("unsupported branch kind")
	}
	byID := make(map[string]sessions.Branch, len(all))
	for _, b := range all {
		byID[b.ID] = b
	}
	branch := sessions.Branch{ParentID: in.ParentID, Kind: in.Kind, Index: in.Index}
	if in.BranchID != "" {
		var ok bool
		branch, ok = byID[in.BranchID]
		if !ok || len(branch.Turns) != in.Revision {
			return branch, nil, nil, nil, sessions.ErrBranchChanged
		}
		if in.Kind != "" && in.Kind != branch.Kind {
			return branch, nil, nil, nil, errors.New("branch kind mismatch")
		}
	} else if branch.Kind == sessions.BranchKindFollowUp {
		branch.Selection = strings.TrimSpace(in.Selection)
	} else if branch.Kind == sessions.BranchKindEdit && branch.ParentID != "" && branch.Index == 0 {
		if parent, ok := byID[branch.ParentID]; ok {
			branch.Selection = parent.Selection
		}
	}
	invalid := errors.New("select a completed assistant reply")
	if branch.Kind == sessions.BranchKindEdit {
		invalid = errors.New("select a user prompt to edit")
	}
	var origAttachments []string
	var parentCompaction *llm.Compaction
	if in.BranchID == "" && branch.ParentID != "" {
		if parent, ok := byID[branch.ParentID]; ok {
			parentCompaction = parent.Compaction
		}
	}
	parts := [][]sessions.BranchTurn{branch.Turns}
	cursor := branch
	for cursor.ParentID != "" {
		parent, ok := byID[cursor.ParentID]
		i := cursor.Index
		if !ok || i < 0 || i >= len(parent.Turns) || len(parts) > len(all) {
			return branch, nil, nil, nil, invalid
		}
		if cursor.Kind == sessions.BranchKindEdit {
			if in.BranchID == "" && len(parts) == 1 {
				origAttachments = branchTurnAttachments(parent.Turns[i])
			}
			parts = append(parts, parent.Turns[:i])
		} else {
			if parent.Turns[i].Answer == "" {
				return branch, nil, nil, nil, invalid
			}
			parts = append(parts, parent.Turns[:i+1])
		}
		cursor = parent
	}
	if cursor.Index < 0 || cursor.Index >= len(messages) {
		return branch, nil, nil, nil, invalid
	}
	var mainPrefix []llm.Message
	if cursor.Kind == sessions.BranchKindEdit {
		anchor := messages[cursor.Index]
		if anchor.Role != "user" || anchor.Internal {
			return branch, nil, nil, nil, errors.New("select a user prompt to edit")
		}
		if in.BranchID == "" && branch.ParentID == "" {
			origAttachments = slices.Clone(anchor.Attachments)
		}
		mainPrefix = messages[:cursor.Index]
	} else {
		anchor := messages[cursor.Index]
		if anchor.Role != "assistant" || len(anchor.ToolCalls) > 0 || strings.TrimSpace(anchor.Content) == "" {
			return branch, nil, nil, nil, invalid
		}
		mainPrefix = messages[:cursor.Index+1]
	}
	var history []llm.Message
	for _, m := range mainPrefix {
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
	return branch, history, origAttachments, parentCompaction, nil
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
	multipart := strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data")
	if !multipart {
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPromptBytes))
		if err != nil {
			writeErr(w, 413, errors.New("follow-up too large"))
			return
		}
		if json.Unmarshal(data, &in) != nil {
			writeErr(w, 400, errors.New("enter a question"))
			return
		}
		if strings.TrimSpace(in.Prompt) == "" && !(in.Kind == sessions.BranchKindEdit && in.BranchID == "") {
			writeErr(w, 400, errors.New("enter a question"))
			return
		}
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
	fail := func(err error) {
		code := http.StatusBadRequest
		var se *statusError
		var limit *http.MaxBytesError
		switch {
		case errors.As(err, &se):
			code = se.code
		case errors.As(err, &limit):
			code = http.StatusRequestEntityTooLarge
		}
		writeErr(w, code, err)
	}
	// prepare resolves the branch, persists the question, and forks its
	// workspace. It runs only after the whole request parses: multipart
	// uploads stage their files first, so a rejected file creates no turn.
	var branch sessions.Branch
	var history []llm.Message
	var origAttachments []string
	var sessionTools *tools.Registry
	var run *os.File
	defer func() {
		if run != nil {
			run.Close()
		}
	}()
	prepared := false
	prepare := func(prompt string, uploadedFiles int) error {
		if prepared {
			return nil
		}
		prepared = true
		b, h, inheritedAttachments, parentCompaction, e := branchHistory(sess.Messages, all, in)
		if e != nil {
			code := http.StatusBadRequest
			if errors.Is(e, sessions.ErrBranchChanged) {
				code = http.StatusConflict
			}
			return &statusError{code, e}
		}
		if in.BranchID == "" && b.Kind == sessions.BranchKindEdit {
			if uploadedFiles > 0 {
				return &statusError{http.StatusBadRequest, errors.New("prompt edits keep existing attachments")}
			}
			if strings.TrimSpace(prompt) == "" && len(inheritedAttachments) == 0 {
				return &statusError{http.StatusBadRequest, errors.New("enter a prompt")}
			}
		}
		if in.BranchID == "" {
			if b.ParentID == "" {
				parentCompaction = sess.Compaction
			}
			b.Compaction = agent.CompactionForPrefix(parentCompaction, len(h))
		}
		branch, history, origAttachments = b, h, inheritedAttachments
		meta, e := s.vault.Lease("metadata/"+id, true)
		if e != nil {
			return &statusError{http.StatusInternalServerError, e}
		}
		if branch.ID != "" {
			run, e = s.vault.Lease("run/"+id+"/"+branch.ID, false)
			if e != nil {
				meta.Close()
				return &statusError{http.StatusConflict, e}
			}
		}
		if branch.ID == "" {
			e = s.settings.initializeChat(r.Context(), chatScope(id, branch.ParentID), in.ModelChoice, func() (string, error) {
				var err error
				branch, err = s.store.BeginBranchTurn(id, branch, prompt)
				if err != nil {
					return "", &statusError{409, err}
				}
				return chatScope(id, branch.ID), nil
			})
			if e != nil {
				meta.Close()
				return e
			}
		} else {
			branch, e = s.store.BeginBranchTurn(id, branch, prompt)
		}
		scope := id + "/" + branch.ID
		if e == nil && run == nil {
			run, e = s.vault.Lease("run/"+scope, false)
		}
		meta.Close()
		if e != nil {
			return &statusError{http.StatusConflict, e}
		}
		sessionTools, e = s.branchTools(sess, branch, all)
		if e != nil {
			return &statusError{http.StatusInternalServerError, errors.New("could not prepare session tools")}
		}
		return nil
	}
	msg := llm.Message{Role: "user", Content: in.Prompt}
	cleanup := func(bool) {}
	if multipart {
		// Stage uploads beside the branch workspaces. The batch moves
		// into the forked workspace (same filesystem) only after the
		// whole post parses, so a rejected file creates no branch turn.
		if e := os.MkdirAll(s.branchRoot(id), 0o700); e != nil {
			writeErr(w, 500, e)
			return
		}
		stagingDir, e := os.MkdirTemp(s.branchRoot(id), ".staging-*")
		if e != nil {
			writeErr(w, 500, e)
			return
		}
		defer os.RemoveAll(stagingDir)
		promptText := ""
		var upErr error
		var stagedCleanup func(bool)
		msg, stagedCleanup, upErr = s.readUserMessage(w, r, func() (*os.Root, error) {
			return os.OpenRoot(stagingDir)
		}, func(name, value string) error {
			switch name {
			case "prompt":
				promptText = value
			case "branch_id":
				in.BranchID = value
			case "parent_id":
				in.ParentID = value
			case "kind":
				in.Kind = value
			case "model_choice":
				if err := json.Unmarshal([]byte(value), &in.ModelChoice); err != nil {
					return err
				}
			case "selection":
				in.Selection = value
			case "index":
				n, e := strconv.Atoi(value)
				if e != nil {
					return e
				}
				in.Index = n
			case "revision":
				n, e := strconv.Atoi(value)
				if e != nil {
					return e
				}
				in.Revision = n
			default:
				return fmt.Errorf("unknown field %q", name)
			}
			return nil
		})
		if upErr != nil {
			fail(upErr)
			return
		}
		stagedCleanup(true)
		if e := prepare(promptText, len(msg.Attachments)); e != nil {
			fail(e)
			return
		}
		if len(msg.Attachments) > 0 {
			batch := strings.Split(msg.Attachments[0], "/")[1]
			uploadsDir := filepath.Join(sessionTools.WorkspaceDir(), "uploads")
			if e := os.MkdirAll(uploadsDir, 0o700); e != nil {
				writeErr(w, 500, e)
				return
			}
			if e := os.Rename(filepath.Join(stagingDir, "uploads", batch), filepath.Join(uploadsDir, batch)); e != nil {
				writeErr(w, 500, e)
				return
			}
			moved := filepath.Join(uploadsDir, batch)
			cleanup = func(saved bool) {
				if !saved {
					_ = os.RemoveAll(moved)
				}
			}
		}
	} else if e := prepare(in.Prompt, 0); e != nil {
		fail(e)
		return
	}
	if len(origAttachments) > 0 && len(msg.Attachments) == 0 {
		msg.Attachments = slices.Clone(origAttachments)
	}
	if in.BranchID == "" && branch.Selection != "" {
		msg.Selection = branch.Selection
	}
	cacheID := sess.CacheSessionID
	if !llm.IsValidCacheSessionID(cacheID) {
		lk := s.lockFor(id)
		lk.Lock()
		if fresh, err := s.store.Get(id); err == nil {
			s.ensureSessionCacheID(fresh)
			cacheID = fresh.CacheSessionID
			_ = s.store.Save(fresh)
		}
		lk.Unlock()
	}
	scope := id + "/" + branch.ID
	choice, client, secrets := s.settings.capture(scope)
	s.applyImageChoice(sessionTools, choice.Image)
	sessionTools.BindImageHistory(history)
	sessionTools.BindImageReferences(msg.Attachments)

	release, err := s.prepareTurn(scope, sessionTools)
	if err != nil {
		cleanup(false)
		writeErr(w, 500, err)
		return
	}
	defer release()
	snap, err := s.vault.Capture(scope, sessionTools.WorkspaceDir(), "prompt")
	if err != nil {
		cleanup(false)
		writeErr(w, 500, err)
		return
	}
	msg.Snapshot = snap.ID
	cleanup(true)
	ag := agent.New(client, choice.Model, sessionTools, nil, s.cfg.Agent.MaxSteps, webSystem)
	ag.SetHistory(history)
	ag.SetCompaction(branch.Compaction)
	ag.SetCacheSessionID(cacheID)
	if limit, ok := s.settings.cachedContextWindow(choice.Provider, choice.Model); ok && limit > 0 {
		ag.SetAutoCompact(limit, s.cfg.Agent.AutoCompactRemaining)
	}
	baseLen := len(ag.Messages())
	ag.SetThinkingLevel(choice.ThinkingLevel)
	ag.SetSensitiveValues(secrets)
	ag.SetLogger(s.log)

	start := time.Now()
	if len(msg.Attachments) > 0 {
		s.log.Chatf("followup start session=%s branch=%s prompt=%q attachments=%d paths=%q history=%d provider=%s model=%s thinking=%q",
			id, branch.ID, qlog.Preview(msg.Content, 120), len(msg.Attachments), strings.Join(msg.Attachments, ","), len(history), choice.Provider, choice.Model, choice.ThinkingLevel)
	} else {
		s.log.Chatf("followup start session=%s branch=%s prompt=%q history=%d provider=%s model=%s thinking=%q",
			id, branch.ID, qlog.Preview(msg.Content, 120), len(history), choice.Provider, choice.Model, choice.ThinkingLevel)
	}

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
	sendObj(map[string]any{"branch_id": branch.ID, "kind": branch.Kind, "attachments": msg.Attachments, "snapshot": snap.ID})

	imageModel := sessionTools.ImageModel()
	sessionTools.OnWebProgress = func(p tools.WebProgress) { sendObj(map[string]any{"web_progress": p}) }
	ag.SetToolArgumentsObserver(svgPreviews(sessionTools, func(frame map[string]string) { sendObj(map[string]any{"svg_preview": frame}) }))
	ag.SetThinkingObserver(func() { sendObj(map[string]bool{"thinking": true}) })
	ag.SetStepObserver(func(msgs []llm.Message) {
		if r.Context().Err() != nil {
			return
		}
		if st, ok := s.stepContextStatus(choice.Provider, choice.Model, withoutLeadingSystem(msgs), ag.Compaction(), sessionTools.EnabledSchemas()); ok {
			sendObj(map[string]any{"context": st})
		}
	})
	ag.SetCompactionObserver(func(ev agent.CompactionEvent) {
		if r.Context().Err() != nil {
			return
		}
		limit, _ := s.settings.cachedContextWindow(choice.Provider, choice.Model)
		sendObj(map[string]any{"compacted": map[string]any{
			"mode":         ev.Mode,
			"saved_tokens": ev.SavedTokens,
			"context":      buildContextStatus(choice.Provider, choice.Model, limit, ev.AfterTokens),
		}})
	})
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

	answer, err := ag.RunMessage(r.Context(), msg, func(delta string) {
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
	if cp := ag.Compaction(); cp != nil {
		_ = s.store.SetBranchCompaction(id, branch.ID, cp)
	}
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
	var turnUsage []*llm.Usage
	for _, m := range turnMsgs {
		if m.Role == "assistant" {
			turnUsage = append(turnUsage, m.Usage)
		}
	}
	send("snapshot", snap.ID)
	if len(turnUsage) > 0 {
		sendObj(map[string]any{"usage": turnUsage})
	}
	send("answer", answer)
}
