// Package server — localhost HTTP front for qwork.
//
// Single binary = http server + agent loop + tools + provider.
// Browser is a thin client over localhost; all computation stays local.
//
// Portable per docs/constitution.md:
//   - workdir = cwd (or explicit -root); sessions live in ./.qwork/sessions/.
//   - config only from ./qwork.toml (or explicit -config).
//   - no home-dir, no global state. Server mkdir -p's .qwork on boot.
//
// Routes (same origin, no auth — localhost only by default):
//
//	GET  /                            web UI (embedded)
//	GET  /app.js /style.css           static assets (embedded)
//	GET  /api/health                  {ok, version, provider, model}
//	GET  /api/config                  public config (no api_key)
//	GET  /api/sessions                list summaries (newest first)
//	POST /api/sessions                create {title?}
//	GET  /api/sessions/{id}            full session with messages
//	DELETE /api/sessions/{id}          delete (idempotent-ish; 404 if missing)
//	POST /api/sessions/{id}/rename     {title} -> renamed session
//	POST /api/sessions/{id}/chat       {prompt} -> SSE stream or JSON
//
// Chat streaming: when the client sends Accept: text/event-stream,
// the server replies with SSE events:
//
//	event: delta      {"delta":"..."}
//	event: tool_start {"name":"read","args":{...}}
//	event: tool_end   {"name":"read","ok":true}
//	event: done       {"id":..,"title":..,"messages":[...]}
//	event: error      {"error":"..."}
//
// Otherwise (Accept: application/json or ?stream=0) it returns the
// same done-payload as plain JSON after the run completes.
package server

import (
	"context"
	embed "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/DemonGiggle/qwork/internal/agent"
	"github.com/DemonGiggle/qwork/internal/config"
	"github.com/DemonGiggle/qwork/internal/llm"
	"github.com/DemonGiggle/qwork/internal/sessions"
	"github.com/DemonGiggle/qwork/internal/tools"
)

//go:embed web/index.html web/app.js web/style.css
var webFS embed.FS

// Server owns the localhost HTTP front.
type Server struct {
	cfg      config.Config
	workRoot string
	version  string

	provider llm.Provider
	model    string
	tools    *tools.Registry
	store    *sessions.Store

	mu    sync.Mutex // guards locks map + provider/model/tools (read-mostly after New)
	locks map[string]*sync.Mutex

	mux *http.ServeMux
}

// New builds a server. workRoot "" means "." (cwd).
// It resolves the provider, tools (rooted at workRoot) and the
// session store, and mkdir -p's .qwork/sessions up front.
func New(cfg config.Config, workRoot, version string) (*Server, error) {
	if strings.TrimSpace(workRoot) == "" {
		workRoot = "."
	}
	if strings.TrimSpace(version) == "" {
		version = "dev"
	}
	prov, model, err := llm.NewProviderWithThinking(cfg.Provider.Name, cfg.Provider.Model, cfg.Provider.APIKey, cfg.Provider.BaseURL, cfg.Provider.ThinkingLevel)
	if err != nil {
		return nil, err
	}
	reg, err := tools.New(workRoot)
	if err != nil {
		return nil, err
	}
	store, err := sessions.NewStore(workRoot)
	if err != nil {
		return nil, err
	}
	// Constitution: .qwork/ is created on first need; server boot counts
	// as first need. Missing dir must never be a boot error.
	if err := ensureWorkdirs(store); err != nil {
		return nil, err
	}
	s := &Server{
		cfg: cfg, workRoot: workRoot, version: version,
		provider: prov, model: model, tools: reg, store: store,
		locks: map[string]*sync.Mutex{},
		mux:   http.NewServeMux(),
	}
	s.routes()
	return s, nil
}

func ensureWorkdirs(store *sessions.Store) error {
	// Create sessions dir eagerly so a fresh portable dir Just Works.
	// Store.Save would MkdirAll on first write; doing it here makes
	// "open browser -> empty list" work before any chat exists.
	return os.MkdirAll(store.Dir(), 0o755)
}

func mkDirAll(dir string) error { return os.MkdirAll(dir, 0o755) }

// Handler returns the HTTP handler (for net/http and tests).
func (s *Server) Handler() http.Handler { return s.mux }

// Version returns the injected build version.
func (s *Server) Version() string { return s.version }

// lockFor serializes concurrent chats on the same session.
func (s *Server) lockFor(id string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m, ok := s.locks[id]; ok {
		return m
	}
	m := &sync.Mutex{}
	s.locks[id] = m
	return m
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func (s *Server) routes() {
	// Plain patterns (no method prefix) to avoid Go 1.22+ ServeMux
	// method/path specificity panics. Methods are checked inside handlers.
	s.mux.HandleFunc("/", s.handleIndex)
	s.mux.HandleFunc("/app.js", s.serveFile("web/app.js", "text/javascript; charset=utf-8"))
	s.mux.HandleFunc("/style.css", s.serveFile("web/style.css", "text/css; charset=utf-8"))
	s.mux.HandleFunc("/api/health", s.handleHealth)
	s.mux.HandleFunc("/api/config", s.handlePublicConfig)
	s.mux.HandleFunc("/api/sessions", s.handleSessions)
	// Prefix route for /api/sessions/{id}[...].
	s.mux.HandleFunc("/api/sessions/", s.handleSessionSub)
}

func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleList(w, r)
	case http.MethodPost:
		s.handleCreate(w, r)
	default:
		writeErr(w, 405, fmt.Errorf("method not allowed"))
	}
}

func (s *Server) serveFile(name, ctype string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := webFS.ReadFile(name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", ctype)
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(data)
	}
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	data, err := webFS.ReadFile("web/index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{
		"ok": true, "version": s.version,
		"provider": s.provider.Name(), "model": s.model,
		"thinking_level": s.cfg.Provider.ThinkingLevel,
		"time":           time.Now().Format(time.RFC3339),
	})
}

func (s *Server) handlePublicConfig(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{
		"listen":    s.cfg.Server.Listen,
		"max_steps": s.cfg.Agent.MaxSteps,
		"provider":  s.provider.Name(), "model": s.model,
		"thinking_level": s.cfg.Provider.ThinkingLevel,
	})
}

func (s *Server) handleList(w http.ResponseWriter, _ *http.Request) {
	list, err := s.store.List()
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if list == nil {
		list = []sessions.Summary{}
	}
	writeJSON(w, 200, list)
}

func (s *Server) handleCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title string `json:"title"`
	}
	if r.Body != nil {
		data, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if len(data) > 0 {
			_ = json.Unmarshal(data, &body)
		}
	}
	if strings.TrimSpace(body.Title) == "" {
		body.Title = "New chat"
	}
	sess, err := s.store.Create(body.Title)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, sess)
}

// handleSessionSub dispatches /api/sessions/{id}[...].
func (s *Server) handleSessionSub(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/sessions/")
	if rest == "" || strings.Contains(rest, "/") && !strings.HasSuffix(rest, "/chat") && !strings.HasSuffix(rest, "/rename") {
		http.NotFound(w, r)
		return
	}
	// /api/sessions/{id}/chat
	if strings.HasSuffix(rest, "/chat") {
		id := strings.TrimSuffix(rest, "/chat")
		id = strings.TrimSuffix(id, "/")
		if r.Method != http.MethodPost {
			writeErr(w, 405, fmt.Errorf("method not allowed"))
			return
		}
		s.handleChat(w, r, id)
		return
	}
	// /api/sessions/{id}/rename
	if strings.HasSuffix(rest, "/rename") {
		id := strings.TrimSuffix(rest, "/rename")
		id = strings.TrimSuffix(id, "/")
		if r.Method != http.MethodPost {
			writeErr(w, 405, fmt.Errorf("method not allowed"))
			return
		}
		s.handleRename(w, r, id)
		return
	}
	// /api/sessions/{id}
	id := rest
	switch r.Method {
	case http.MethodGet:
		sess, err := s.store.Get(id)
		if err != nil {
			writeErr(w, 404, err)
			return
		}
		writeJSON(w, 200, sess)
	case http.MethodDelete:
		if err := sessions.ValidateID(id); err != nil {
			writeErr(w, 400, err)
			return
		}
		if _, err := s.store.Get(id); err != nil {
			writeErr(w, 404, err)
			return
		}
		if err := s.store.Delete(id); err != nil {
			writeErr(w, 500, err)
			return
		}
		writeJSON(w, 200, map[string]string{"deleted": id})
	default:
		writeErr(w, 405, fmt.Errorf("method not allowed"))
	}
}

func (s *Server) handleRename(w http.ResponseWriter, r *http.Request, id string) {
	var body struct {
		Title string `json:"title"`
	}
	data, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	_ = json.Unmarshal(data, &body)
	sess, err := s.store.Rename(id, body.Title)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeErr(w, 404, err)
			return
		}
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, sess)
}

// chatRequest is the POST body for /chat.
type chatRequest struct {
	Prompt string `json:"prompt"`
}

func wantsSSE(r *http.Request) bool {
	if r.URL.Query().Get("stream") == "0" {
		return false
	}
	accept := r.Header.Get("Accept")
	return strings.Contains(accept, "text/event-stream")
}

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request, id string) {
	if err := sessions.ValidateID(id); err != nil {
		writeErr(w, 400, err)
		return
	}
	data, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	var body chatRequest
	if err := json.Unmarshal(data, &body); err != nil {
		writeErr(w, 400, fmt.Errorf("bad JSON: %w", err))
		return
	}
	if strings.TrimSpace(body.Prompt) == "" {
		writeErr(w, 400, fmt.Errorf("prompt is required"))
		return
	}

	// Serialize chats on the same session so history can't interleave.
	lk := s.lockFor(id)
	lk.Lock()
	defer lk.Unlock()

	sess, err := s.store.Get(id)
	if err != nil {
		writeErr(w, 404, err)
		return
	}

	// Auto-title the first turn so the sidebar is useful.
	if sess.Title == "New chat" {
		sess.Title = sessions.DefaultTitle(body.Prompt)
	}
	sess.Messages = append(sess.Messages, llm.Message{Role: "user", Content: body.Prompt})
	sessions.Touch(sess)
	if err := s.store.Save(sess); err != nil {
		writeErr(w, 500, err)
		return
	}

	if wantsSSE(r) {
		s.runChatSSE(w, r, sess)
		return
	}
	final, runErr := s.runAgent(r.Context(), sess)
	if runErr != nil {
		// Persist the user prompt even on failure; assistant turn is absent.
		writeErr(w, 500, runErr)
		return
	}
	_ = final
	updated, err := s.store.Get(sess.ID)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, updated)
}

// runAgent executes one prompt against stored history and persists the result.
// sess.Messages must end with the new user prompt (already saved).
// The agent re-appends the prompt itself, so we hand it history *before*
// that last message to avoid duplication.
func (s *Server) runAgent(ctx context.Context, sess *sessions.Session) (string, error) {
	if len(sess.Messages) == 0 {
		return "", fmt.Errorf("empty session")
	}
	history := make([]llm.Message, 0, len(sess.Messages))
	history = append(history, sess.Messages[:len(sess.Messages)-1]...)
	userPrompt := sess.Messages[len(sess.Messages)-1].Content
	ag := agent.NewWithDefaultSystem(s.provider, s.model, s.tools, nil, s.cfg.Agent.MaxSteps)
	ag.SetHistory(history)
	final, err := ag.Run(ctx, userPrompt)
	if err != nil {
		return "", err
	}
	// Persist agent's full transcript (drops the synthetic system message).
	msgs := withoutLeadingSystem(ag.Messages())
	sess.Messages = msgs
	sessions.Touch(sess)
	if err := s.store.Save(sess); err != nil {
		return "", err
	}
	return final, nil
}

// withoutLeadingSystem strips the agent's synthetic system message so the
// stored transcript starts at the first user turn.
func withoutLeadingSystem(msgs []llm.Message) []llm.Message {
	if len(msgs) > 0 && msgs[0].Role == "system" {
		msgs = msgs[1:]
	}
	return msgs
}

// runChatSSE runs the agent while streaming deltas + tool events as SSE,
// then emits a final done-payload with the full transcript.
// Note: Run appends the user prompt again (history already contains it),
// so we de-dup by popping the last stored user message before SetHistory.
func (s *Server) runChatSSE(w http.ResponseWriter, r *http.Request, sess *sessions.Session) {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	fl, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, 500, fmt.Errorf("streaming not supported"))
		return
	}

	send := func(event string, v any) bool {
		data, err := json.Marshal(v)
		if err != nil {
			return false
		}
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, string(data))
		fl.Flush()
		return true
	}

	// Build history without duplicating the just-saved user message:
	// sess.Messages ends with the new user prompt; agent.Run will append
	// it again, so hand the agent everything *before* it.
	history := make([]llm.Message, 0, len(sess.Messages))
	if len(sess.Messages) > 0 {
		history = append(history, sess.Messages[:len(sess.Messages)-1]...)
	}
	userPrompt := sess.Messages[len(sess.Messages)-1].Content

	// Stream provider text deltas straight to the client.
	// The agent forwards provider onText to its out Writer, so we give
	// it a writer that emits SSE delta events. Tool boundaries come
	// from the observer below.
	deltaWriter := &sseDeltaWriter{send: func(d string) {
		_ = send("delta", map[string]string{"delta": d})
		select {
		case <-r.Context().Done():
		default:
		}
	}}
	ag := agent.NewWithDefaultSystem(s.provider, s.model, s.tools, deltaWriter, s.cfg.Agent.MaxSteps)
	ag.SetHistory(history)
	ag.SetToolObserver(
		func(tc llm.ToolCall) {
			_ = send("tool_start", map[string]any{"name": tc.Name, "id": tc.ID, "args": string(tc.Arguments)})
		},
		func(tc llm.ToolCall, res llm.ToolResult) {
			_ = send("tool_end", map[string]any{"name": tc.Name, "id": tc.ID, "ok": !res.IsError})
		},
	)

	final, err := ag.Run(r.Context(), userPrompt)
	if err != nil {
		// Keep the user prompt; report the error as an event (not HTTP 500,
		// since headers are already sent as 200 SSE).
		_ = send("error", map[string]string{"error": err.Error()})
		return
	}
	msgs := withoutLeadingSystem(ag.Messages())
	sess.Messages = msgs
	_ = final
	sessions.Touch(sess)
	if err := s.store.Save(sess); err != nil {
		_ = send("error", map[string]string{"error": err.Error()})
		return
	}
	_ = send("done", sess)
}

// sseDeltaWriter adapts provider onText deltas (via agent's io.Writer)
// into SSE delta events.
type sseDeltaWriter struct {
	send func(string)
}

func (w *sseDeltaWriter) Write(p []byte) (int, error) {
	if w.send != nil && len(p) > 0 {
		w.send(string(p))
	}
	return len(p), nil
}
