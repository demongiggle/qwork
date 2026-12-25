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
	"strconv"
	"strings"
	"time"

	"github.com/DemonGiggle/qwork/internal/approval"
	"github.com/DemonGiggle/qwork/internal/llm"
)

const approvalTimeout = approval.Timeout

type toolApproval struct {
	previewID string
	previews  []llm.Image
	sessionID string
	image     bool
	nonce     string
	decision  chan bool
	ctx       context.Context
	expires   time.Time
}

// waitToolApproval registers only one proposal per active run. Neither the
// nonce nor the decision is added to the model context or persisted.
func (s *Server) waitToolApproval(ctx context.Context, sessionID, scope string, tc llm.ToolCall, localUI bool, previews []llm.Image, send func(string, any) bool) bool {
	if !localUI || ctx.Err() != nil {
		return false
	}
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
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(pending.expires) {
		pending.expires = deadline
	}
	s.mu.Lock()
	if pending.image && (s.imageGrants[sessionID] || !s.settings.snapshot().ConfirmImages) {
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
	payload := map[string]string{"nonce": pending.nonce, "id": tc.ID, "name": tc.Name, "access": approval.Access(tc.Name), "arguments": string(tc.Arguments), "expires": pending.expires.UTC().Format(time.RFC3339Nano)}
	if pending.image && len(previews) > 0 {
		pending.previewID = rand.Text()
		pending.previews = previews
		payload["preview"] = pending.previewID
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
	if !send("tool_approval", payload) {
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

// Preview URLs expire with the pending approval. Never put a decision nonce in a URL.
func (s *Server) handleImagePreview(w http.ResponseWriter, r *http.Request, id, path string) {
	key, pos, _ := strings.Cut(path, "/")
	i, err := strconv.Atoi(pos)
	if r.Method != http.MethodGet || err != nil || i < 0 || key == "" {
		http.NotFound(w, r)
		return
	}
	var img llm.Image
	s.mu.Lock()
	for _, pending := range s.approvals {
		if pending.sessionID == id && pending.previewID == key && i < len(pending.previews) &&
			pending.ctx.Err() == nil && time.Now().Before(pending.expires) {
			img = pending.previews[i]
			break
		}
	}
	s.mu.Unlock()
	if img.Data == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", img.MediaType)
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(img.Data)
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
