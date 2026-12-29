package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/DemonGiggle/qwork/internal/llm"
	"github.com/DemonGiggle/qwork/internal/qlog"
)

// Parallelism requires explicit support from the registry. Mutations, approvals
// and unknown tools are barriers even when surrounded by independent reads.
func (a *Agent) batchSize(calls []llm.ToolCall) int {
	reads, ok := a.tools.(interface{ ParallelRead(string) bool })
	if !ok {
		return 1
	}
	policy, _ := a.tools.(ApprovalPolicy)
	n := 0
	for _, call := range calls[:min(4, len(calls))] {
		if !reads.ParallelRead(call.Name) || (policy != nil && policy.RequiresToolApproval(call.Name)) {
			break
		}
		n++
	}
	return max(1, n)
}

type toolGuard struct {
	lastKey                    string
	consecutive                int
	denied                     map[string]bool
	invalidTool, invalidReason string
	invalidCount               int
}

// A model can repeat the same invalid input while changing unrelated
// metadata. Count only explicit validation failures, never transient errors.
func (g *toolGuard) recordValidation(res llm.ToolResult) {
	if !res.InvalidInput {
		g.invalidCount = 0
		return
	}
	if res.Name != g.invalidTool || res.Content != g.invalidReason {
		g.invalidTool, g.invalidReason = res.Name, res.Content
		g.invalidCount = 0
	}
	g.invalidCount++
}

type toolOutcome struct {
	message llm.Message
	images  []llm.Image
}

func (a *Agent) runBatch(ctx context.Context, calls []llm.ToolCall, g *toolGuard) []toolOutcome {
	type execution struct {
		key    string
		result llm.ToolResult
		err    error
		took   time.Duration
	}
	jobs := make([]execution, len(calls))
	var wg sync.WaitGroup
	for i, tc := range calls {
		if a.steering.pendingUpdate() {
			continue
		}
		key := tc.Name + "\x00" + string(canonicalArgs(tc.Arguments))
		if key != g.lastKey {
			g.lastKey = key
			g.consecutive = 0
		}
		g.consecutive++
		job := &jobs[i]
		job.key = key
		args := qlog.Preview(string(tc.Arguments), 300)
		if strings.TrimSpace(string(tc.Arguments)) == "" {
			args = "{}"
		}
		a.log.Toolf("start name=%s id=%s args=%s", tc.Name, tc.ID, args)
		if a.onToolStart != nil {
			a.onToolStart(tc)
		}
		switch {
		case g.consecutive > maxIdenticalToolCalls:
			job.err = fmt.Errorf("skipped %q after %d consecutive calls with identical arguments. Use the previous result, change approach, or give the final answer", tc.Name, maxIdenticalToolCalls)
		case g.denied[key]:
			job.err = errToolDenied
		default:
			run := func() {
				start := time.Now()
				job.result, job.err = a.executeTool(ctx, tc)
				job.took = time.Since(start).Round(time.Millisecond)
			}
			if len(calls) == 1 {
				run()
			} else {
				wg.Go(run)
			}
		}
	}
	wg.Wait()
	// Observers and the transcript see the original proposal order.
	out := make([]toolOutcome, len(calls))
	for i, tc := range calls {
		job := jobs[i]
		if job.key == "" {
			out[i].message = llm.Message{Role: "tool", ToolCallID: tc.ID, Name: tc.Name, Internal: true, Content: "Skipped because the user provided new instructions."}
			continue
		}
		res := job.result
		if job.err != nil {
			if errors.Is(job.err, errToolDenied) {
				g.denied[job.key] = true
			}
			res = llm.ToolResult{ToolCallID: tc.ID, Name: tc.Name, Content: "error: " + job.err.Error(), IsError: true}
		}
		g.recordValidation(res)
		a.log.Toolf("end name=%s id=%s ok=%t took=%s bytes=%d preview=%q", tc.Name, tc.ID, !res.IsError, job.took, len(res.Content), qlog.Preview(res.Content, 200))
		if a.onToolEnd != nil {
			a.onToolEnd(tc, res)
		}
		out[i].message = llm.Message{Role: "tool", Content: res.Content, WebPreview: res.WebPreview, Name: res.Name, ToolCallID: res.ToolCallID, Snapshot: res.Snapshot}
		if !res.IsError {
			out[i].images = res.Images
		}
	}
	return out
}
