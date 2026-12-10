package qlog

import (
	"bytes"
	"strings"
	"testing"
)

func TestPrintfFormat(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf)
	l.Chatf("start session=%s prompt=%q", "abc", "hi")
	out := buf.String()
	if !strings.Contains(out, "[qwork:chat]") {
		t.Fatalf("missing category: %q", out)
	}
	if !strings.Contains(out, "session=abc") {
		t.Fatalf("missing fields: %q", out)
	}
}

func TestNilLoggerSilent(t *testing.T) {
	var l *Logger
	// Must not panic.
	l.Printf("chat", "hi")
	l.Serverf("hi")
	l.HTTPf("hi")
	l.Sessionf("hi")
	l.Chatf("hi")
	l.Agentf("hi")
	l.Providerf("hi")
	l.Toolf("hi")
	l.Storef("hi")
}

func TestPreview(t *testing.T) {
	if got := Preview("", 10); got != "(empty)" {
		t.Fatalf("empty = %q", got)
	}
	if got := Preview("a\nb\tc", 10); strings.Contains(got, "\n") || strings.Contains(got, "\t") {
		t.Fatalf("not single-line: %q", got)
	}
	if got := Preview("0123456789ABC", 10); !strings.HasSuffix(got, "…") {
		t.Fatalf("not truncated: %q", got)
	}
}
