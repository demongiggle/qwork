package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DemonGiggle/qwork/internal/llm"
)

func TestSteerStreams(t *testing.T) {
	for _, route := range []string{"chat", "follow-up"} {
		t.Run(route, func(t *testing.T) {
			s, err := New(testConfig(), t.TempDir(), "test")
			if err != nil {
				t.Fatal(err)
			}
			sess, err := s.store.Create("test")
			if err != nil {
				t.Fatal(err)
			}
			sess.Messages = []llm.Message{{Role: "user", Content: "initial"}, {Role: "assistant", Content: "reply"}}
			if err := s.store.Save(sess); err != nil {
				t.Fatal(err)
			}
			started, release := make(chan struct{}), make(chan struct{})
			s.settings.providers[0].client = &scriptedFollowUpProvider{step: func(ctx context.Context, req llm.Request, emit llm.StreamCallback) (llm.Response, error) {
				last := req.Messages[len(req.Messages)-1]
				if last.Content == "start" {
					close(started)
					select {
					case <-release:
					case <-ctx.Done():
						return llm.Response{}, ctx.Err()
					}
				}
				answer := "answer to " + last.Content
				emit(answer)
				return llm.Response{Message: llm.Message{Role: "assistant", Content: answer}}, nil
			}}
			ts := httptest.NewServer(s.Handler())
			defer ts.Close()
			client := ts.Client()
			client.Timeout = 5 * time.Second
			base := ts.URL + "/api/sessions/"
			req, err := http.NewRequest("POST", base+sess.ID+"/"+route, strings.NewReader(`{"index":1,"prompt":"start"}`))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Accept", "text/event-stream")
			req.Header.Set("Content-Type", "application/json")
			res, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			token := res.Header.Get("X-Qwork-Run")
			if token == "" {
				t.Fatal("missing run token", res.Status)
			}
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("provider did not start")
			}
			steer := func(id, prompt string, want int) {
				t.Helper()
				body := fmt.Sprintf(`{"run":%q,"prompt":%q}`, token, prompt)
				r, err := client.Post(base+id+"/steer", "application/json", strings.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				defer r.Body.Close()
				if r.StatusCode != want {
					t.Fatalf("steer status %d, want %d", r.StatusCode, want)
				}
			}
			steer("another", "wrong session", 409)
			steer(sess.ID, " ", 400)
			steer(sess.ID, "first", 202)
			steer(sess.ID, "second", 202)
			close(release)
			data, err := io.ReadAll(res.Body)
			if err != nil || !strings.Contains(string(data), "answer to second") {
				t.Fatal(err, string(data))
			}
			steer(sess.ID, "late", 409)
			saved, err := s.store.Get(sess.ID)
			if err != nil {
				t.Fatal(err)
			}
			msgs := saved.Messages
			if route == "follow-up" {
				branches, err := s.store.Branches(sess.ID)
				if err != nil || len(branches) != 1 || len(msgs) != 2 {
					t.Fatal(err, branches, msgs)
				}
				msgs = branches[0].Turns[0].Messages
			}
			if len(msgs) < 3 || msgs[len(msgs)-3].Content != "first" || msgs[len(msgs)-2].Content != "second" || msgs[len(msgs)-1].Content != "answer to second" {
				t.Fatal(msgs)
			}
		})
	}
}
