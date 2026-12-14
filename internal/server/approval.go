package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/DemonGiggle/qwork/internal/llm"
)

const approvalTimeout = 90 * time.Second

type toolApproval struct {
	sessionID string
	image     bool
	nonce     string
	decision  chan bool
	ctx       context.Context
	expires   time.Time
}

// waitToolApproval registers only one proposal per active run. Neither the
// nonce nor the decision is added to the model context or persisted.
func (s *Server) waitToolApproval(ctx context.Context, sessionID string, tc llm.ToolCall, localUI bool, send func(string, any) bool) bool {
	return s.waitScopedToolApproval(ctx, sessionID, sessionID, tc, localUI, send)
}

func (s *Server) waitScopedToolApproval(ctx context.Context, sessionID, scope string, tc llm.ToolCall, localUI bool, send func(string, any) bool) bool {
	var random [24]byte
	if _, err := rand.Read(random[:]); err != nil {
		return false
	}
	pending := &toolApproval{
		sessionID: sessionID,
		image:     tc.Name == "generate_image",
		nonce:     hex.EncodeToString(random[:]),
		decision:  make(chan bool, 1),
		ctx:       ctx,
		expires:   time.Now().Add(approvalTimeout),
	}
	s.mu.Lock()
	if pending.image && localUI && (s.imageGrants[sessionID] || !s.settings.snapshot().ConfirmImages) {
		s.mu.Unlock()
		return ctx.Err() == nil
	}
	if s.approvals == nil {
		s.approvals = make(map[string]*toolApproval)
	}
	if s.approvals[scope] != nil {
		s.mu.Unlock()
		return false
	}
	s.approvals[scope] = pending
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.approvals[scope] == pending {
			delete(s.approvals, scope)
		}
		s.mu.Unlock()
	}()
	if !send("tool_approval", map[string]string{"nonce": pending.nonce, "id": tc.ID}) {
		return false
	}
	timer := time.NewTimer(time.Until(pending.expires))
	defer timer.Stop()
	select {
	case allow := <-pending.decision:
		return allow && ctx.Err() == nil && time.Now().Before(pending.expires)
	case <-ctx.Done():
		return false
	case <-timer.C:
		return false
	}
}

func localApprovalRequest(r *http.Request) bool {
	return r.Header.Get("X-Qwork-Approval") == "1" && localUIRequest(r)
}

func localUIRequest(r *http.Request) bool {
	o, err := url.Parse(r.Header.Get("Origin"))
	if err != nil || o.User != nil || !strings.EqualFold(o.Host, r.Host) || o.Path != "" || o.RawQuery != "" || o.Fragment != "" {
		return false
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if o.Scheme != scheme {
		return false
	}
	host := o.Hostname()
	ip := net.ParseIP(host)
	peerHost, _, err := net.SplitHostPort(r.RemoteAddr)
	peer := net.ParseIP(peerHost)
	return err == nil && peer != nil && peer.IsLoopback() &&
		(strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback()))
}

func (s *Server) handleToolApproval(w http.ResponseWriter, r *http.Request, sessionID string) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	if !localApprovalRequest(r) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("tool approval requires the local qwork UI"))
		return
	}
	var choice struct {
		Nonce   string `json:"nonce"`
		Allow   *bool  `json:"allow"`
		Session bool   `json:"session,omitempty"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&choice); err != nil || choice.Allow == nil || len(choice.Nonce) != 48 || dec.Decode(new(any)) != io.EOF {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid tool approval"))
		return
	}
	s.mu.Lock()
	var (
		pending *toolApproval
		key     string
	)
	for k, p := range s.approvals {
		if p.sessionID == sessionID && p.nonce == choice.Nonce {
			pending = p
			key = k
			break
		}
	}
	if pending == nil || pending.ctx.Err() != nil || !time.Now().Before(pending.expires) {
		s.mu.Unlock()
		writeErr(w, http.StatusConflict, fmt.Errorf("approval expired or already answered"))
		return
	}
	if choice.Session {
		if !pending.image || !*choice.Allow {
			s.mu.Unlock()
			writeErr(w, http.StatusBadRequest, fmt.Errorf("session approval is only available for image requests"))
			return
		}
		if s.imageGrants == nil {
			s.imageGrants = make(map[string]bool)
		}
		s.imageGrants[sessionID] = true
	}
	delete(s.approvals, key)
	pending.decision <- *choice.Allow
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}
