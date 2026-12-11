package llm

// NormalizeUsage validates one completion's usage without failing the
// completion. Ported from qcode/internal/llm/usage.go (schema 2).
// Returns nil for absent usage. Rules:
//   - Negative values become unknown for that field.
//   - Reasoning exceeding known output becomes unknown.
//   - Cache reads/writes exceeding known inclusive input are discarded while
//     valid input/output totals are retained.
//   - Never fails: inconsistent optional metadata cannot break text generation.
func NormalizeUsage(u *Usage) *Usage {
	if u == nil {
		return nil
	}
	out := &Usage{}
	if p, ok := validField(u.InputTokens); ok {
		out.InputTokens = p
	}
	if p, ok := validField(u.OutputTokens); ok {
		out.OutputTokens = p
	}
	if p, ok := validField(u.CacheReadTokens); ok {
		out.CacheReadTokens = p
	}
	if p, ok := validField(u.CacheWriteTokens); ok {
		out.CacheWriteTokens = p
	}
	if p, ok := validField(u.UncachedInputTokens); ok {
		out.UncachedInputTokens = p
	}
	if p, ok := validField(u.ReasoningTokens); ok {
		out.ReasoningTokens = p
	}
	if out.IsAbsent() {
		return nil
	}
	return finishNormalize(out)
}

func validField(p *int) (*int, bool) {
	if p == nil {
		return nil, false
	}
	if *p < 0 {
		return nil, false
	}
	return p, true
}

func finishNormalize(out *Usage) *Usage {
	if out.ReasoningTokens != nil && out.OutputTokens != nil {
		if *out.ReasoningTokens > *out.OutputTokens {
			out.ReasoningTokens = nil
		}
	}
	if out.InputTokens != nil {
		in := *out.InputTokens
		if out.CacheReadTokens != nil && *out.CacheReadTokens > in {
			out.CacheReadTokens = nil
		}
		if out.CacheWriteTokens != nil && *out.CacheWriteTokens > in {
			out.CacheWriteTokens = nil
		}
		if out.UncachedInputTokens != nil && *out.UncachedInputTokens > in {
			out.UncachedInputTokens = nil
		}
		sum := 0
		parts := 0
		if out.CacheReadTokens != nil {
			sum += *out.CacheReadTokens
			parts++
		}
		if out.CacheWriteTokens != nil {
			sum += *out.CacheWriteTokens
			parts++
		}
		if out.UncachedInputTokens != nil {
			sum += *out.UncachedInputTokens
			parts++
		}
		if parts > 1 && sum > in {
			out.CacheReadTokens = nil
			out.CacheWriteTokens = nil
			out.UncachedInputTokens = nil
		}
	}
	if out.IsAbsent() {
		return nil
	}
	return out
}
