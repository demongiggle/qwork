package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"strings"

	"github.com/DemonGiggle/qwork/internal/agent"
	"github.com/DemonGiggle/qwork/internal/approval"
	"github.com/DemonGiggle/qwork/internal/llm"
)

// A late answer must not approve the next request. A terminal read cannot
// be interrupted portably, so retire this reader after cancellation.
func terminalApprover(in io.Reader, out io.Writer) agent.ToolApprover {
	reader := bufio.NewReader(in)
	retired := false
	return func(ctx context.Context, call llm.ToolCall) bool {
		if retired || ctx.Err() != nil {
			return false
		}
		code := rand.Text()[:6]
		if _, err := fmt.Fprintf(out, "\nPermission requested for %q\n%s\n%s\nType %s within 90 seconds to allow once, or press Enter to deny: ", call.Name, approval.Access(call.Name), call.Arguments, code); err != nil {
			return false
		}
		answer := make(chan bool, 1)
		go func() { line, err := reader.ReadString('\n'); answer <- err == nil && strings.TrimSpace(line) == code }()
		select {
		case ok := <-answer:
			return ok && ctx.Err() == nil
		case <-ctx.Done():
			retired = true
			return false
		}
	}
}
