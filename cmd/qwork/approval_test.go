package main

import (
	"bytes"
	"context"
	"io"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DemonGiggle/qwork/internal/llm"
)

func TestTerminalApprover(t *testing.T) {
	tc := llm.ToolCall{Name: "download_file", Arguments: []byte(`{"url":"https://example.org/a","file":"a.pdf"}`)}
	var out bytes.Buffer
	read, write := io.Pipe()
	defer read.Close()
	defer write.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	response := func() string {
		match := regexp.MustCompile("Type ([a-zA-Z0-9]{6}) within").FindStringSubmatch(out.String())
		if len(match) != 2 || !strings.Contains(out.String(), "GET") || !strings.Contains(out.String(), "a.pdf") {
			t.Fatal("missing review information")
		}
		return match[1]
	}
	// Supply terminal input only after the review text has been written.
	answers := make(chan string, 1)
	go func() {
		for code := range answers {
			io.WriteString(write, code+"\n")
		}
	}()
	defer close(answers)
	var previous string
	for i := 0; i < 2; i++ {
		out.Reset()
		approve := terminalApprover(read, writerFunc(func(b []byte) (int, error) {
			n, _ := out.Write(b)
			code := response()
			if i == 0 {
				previous = code
			}
			answers <- previous
			return n, nil
		}))
		if got := approve(ctx, tc); got != (i == 0) {
			t.Fatal("incorrect decision", got)
		}
	}
	expired, stop := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer stop()
	if terminalApprover(read, io.Discard)(expired, tc) {
		t.Fatal("expired approval accepted")
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }
