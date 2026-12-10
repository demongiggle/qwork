// Package agent — core loop ported from qcode/internal/agent
// (agent.go + run.go + run_tools.go, commit a0ec122).
//
// Kept behavior:
//   - system + user + assistant/tool message list
//   - runTurns: at most maxSteps model turns per Run call
//   - tool turns: append assistant ToolCalls, execute each, append tool results
//   - identical-call guard: same tool+args 3x in one Run aborts with recovery error
//   - empty tool ID backfill (call_<step>_<idx>)
//
// Deliberately dropped for v0.1 (see README): compaction, steering,
// planning questions, learning, trust/injection gates, streaming UI,
// persistence, sub-agents. Those live in qcode and get ported later.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/DemonGiggle/qwork/internal/llm"
)

// maxIdenticalToolCalls matches qcode's const in agent.go.
const maxIdenticalToolCalls = 3

// Agent owns the conversation and the turn loop.
type Agent struct {
	provider llm.Provider
	model    string
	tools    Toolset
	out      io.Writer

	system   string
	messages []llm.Message

	maxSteps atomic.Int64
	lastResp atomic.Value // string

	// Server hooks (optional, for web SSE): notified around each tool call.
	// Nil = no-op. Set via SetToolObserver.
	onToolStart func(llm.ToolCall)
	onToolEnd   func(llm.ToolCall, llm.ToolResult)
}

// SetToolObserver registers start/end callbacks for tool execution.
// Used by the web server to stream tool activity; CLI leaves it nil.
func (a *Agent) SetToolObserver(start func(llm.ToolCall), end func(llm.ToolCall, llm.ToolResult)) {
	a.onToolStart = start
	a.onToolEnd = end
}

// SetHistory replaces the conversation (server resume).
// Empty keeps a single system message; a history that already starts
// with a system message is used as-is, otherwise the agent's system
// prompt is prepended. Caller owns the slice (it is copied).
func (a *Agent) SetHistory(msgs []llm.Message) {
	if len(msgs) == 0 {
		a.messages = []llm.Message{{Role: "system", Content: a.system}}
		return
	}
	cp := make([]llm.Message, len(msgs))
	copy(cp, msgs)
	if cp[0].Role != "system" {
		cp = append([]llm.Message{{Role: "system", Content: a.system}}, cp...)
	} else if cp[0].Content == "" {
		cp[0].Content = a.system
	}
	a.messages = cp
}

// New builds an agent with an explicit system prompt.
func New(provider llm.Provider, model string, tools Toolset, out io.Writer, maxSteps int, system string) *Agent {
	if maxSteps <= 0 {
		maxSteps = 32
	}
	if system == "" {
		system = "You are a helpful coding assistant."
	}
	a := &Agent{provider: provider, model: model, tools: tools, out: out, system: system}
	a.messages = []llm.Message{{Role: "system", Content: system}}
	a.maxSteps.Store(int64(maxSteps))
	return a
}

// NewWithDefaultSystem mirrors qcode's New(): default system prompt.
func NewWithDefaultSystem(provider llm.Provider, model string, tools Toolset, out io.Writer, maxSteps int) *Agent {
	return New(provider, model, tools, out, maxSteps, "")
}

func (a *Agent) MaxSteps() int { return int(a.maxSteps.Load()) }

// SetMaxSteps updates the per-Run turn limit (applies live, like qcode).
func (a *Agent) SetMaxSteps(n int) {
	if n <= 0 {
		return
	}
	a.maxSteps.Store(int64(n))
}

// LastResponse returns the final text of the most recent Run.
func (a *Agent) LastResponse() string {
	v, _ := a.lastResp.Load().(string)
	return v
}

func (a *Agent) setLastResponse(s string) { a.lastResp.Store(s) }

// Messages returns a copy of the conversation (read-only snapshot).
func (a *Agent) Messages() []llm.Message {
	out := make([]llm.Message, len(a.messages))
	copy(out, a.messages)
	return out
}

// Reset clears history but keeps provider/model/tools/settings (like qcode ResetSession).
func (a *Agent) Reset() {
	a.messages = []llm.Message{{Role: "system", Content: a.system}}
	a.setLastResponse("")
}

// Run sends one user prompt through the loop until the model answers
// without tool calls or maxSteps is hit.
func (a *Agent) Run(ctx context.Context, userText string) (string, error) {
	if v, ok := a.provider.(llm.ModelValidator); ok {
		if err := v.ValidateModel(a.model); err != nil {
			return "", err
		}
	}
	a.messages = append(a.messages, llm.Message{Role: "user", Content: userText})

	identical := map[string]int{}
	for step := 0; step < a.MaxSteps(); step++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		req := llm.Request{
			Model:    a.model,
			Messages: append([]llm.Message(nil), a.messages...),
			Tools:    a.tools.EnabledSchemas(),
		}
		resp, err := a.provider.Complete(ctx, req, func(delta string) {
			if a.out != nil {
				fmt.Fprint(a.out, delta)
			}
		})
		if err != nil {
			return "", err
		}
		msg := resp.Message
		for i := range msg.ToolCalls {
			if msg.ToolCalls[i].ID == "" {
				msg.ToolCalls[i].ID = fmt.Sprintf("call_%d_%d", step+1, i+1)
			}
		}
		a.messages = append(a.messages, msg)

		if len(msg.ToolCalls) == 0 {
			final := msg.Content
			a.setLastResponse(final)
			if a.out != nil && !strings.HasSuffix(final, "\n") && final != "" {
				fmt.Fprintln(a.out)
			}
			return final, nil
		}

		// Execute tools sequentially (qcode parallelizes later; v0.1 keeps order).
		for _, tc := range msg.ToolCalls {
			key := tc.Name + "\x00" + string(canonicalArgs(tc.Arguments))
			identical[key]++
			if identical[key] > maxIdenticalToolCalls {
				return "", fmt.Errorf(
					"tool %q called %d times with identical arguments; treating last result as authoritative — change approach or give the final answer",
					tc.Name, identical[key]-1,
				)
			}
			if a.onToolStart != nil {
				a.onToolStart(tc)
			}
			res, err := a.tools.ExecuteDetailed(ctx, tc)
			if err != nil {
				res = llm.ToolResult{ToolCallID: tc.ID, Name: tc.Name, Content: "error: " + err.Error(), IsError: true}
			}
			if a.onToolEnd != nil {
				a.onToolEnd(tc, res)
			}
			a.messages = append(a.messages, llm.Message{
				Role:       "tool",
				Content:    res.Content,
				Name:       res.Name,
				ToolCallID: res.ToolCallID,
			})
		}
	}
	return "", fmt.Errorf("reached max %d model steps; say \"continue\" or raise maxsteps", a.MaxSteps())
}

func canonicalArgs(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage(`{}`)
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return raw
	}
	// Re-marshal maps with sorted keys for a stable fingerprint.
	if m, ok := v.(map[string]any); ok {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var sb strings.Builder
		sb.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				sb.WriteByte(',')
			}
			kb, _ := json.Marshal(k)
			vb, _ := json.Marshal(m[k])
			sb.Write(kb)
			sb.WriteByte(':')
			sb.Write(vb)
		}
		sb.WriteByte('}')
		return json.RawMessage(sb.String())
	}
	out, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return out
}
