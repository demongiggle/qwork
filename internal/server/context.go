package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/DemonGiggle/qwork/internal/llm"
	"github.com/DemonGiggle/qwork/internal/sessions"
)

// contextStatus reports remaining context-window availability for the active
// provider/model and conversation (main chat or follow-up branch).
type contextStatus struct {
	Known            bool   `json:"known"`
	RemainingPercent int    `json:"remaining_percent"`
	UsedTokens       int    `json:"used_tokens"`
	ContextWindow    int    `json:"context_window"`
	Estimated        bool   `json:"estimated"`
	Provider         string `json:"provider"`
	Model            string `json:"model"`
}

func estimateTokens(value any) int {
	data, _ := json.Marshal(value)
	return (len(data) + 3) / 4
}

// estimateUsedTokens mirrors qcode's context accounting: use the latest
// completion's reported InputTokens + OutputTokens when available (cached input
// is already inside InputTokens and never double-counted) plus a local estimate
// for any messages appended afterward. Before the first measured completion (or
// when a provider omits usage), estimate the full system prompt + tools + history.
func estimateUsedTokens(history []llm.Message, systemPrompt string, schemas []llm.Tool) int {
	for i := len(history) - 1; i >= 0; i-- {
		m := history[i]
		if m.Role != "assistant" || m.Usage == nil {
			continue
		}
		if _, ok := m.Usage.KnownInput(); !ok {
			continue
		}
		used := m.Usage.Total()
		if i+1 < len(history) {
			used += estimateMessagesTokens(history[i+1:])
		}
		return used
	}
	total := 0
	if systemPrompt != "" {
		total += estimateTokens(llm.Message{Role: "system", Content: systemPrompt})
	}
	if len(schemas) > 0 {
		total += estimateTokens(schemas)
	}
	if len(history) > 0 {
		total += estimateMessagesTokens(history)
	}
	return total
}

func estimateMessagesTokens(msgs []llm.Message) int {
	clean := make([]llm.Message, 0, len(msgs))
	for _, m := range msgs {
		if m.Role == "system" {
			continue
		}
		m.Usage = nil
		m.WebPreview = nil
		clean = append(clean, m)
	}
	if len(clean) == 0 {
		return 0
	}
	return estimateTokens(clean)
}

func discoverContextWindow(ctx context.Context, client llm.Provider, model string) int {
	tracker, ok := client.(llm.ContextWindowProvider)
	if !ok {
		return 0
	}
	lookup, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	limit, err := tracker.ContextWindow(lookup, model)
	if err != nil || limit <= 0 {
		return 0
	}
	return limit
}

func buildContextStatus(provider, model string, limit, used int) contextStatus {
	st := contextStatus{
		UsedTokens:    max(0, used),
		ContextWindow: max(0, limit),
		Estimated:     true,
		Provider:      provider,
		Model:         model,
	}
	if limit > 0 {
		st.Known = true
		remaining := limit - min(limit, max(0, used))
		pct := int(float64(remaining) * 100 / float64(limit))
		st.RemainingPercent = max(0, min(100, pct))
	}
	return st
}

func (w *webSettings) setContextWindow(provider, model string, limit int) {
	key := modelChoice{Provider: provider, Model: model}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.contextWindows == nil {
		w.contextWindows = make(map[modelChoice]int)
	}
	if limit > 0 {
		w.contextWindows[key] = limit
	} else {
		delete(w.contextWindows, key)
	}
}

func (w *webSettings) cachedContextWindow(provider, model string) (int, bool) {
	key := modelChoice{Provider: provider, Model: model}
	w.mu.RLock()
	defer w.mu.RUnlock()
	limit, ok := w.contextWindows[key]
	return limit, ok && limit > 0
}

func (s *Server) computeContextStatus(ctx context.Context, provider, model string, client llm.Provider, history []llm.Message, schemas []llm.Tool) contextStatus {
	limit := discoverContextWindow(ctx, client, model)
	s.settings.setContextWindow(provider, model, limit)
	used := estimateUsedTokens(history, webSystem, schemas)
	return buildContextStatus(provider, model, limit, used)
}

// stepContextStatus computes a mid-turn context update using only the cached
// window from prior discovery, so streaming turns never send extra out-of-band
// requests to providers.
func (s *Server) stepContextStatus(provider, model string, history []llm.Message, schemas []llm.Tool) (contextStatus, bool) {
	limit, ok := s.settings.cachedContextWindow(provider, model)
	if !ok {
		return contextStatus{}, false
	}
	used := estimateUsedTokens(history, webSystem, schemas)
	return buildContextStatus(provider, model, limit, used), true
}

func branchHistoryByID(messages []llm.Message, all []sessions.Branch, branchID string) ([]llm.Message, error) {
	for _, b := range all {
		if b.ID == branchID {
			_, history, err := branchHistory(messages, all, followUpRequest{
				BranchID: b.ID,
				ParentID: b.ParentID,
				Index:    b.Index,
				Revision: len(b.Turns),
			})
			return history, err
		}
	}
	return nil, errors.New("follow-up not found")
}

func (s *Server) handleContext(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	sessionID := strings.TrimSpace(r.URL.Query().Get("session"))
	branchID := strings.TrimSpace(r.URL.Query().Get("branch"))
	if branchID != "" && sessionID == "" {
		writeErr(w, 400, errors.New("session is required when branch is specified"))
		return
	}

	var history []llm.Message
	if sessionID != "" {
		if err := sessions.ValidateID(sessionID); err != nil {
			writeErr(w, 400, err)
			return
		}
		sess, err := s.store.Get(sessionID)
		if err != nil {
			writeErr(w, 404, err)
			return
		}
		if branchID != "" {
			all, err := s.store.Branches(sessionID)
			if err != nil {
				writeErr(w, 404, err)
				return
			}
			history, err = branchHistoryByID(sess.Messages, all, branchID)
			if err != nil {
				writeErr(w, 404, err)
				return
			}
		} else {
			history = sess.Messages
		}
	}

	choice, client, _ := s.settings.capture()
	st := s.computeContextStatus(r.Context(), choice.Provider, choice.Model, client, history, s.tools.EnabledSchemas())
	writeJSON(w, 200, st)
}
