package agent

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/DemonGiggle/qwork/internal/llm"
)

const redacted = "[REDACTED]"
const credentialKey = `(?:[a-z0-9]+[_-])*(?:api[_-]?key|(?:access|refresh|auth|session|bearer)[_-]?token|token|password|passwd|secret|(?:client|api)[_-]?secret)`

var (
	privateKey    = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|\z)`)
	assignment    = regexp.MustCompile(`(?im)(\b` + credentialKey + `\b["']?[ \t]*[:=][ \t]*)("(?:\\.|[^"\\\r\n])*"|'[^'\r\n]*'|[^\s,;}]+)`)
	authorization = regexp.MustCompile(`(?i)(\b(?:Bearer|authorization[ \t]*:[ \t]*Basic)[ \t]+)[a-z0-9._~+/=-]+`)
	keyToken      = regexp.MustCompile(`\b(?:sk-(?:proj-|svcacct-|ant-)?[A-Za-z0-9_-]{20,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|xox[baprs]-[A-Za-z0-9-]{12,}|(?:AKIA|ASIA)[A-Z0-9]{16})\b`)
	keyField      = regexp.MustCompile(`(?i)^` + credentialKey + `$`)
)

// SetSensitiveValues registers known credentials before starting a turn.
// The provider still receives its original authentication configuration.
func (a *Agent) SetSensitiveValues(values []string) {
	replacements := make([]string, 0, 2*len(values))
	values = slices.Clone(values)
	slices.SortStableFunc(values, func(a, b string) int { return len(b) - len(a) })
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			replacements = append(replacements, value, redacted)
		}
	}
	if len(replacements) > 0 {
		a.secretReplacer = strings.NewReplacer(replacements...)
	} else {
		a.secretReplacer = nil
	}
}

func (a *Agent) redactText(s string) string {
	if s == "" {
		return s
	}
	if a.secretReplacer != nil {
		s = a.secretReplacer.Replace(s)
	}
	s = privateKey.ReplaceAllString(s, redacted)
	// All assignment matches require a literal separator. Avoid the expensive
	// credential-key expression on plain prose without one.
	if strings.ContainsAny(s, ":=") {
		s = assignment.ReplaceAllStringFunc(s, func(match string) string {
			parts := assignment.FindStringSubmatch(match)
			value := parts[2]
			if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[0] == value[len(value)-1] {
				return parts[1] + value[:1] + redacted + value[:1]
			}
			return parts[1] + redacted
		})
	}
	s = authorization.ReplaceAllString(s, `${1}`+redacted)
	return keyToken.ReplaceAllString(s, redacted)
}

func (a *Agent) redactJSON(value any) any {
	switch v := value.(type) {
	case map[string]any:
		for key, item := range v {
			if a.redactText(key) != key {
				delete(v, key)
				continue
			}
			if keyField.MatchString(key) && item != nil && item != "" {
				v[key] = redacted
			} else {
				v[key] = a.redactJSON(item)
			}
		}
	case []any:
		for i := range v {
			v[i] = a.redactJSON(v[i])
		}
	case string:
		return a.redactText(v)
	}
	return value
}

// redactContent preserves JSON tool output when it is a structured document,
// so escaped or nested credentials are filtered without damaging the JSON.
func (a *Agent) redactContent(s string) string {
	trimmed := strings.TrimSpace(s)
	if (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) && json.Valid([]byte(trimmed)) {
		return string(a.redactArguments(json.RawMessage(trimmed)))
	}
	return a.redactText(s)
}

func (a *Agent) redactArguments(raw json.RawMessage) json.RawMessage {
	if len(bytes.TrimSpace(raw)) == 0 {
		return raw
	}
	if !json.Valid(raw) {
		// Do not forward malformed, potentially sensitive arguments.
		return json.RawMessage("{}")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return json.RawMessage("{}")
	}
	// Detect changes on the decoded data, including JSON-escaped credentials.
	safe, err := json.Marshal(a.redactJSON(value))
	if err != nil {
		return json.RawMessage("{}")
	}
	return safe
}

// Cache only within a run. Key by exact input so changed attachment metadata,
// tool catalogs, steering and updated credentials always take effect.
type redactionCache struct {
	replacer  *strings.Replacer
	content   map[string]string
	arguments map[string]string
}

// redactMessages only changes the transient outbound copy, not local history.
func (a *Agent) redactMessages(msgs []llm.Message, cache *redactionCache) {
	if cache.content == nil || cache.replacer != a.secretReplacer {
		*cache = redactionCache{a.secretReplacer, make(map[string]string), make(map[string]string)}
	}
	for i := range msgs {
		m := &msgs[i]
		safe, ok := cache.content[m.Content]
		if !ok {
			safe = a.redactContent(m.Content)
			cache.content[m.Content] = safe
		}
		if m.Content != safe {
			m.ResponseItems = nil
		}
		m.Content = safe
		m.Selection = a.redactContent(m.Selection)
		m.Attachments = slices.Clone(m.Attachments)
		for j := range m.Attachments {
			m.Attachments[j] = a.redactText(m.Attachments[j])
		}
		m.ToolCalls = slices.Clone(m.ToolCalls)
		for j := range m.ToolCalls {
			args := m.ToolCalls[j].Arguments
			clean, ok := cache.arguments[string(args)]
			if !ok {
				clean = string(a.redactArguments(args))
				cache.arguments[string(args)] = clean
			}
			if args != nil {
				if len(m.ResponseItems) > 0 && string(args) != clean && !sameJSON(args, clean) {
					m.ResponseItems = nil
				}
				m.ToolCalls[j].Arguments = json.RawMessage(clean)
			}
		}
	}
}

// Preserve encrypted replay when JSON formatting alone changed the arguments.
func sameJSON(raw json.RawMessage, clean string) bool {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return false
	}
	canonical, err := json.Marshal(value)
	return err == nil && string(canonical) == clean
}
