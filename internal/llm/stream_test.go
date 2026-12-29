package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestIncrementalCompletion(t *testing.T) {
	for _, provider := range []string{"ollama", "openai", "opencode-go"} {
		t.Run(provider, func(t *testing.T) {
			firstSeen := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct{ Stream bool }
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !req.Stream {
					t.Errorf("streaming request: %+v, %v", req, err)
				}
				if provider == "ollama" {
					w.Header().Set("Content-Type", "application/x-ndjson")
					fmt.Fprintln(w, `{"message":{"content":"first"},"done":false}`)
				} else {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "data: "+`{"choices":[{"delta":{"content":"first"}}]}`+"\r\n\r\n")
				}
				w.(http.Flusher).Flush()
				// The second chunk is unavailable until the consumer displays the first.
				select {
				case <-firstSeen:
				case <-r.Context().Done():
					return
				}
				if provider == "ollama" {
					fmt.Fprintln(w, `{"message":{"content":" second","tool_calls":[{"function":{"name":"read","arguments":{"path":"a"}}}]},"done":false}`)
					fmt.Fprintln(w, `{"done":true,"prompt_eval_count":4,"eval_count":2}`)
				} else {
					for _, chunk := range []string{
						`{"choices":[{"delta":{"content":" second","tool_calls":[{"index":0,"id":"a","function":{"name":"read","arguments":"{\"pa"}}]}}]}`,
						`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"th\":\"a\"}"}}]},"finish_reason":"tool_calls"}]}`,
						`{"choices":[],"usage":{"prompt_tokens":4,"completion_tokens":2}}`,
						"[DONE]",
					} {
						fmt.Fprintf(w, "data: %s\n\n", chunk)
					}
				}
			}))
			defer srv.Close()
			p, _, err := NewProvider(provider, "m", "test", srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var chunks []string
			res, err := p.Complete(ctx, Request{Model: "m"}, func(d string) {
				if len(chunks) == 0 {
					close(firstSeen)
				}
				chunks = append(chunks, d)
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(chunks) != 2 || chunks[0] != "first" || chunks[1] != " second" || res.Message.Content != strings.Join(chunks, "") {
				t.Fatalf("deltas %q, message %q", chunks, res.Message.Content)
			}
			calls := res.Message.ToolCalls
			if len(calls) != 1 || calls[0].Name != "read" || string(calls[0].Arguments) != `{"path":"a"}` {
				t.Fatalf("tool calls %+v", calls)
			}
			if in, ok := res.Usage.KnownInput(); !ok || in != 4 {
				t.Fatalf("usage input %+v", res.Usage)
			}
			if out, ok := res.Usage.KnownOutput(); !ok || out != 2 {
				t.Fatalf("usage %+v", res.Usage)
			}
		})
	}
}

func TestIncompleteStreams(t *testing.T) {
	for _, tt := range []struct{ provider, format, body string }{
		{"openai", "text/event-stream", "data: " + `{"choices":[{"delta":{"content":"partial"}}]}` + "\n\n"},
		{"ollama", "application/x-ndjson", `{"message":{"content":"partial"},"done":false}`},
		{"ollama", "application/x-ndjson", `{"message":{"content":"partial"},"done":false}
{"error":"server busy"}`},
	} {
		t.Run(tt.provider, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				w.Header().Set("Content-Type", tt.format)
				io.WriteString(w, tt.body)
			}))
			defer srv.Close()
			p, _, err := NewProvider(tt.provider, "m", "test", srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			var displayed strings.Builder
			_, err = p.Complete(context.Background(), Request{Model: "m"}, func(d string) { displayed.WriteString(d) })
			if err == nil || displayed.String() != "partial" || requests.Load() != 1 {
				t.Fatalf("error %v, text %q, requests %d", err, displayed.String(), requests.Load())
			}
		})
	}
}

func TestStreamingToolArguments(t *testing.T) {
	for _, api := range []string{"chat", "responses"} {
		t.Run(api, func(t *testing.T) {
			var seen []string
			observe := func(id, name, args string) {
				if id != "a" || name != "generate_svg" {
					t.Fatalf("call %q %q", id, name)
				}
				seen = append(seen, args)
			}
			if api == "chat" {
				_, err := readOpenAIStream(strings.NewReader(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"generate_svg","arguments":"{\"svg\":\"<svg>"}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"</svg>\"}"}}]},"finish_reason":"tool_calls"}]}

`), nil, observe)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				parser := newResponsesEventParser(nil, observe)
				for _, chunk := range []string{
					`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"i","call_id":"a","name":"generate_svg"}}`,
					`{"type":"response.function_call_arguments.delta","item_id":"i","delta":"{\"svg\":\"<svg>"}`,
					`{"type":"response.function_call_arguments.delta","item_id":"i","delta":"</svg>\"}"}`,
				} {
					if _, err := parser.feed([]byte(chunk)); err != nil {
						t.Fatal(err)
					}
				}
			}
			if len(seen) != 2 || seen[0] != `{"svg":"<svg>` || seen[1] != `{"svg":"<svg></svg>"}` {
				t.Fatalf("snapshots: %q", seen)
			}
		})
	}
}
