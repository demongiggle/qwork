package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/DemonGiggle/qwork/internal/agent"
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

func discoverContextWindow(ctx context.Context, client llm.Provider, model string) int {
	tracker, ok := client.(llm.ContextWindowProvider)
	if !ok {
		return 0
	}
	lookup, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	limit, err := tracker.ContextWindow(lookup, model)
	if err != nil || limit <= 0 {
		return 0
	}
	return limit
}

func buildContextStatus(provider, model string, limit, used int, estimated bool) contextStatus {
	st := contextStatus{
		UsedTokens:    max(0, used),
		ContextWindow: max(0, limit),
		Estimated:     estimated,
		Provider:      provider,
		Model:         model,
	}
	if limit > 0 {
		st.Known = true
		st.RemainingPercent = agent.RemainingPercent(limit, used)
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
	if override := w.configuredContextWindow(provider); override > 0 {
		return override, true
	}
	key := modelChoice{Provider: provider, Model: model}
	w.mu.RLock()
	defer w.mu.RUnlock()
	limit, ok := w.contextWindows[key]
	return limit, ok && limit > 0
}

func (s *Server) computeContextStatus(ctx context.Context, provider, model string, client llm.Provider, history []llm.Message, compaction *llm.Compaction, schemas []llm.Tool) contextStatus {
	limit := s.settings.configuredContextWindow(provider)
	if limit <= 0 {
		limit = discoverContextWindow(ctx, client, model)
	}
	s.settings.setContextWindow(provider, model, limit)
	used, estimated := agent.MeasureUsedTokens(history, compaction, webSystem, schemas)
	return buildContextStatus(provider, model, limit, used, estimated)
}

// stepContextStatus computes a mid-turn context update using only the cached
// window from prior discovery, so streaming turns never send extra out-of-band
// requests to providers.
func (s *Server) stepContextStatus(provider, model string, history []llm.Message, compaction *llm.Compaction, schemas []llm.Tool) (contextStatus, bool) {
	limit, ok := s.settings.cachedContextWindow(provider, model)
	if !ok {
		return contextStatus{}, false
	}
	used, estimated := agent.MeasureUsedTokens(history, compaction, webSystem, schemas)
	return buildContextStatus(provider, model, limit, used, estimated), true
}

func branchHistoryAndCompactionByID(messages []llm.Message, all []sessions.Branch, branchID string) ([]llm.Message, *llm.Compaction, error) {
	for _, b := range all {
		if b.ID == branchID {
			_, history, _, _, err := branchHistory(messages, all, followUpRequest{
				BranchID: b.ID,
				ParentID: b.ParentID,
				Kind:     b.Kind,
				Index:    b.Index,
				Revision: len(b.Turns),
			})
			return history, b.Compaction, err
		}
	}
	return nil, nil, errors.New("follow-up not found")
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
	var compaction *llm.Compaction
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
			history, compaction, err = branchHistoryAndCompactionByID(sess.Messages, all, branchID)
			if err != nil {
				writeErr(w, 404, err)
				return
			}
		} else {
			history = sess.Messages
			compaction = sess.Compaction
		}
	}

	choice, client, _ := s.settings.capture()
	st := s.computeContextStatus(r.Context(), choice.Provider, choice.Model, client, history, compaction, s.tools.EnabledSchemas())
	writeJSON(w, 200, st)
}
