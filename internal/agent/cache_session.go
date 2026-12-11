package agent

import (
	"strconv"
	"strings"

	"github.com/DemonGiggle/qwork/internal/llm"
)

// Cache-session identity, ported from qcode/internal/agent/cache_session.go.
//
// The agent owns one random UUIDv4 cache-session identity independent of
// provider-instance IDs such as the OpenCode Go x-opencode-session routing
// header. The base identity is persisted in the session file and survives
// resume; only the base is stored. Each transmitted prompt_cache_key is a
// fixed-length digest of the base plus non-secret namespace components
// (provider, model, purpose) so model/provider switches keep the agent
// identity while namespacing the transmitted key.
//
// Chat-route adapters deliberately omit the key on the wire (frozen policy:
// implicit prefix caching only). The identity is still maintained so a future
// Responses route can transmit it without changing agent state, and so tests
// can pin the omission with a stable key.
//
// Agent is not goroutine-safe (same as messages/history): callers must
// serialize Run/Reset/SetCacheSessionID. The server creates a fresh Agent
// per turn and serializes per-session chats; the CLI is single-threaded.
func (a *Agent) ensureCacheSessionID() string {
	if llm.IsValidCacheSessionID(a.cacheSessionID) {
		return a.cacheSessionID
	}
	if id, err := llm.NewCacheSessionID(); err == nil {
		a.cacheSessionID = id
		return a.cacheSessionID
	}
	a.cacheSessionID = ""
	return ""
}

// SetCacheSessionID restores a persisted base identity (server resume).
// Invalid values are ignored so legacy sessions generate lazily.
func (a *Agent) SetCacheSessionID(id string) {
	if !llm.IsValidCacheSessionID(id) {
		return
	}
	a.cacheSessionID = id
}

// CacheSessionID returns the agent's base cache identity, generating one
// lazily when missing. Server persists it back to the session file.
func (a *Agent) CacheSessionID() string {
	return a.ensureCacheSessionID()
}

// chatCacheKey returns the transmitted key for normal/tool turns.
func (a *Agent) chatCacheKey(provider, model string) string {
	return llm.NamespacedCacheKey(a.ensureCacheSessionID(), provider, model, llm.CachePurposeChat)
}

// rotateCacheSessionID mints a fresh identity for Reset. Failures leave the
// identity empty (key omitted) rather than reusing the old session.
func (a *Agent) rotateCacheSessionID() {
	var next string
	if id, err := llm.NewCacheSessionID(); err == nil {
		next = id
	}
	a.cacheSessionID = next
}

// formatUsage renders token accounting for debug logs, including cache reads
// when reported. Unknown fields are omitted, never shown as zero.
func formatUsage(u *llm.Usage) string {
	if u == nil || u.IsAbsent() {
		return ""
	}
	parts := make([]string, 0, 4)
	if in, ok := u.KnownInput(); ok {
		parts = append(parts, "in:"+strconv.Itoa(in))
	}
	if out, ok := u.KnownOutput(); ok {
		parts = append(parts, "out:"+strconv.Itoa(out))
	}
	if cr, ok := u.KnownCacheRead(); ok {
		parts = append(parts, "cached:"+strconv.Itoa(cr))
	}
	if r, ok := u.KnownReasoning(); ok {
		parts = append(parts, "reason:"+strconv.Itoa(r))
	}
	if len(parts) == 0 {
		return ""
	}
	return " usage=" + strings.Join(parts, " ")
}
