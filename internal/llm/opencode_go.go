// Package llm — OpenCode Go provider ported from
// qcode/internal/llm/opencode_go.go (commit a0ec122).
//
// qwork scope: chat/completions route only (POST {base}/chat/completions,
// always streaming with include_usage), same wire as OpenAICompatible.
// qcode routes a subset of
// models to /responses and /messages; qwork sends everything via
// /chat/completions for now and documents the gap in README.
//
// Identity headers mirror qcode:
//
//	User-Agent: qwork (qcode uses "qcode"; OpenCode asks third-party
//	  agents to identify themselves)
//	x-opencode-session: UUIDv4 stable for the provider lifetime, used by
//	  OpenCode Go to keep related requests on the same backend.
package llm

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// Default endpoint + model for opencode-go.
const (
	DefaultOpenCodeGoBaseURL   = "https://opencode.ai/zen/go/v1"
	InferenceOpenCodeGoBaseURL = "https://opencode.ai/inference/go/v1"
	DefaultOpenCodeGoModel     = "kimi-k3"
)

// OpenCodeGoModelRoutes mirrors qcode's routing table (checked 2026-09-12).
// qwork does NOT implement the responses/messages routes yet; the table is
// kept so callers can detect which models would take another wire on qcode.
var openCodeGoModelRoutes = map[string]string{
	"gpt-6.1-sol":                "responses",
	"gpt-6.2-sol":                "responses",
	"gpt-5.6-luna":               "responses",
	"grok-4.6":                   "responses",
	"minimax-m2.5":               "messages",
	"minimax-m2.7":               "messages",
	"minimax-m3":                 "messages",
	"muse-spark-1.2-contributor": "responses",
	"muse-spark-1.3-contributor": "responses",
	"qwen3.5-plus":               "messages",
	"qwen3.6-plus":               "messages",
	"qwen3.7-max":                "messages",
	"qwen3.7-plus":               "messages",
	"qwen3.8-flash":              "messages",
	"qwen3.8-max":                "messages",
}

// OpenCodeGoRoute reports the wire-protocol route qcode would use for model.
// Unknown models use "chat/completions", matching Complete's behavior.
func OpenCodeGoRoute(model string) string {
	if route, ok := openCodeGoModelRoutes[model]; ok {
		return route
	}
	return "chat/completions"
}

// OpenCodeGo is the opencode-go backend: OpenAI-compatible chat client with
// qwork identity headers.
type OpenCodeGo struct {
	inner *OpenAICompatible
}

// NewOpenCodeGo builds the opencode-go backend. Empty baseURL selects
// https://opencode.ai/zen/go/v1. apiKey may be empty only when callers
// inject their own transport; factory rejects empty keys.
func NewOpenCodeGo(baseURL, apiKey string) (*OpenCodeGo, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = DefaultOpenCodeGoBaseURL
	}
	sessionID, err := newOpenCodeSessionID()
	if err != nil {
		return nil, fmt.Errorf("create opencode-go session ID: %w", err)
	}
	inner := &OpenAICompatible{
		baseURL:   baseURL,
		apiKey:    apiKey,
		client:    newProviderHTTPClient(10 * time.Minute),
		kind:      "opencode-go",
		userAgent: "qwork",
		sessionID: sessionID,
	}
	return &OpenCodeGo{inner: inner}, nil
}

// Name/Kind mirror qcode's registry kind "opencode-go".
func (p *OpenCodeGo) Name() string { return p.inner.Name() }
func (p *OpenCodeGo) Kind() string { return "opencode-go" }

// SetThinkingLevel sets the provider-default reasoning effort (see thinking.go).
func (p *OpenCodeGo) SetThinkingLevel(level string) error {
	return p.inner.SetThinkingLevel(level)
}

// ThinkingLevel returns the provider-default thinking level ("" = default).
func (p *OpenCodeGo) ThinkingLevel() string { return p.inner.ThinkingLevel() }

// SessionID is the stable UUIDv4 sent as x-opencode-session.
func (p *OpenCodeGo) SessionID() string { return p.inner.sessionID }

// Complete implements llm.Provider via /chat/completions.
func (p *OpenCodeGo) Complete(ctx context.Context, req Request, onText StreamCallback) (Response, error) {
	return p.inner.Complete(ctx, req, onText)
}

// IsOfficialOpenCodeGoEndpoint reports whether baseURL selects the built-in
// endpoint. Empty means built-in will be used.
func IsOfficialOpenCodeGoEndpoint(baseURL string) bool {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	return baseURL == "" || baseURL == DefaultOpenCodeGoBaseURL || baseURL == InferenceOpenCodeGoBaseURL
}

// newOpenCodeSessionID returns a UUIDv4 stable for the provider lifetime.
func newOpenCodeSessionID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	hexID := hex.EncodeToString(id[:])
	return hexID[0:8] + "-" + hexID[8:12] + "-" + hexID[12:16] + "-" + hexID[16:20] + "-" + hexID[20:32], nil
}
