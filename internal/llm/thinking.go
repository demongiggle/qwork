// Package llm — thinking level shared helper.
//
// thinking_level tunes how much reasoning effort the model spends.
// It lives in [provider] in qwork.toml and on llm.Request; providers
// translate it to their own wire format:
//
//	openai / opencode-go (chat/completions): reasoning_effort = minimal|low|medium|high|xhigh
//	ollama (/api/chat):                      think = false (off) or low|medium|high
//
// Empty means "provider default" (omit the field).
// "off" disables thinking where the backend supports it (ollama: think:false;
// OpenAI-compatible: omit reasoning_effort, i.e. backend default).
//
// Allowed values (case-insensitive): "", "off", "minimal", "low", "medium",
// "high", "xhigh". "none" is accepted as an alias for "off".
package llm

import (
	"fmt"
	"strings"
)

// Allowed thinking levels (normalized form).
const (
	ThinkingOff     = "off"
	ThinkingMinimal = "minimal"
	ThinkingLow     = "low"
	ThinkingMedium  = "medium"
	ThinkingHigh    = "high"
	ThinkingXHigh   = "xhigh"
)

// NormalizeThinkingLevel trims, lower-cases and validates s.
// Empty stays empty (provider default). "none" maps to "off".
func NormalizeThinkingLevel(s string) (string, error) {
	n := strings.ToLower(strings.TrimSpace(s))
	if n == "" {
		return "", nil
	}
	if n == "none" {
		n = ThinkingOff
	}
	switch n {
	case ThinkingOff, ThinkingMinimal, ThinkingLow, ThinkingMedium, ThinkingHigh, ThinkingXHigh:
		return n, nil
	default:
		return "", fmt.Errorf("unknown thinking_level %q: want one of \"\"/off/minimal/low/medium/high/xhigh (none = off)", s)
	}
}

// MustNormalizeThinkingLevel is NormalizeThinkingLevel for already-trusted values;
// it returns "" on error so wire code never sends garbage.
func MustNormalizeThinkingLevel(s string) string {
	n, err := NormalizeThinkingLevel(s)
	if err != nil {
		return ""
	}
	return n
}

// OpenAIReasoningEffort maps a normalized thinking level to the
// chat/completions `reasoning_effort` field.
// ok=false means omit the field (default or off).
func OpenAIReasoningEffort(level string) (effort string, ok bool) {
	switch MustNormalizeThinkingLevel(level) {
	case "", ThinkingOff:
		return "", false
	case ThinkingMinimal, ThinkingLow, ThinkingMedium, ThinkingHigh, ThinkingXHigh:
		return MustNormalizeThinkingLevel(level), true
	default:
		return "", false
	}
}

// OllamaThinkValue maps a normalized thinking level to the /api/chat
// `think` field. ok=false means omit the field (provider default).
// "off" sends false; low/medium/high pass through; minimal maps to low
// and xhigh maps to high for backends that only know three tiers.
func OllamaThinkValue(level string) (val any, ok bool) {
	switch MustNormalizeThinkingLevel(level) {
	case "":
		return nil, false
	case ThinkingOff:
		return false, true
	case ThinkingLow, ThinkingMinimal:
		return ThinkingLow, true
	case ThinkingMedium:
		return ThinkingMedium, true
	case ThinkingHigh, ThinkingXHigh:
		return ThinkingHigh, true
	default:
		return nil, false
	}
}

// EffectiveThinkingLevel prefers per-request override over provider default.
// Both are normalized; "" means unset. Invalid request value returns an error.
func EffectiveThinkingLevel(requestLevel, providerLevel string) (string, error) {
	if strings.TrimSpace(requestLevel) != "" {
		n, err := NormalizeThinkingLevel(requestLevel)
		if err != nil {
			return "", err
		}
		return n, nil
	}
	n, err := NormalizeThinkingLevel(providerLevel)
	if err != nil {
		return "", err
	}
	return n, nil
}
