package server

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/DemonGiggle/qwork/internal/agent"
)

// Each stream gets a fresh token, so delayed requests cannot reach a sibling
// follow-up or a later run on the same tab.
type steerRun struct {
	session string
	queue   *agent.Steering
}

func (s *Server) registerSteering(w http.ResponseWriter, id string, ag *agent.Agent, applied func(string)) func() {
	token := rand.Text()
	s.mu.Lock()
	s.steering[token] = steerRun{id, ag.EnableSteering(applied)}
	s.mu.Unlock()
	w.Header().Set("X-Qwork-Run", token)
	return func() {
		s.mu.Lock()
		delete(s.steering, token)
		s.mu.Unlock()
	}
}

func (s *Server) handleSteer(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, errors.New("method not allowed"))
		return
	}
	var in struct{ Run, Prompt string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil || strings.TrimSpace(in.Prompt) == "" {
		writeErr(w, 400, errors.New("send a text instruction under 64 KiB"))
		return
	}
	s.mu.Lock()
	run, ok := s.steering[in.Run]
	s.mu.Unlock()
	if !ok || run.session != id || !run.queue.Queue(strings.TrimSpace(in.Prompt)) {
		writeErr(w, 409, errors.New("This run can’t accept more instructions. Your draft was kept."))
		return
	}
	writeJSON(w, 202, map[string]bool{"queued": true})
}
