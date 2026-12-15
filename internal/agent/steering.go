package agent

import (
	"context"
	"sync"

	"github.com/DemonGiggle/qwork/internal/llm"
)

// Steering accepts updates from the HTTP handler. Only the agent loop writes
// transcript messages, keeping each tool call paired with its result.
type Steering struct {
	mu             sync.Mutex
	closed         bool
	pending        []string
	applied        func(string)
	cancelApproval context.CancelFunc
}

func (a *Agent) EnableSteering(applied func(string)) *Steering {
	a.steering = &Steering{applied: applied}
	return a.steering
}

func (s *Steering) Queue(prompt string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || len(s.pending) >= 16 {
		return false
	}
	s.pending = append(s.pending, prompt)
	if s.cancelApproval != nil {
		s.cancelApproval()
	}
	return true
}

func (s *Steering) pendingUpdate() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pending) > 0
}

func (s *Steering) close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
}

// Checking for a last-minute update and closing the queue must be atomic.
func (a *Agent) applySteering(final bool) bool {
	s := a.steering
	if s == nil {
		return false
	}
	s.mu.Lock()
	updates := s.pending
	s.pending = nil
	if final && len(updates) == 0 {
		s.closed = true
	}
	s.mu.Unlock()
	for _, prompt := range updates {
		a.messages = append(a.messages, llm.Message{Role: "user", Content: prompt})
		s.applied(prompt)
	}
	return len(updates) > 0
}

// Steering invalidates an outstanding proposal without cancelling a running tool.
func (s *Steering) approve(ctx context.Context, tc llm.ToolCall, approve ToolApprover) bool {
	if s == nil {
		return approve(ctx, tc)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.mu.Lock()
	if len(s.pending) > 0 {
		s.mu.Unlock()
		return false
	}
	s.cancelApproval = cancel
	s.mu.Unlock()
	allowed := approve(ctx, tc)
	s.mu.Lock()
	s.cancelApproval = nil
	s.mu.Unlock()
	return allowed && ctx.Err() == nil
}
