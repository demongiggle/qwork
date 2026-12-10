// Package qlog — single debug-log owner for qwork.
//
// Every server-side line goes to stderr (the terminal running `qwork serve`)
// in one well-defined shape so an operator can follow what qwork is doing:
//
//	2026-12-10T12:00:01Z [qwork:http] POST /api/sessions -> 200 (2ms)
//	2026-12-10T12:00:03Z [qwork:chat] start session=abc123 prompt="hello…" history=3 stream=sse
//	2026-12-10T12:00:03Z [qwork:agent] step 1/32 model=llama3.1 msgs=4 tools=3
//	2026-12-10T12:00:04Z [qwork:tool] start name=read id=call_1_1 args={"path":"go.mod"}
//	2026-12-10T12:00:04Z [qwork:tool] end name=read id=call_1_1 ok=true took=3ms bytes=1234
//	2026-12-10T12:00:05Z [qwork:chat] done session=abc123 answer=456chars msgs=6 took=2.1s
//
// Categories (the part after `qwork:`) are fixed:
//
//	server   boot, listen address, provider/model/workdir wiring
//	http     every HTTP request: METHOD path -> status (duration)
//	session  create/list/get/rename/delete
//	chat     one /chat run: start/done/error (prompt/answer are truncated previews)
//	agent    agent loop: run start, per-step model round, finish
//	provider one LLM round trip: model, duration, reply size, tool calls, error
//	tool     one tool execution: name/id, truncated args, ok/took/bytes
//	store    session persistence: save with message count
//
// Rules:
//   - Never log secrets: no api_key, no Authorization header, no full BaseURL
//     query strings. Provider is logged as name+model only.
//   - Prompts, answers, args and tool outputs are truncated previews
//     (see Preview); the full text stays in the session file / SSE stream.
//   - Nil *Logger is silent (CLI path); server always wires stderr.
//   - Thread-safe: concurrent chats serialize their own history, logs interleave.
package qlog

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// Logger writes timestamped `[qwork:category]` lines to out.
// Use New(os.Stderr) in production, Discard() in tests.
type Logger struct {
	mu  sync.Mutex
	out io.Writer
}

// New builds a Logger writing to out (nil -> discard).
func New(out io.Writer) *Logger {
	if out == nil {
		out = io.Discard
	}
	return &Logger{out: out}
}

// Default returns a Logger writing to stderr (what `qwork serve` uses).
func Default() *Logger { return New(os.Stderr) }

// Discard returns a Logger that drops everything (tests / quiet mode).
func Discard() *Logger { return New(io.Discard) }

// SetOutput swaps the destination (e.g. a test buffer).
func (l *Logger) SetOutput(out io.Writer) {
	if l == nil {
		return
	}
	if out == nil {
		out = io.Discard
	}
	l.mu.Lock()
	l.out = out
	l.mu.Unlock()
}

// Printf writes one line: `<utc-rfc3339> [qwork:<category>] <msg>`.
func (l *Logger) Printf(category, format string, args ...any) {
	if l == nil {
		return
	}
	msg := fmt.Sprintf(format, args...)
	line := fmt.Sprintf("%s [qwork:%s] %s\n",
		time.Now().UTC().Format(time.RFC3339), category, msg)
	l.mu.Lock()
	_, _ = io.WriteString(l.out, line)
	l.mu.Unlock()
}

// Serverf logs boot / listen / wiring (category `server`).
func (l *Logger) Serverf(format string, args ...any) { l.Printf("server", format, args...) }

// HTTPf logs one request (category `http`).
func (l *Logger) HTTPf(format string, args ...any) { l.Printf("http", format, args...) }

// Sessionf logs session CRUD (category `session`).
func (l *Logger) Sessionf(format string, args ...any) { l.Printf("session", format, args...) }

// Chatf logs one /chat lifecycle (category `chat`).
func (l *Logger) Chatf(format string, args ...any) { l.Printf("chat", format, args...) }

// Agentf logs the agent loop (category `agent`).
func (l *Logger) Agentf(format string, args ...any) { l.Printf("agent", format, args...) }

// Providerf logs one LLM round trip (category `provider`).
func (l *Logger) Providerf(format string, args ...any) { l.Printf("provider", format, args...) }

// Toolf logs one tool execution (category `tool`).
func (l *Logger) Toolf(format string, args ...any) { l.Printf("tool", format, args...) }

// Storef logs persistence (category `store`).
func (l *Logger) Storef(format string, args ...any) { l.Printf("store", format, args...) }

// Preview collapses s to one line and truncates to max runes.
// Empty -> "(empty)". Newlines/tabs become spaces so one log stays one line.
func Preview(s string, max int) string {
	if max <= 0 {
		max = 120
	}
	r := strings.NewReplacer("\n", " ", "\r", " ", "\t", " ")
	one := strings.TrimSpace(r.Replace(s))
	if one == "" {
		return "(empty)"
	}
	runes := []rune(one)
	if len(runes) > max {
		return string(runes[:max]) + "…"
	}
	return one
}

// PreviewBytes is Preview for a byte count + short text sample.
func PreviewBytes(s string, max int) (bytes int, preview string) {
	return len(s), Preview(s, max)
}
