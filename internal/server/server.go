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
//	GET  /api/sessions                list summaries (pinned first)
//	POST /api/sessions                create {title?}
//	GET  /api/sessions/{id}            full session with messages
//	GET  /api/sessions/{id}/raw        debug export (session + provider/model/thinking, system prompt, tool schemas)
//	DELETE /api/sessions/{id}          delete session + workspace/{id}/ + tmp/{id}/ (404 missing, 409 running or pinned)
//	POST /api/sessions/{id}/pin        {pinned} -> set pin state
//	POST /api/sessions/{id}/rename     {title} -> renamed session
//	POST /api/sessions/{id}/chat       {prompt} -> SSE stream or JSON
//	POST /api/sessions/{id}/steer      update a streaming run
//	POST /api/sessions/{id}/cancel     cancel the running chat (404 if idle)
//	GET  /api/sessions/{id}/media/...  serve browser media from workspace/{id}/
//	GET  /api/sessions/{id}/files/...  download regular files from workspace/{id}/
//
// Chat streaming: when the client sends Accept: text/event-stream,
// the server replies with SSE events:
//
//	event: delta      {"delta":"..."}
//	event: svg_preview {"id":"...","svg":"..."}
//	event: tool_start {"name":"read","args":{...}}
//	event: tool_end   {"name":"read","ok":true,"content":"..."}
//	event: done       {"id":..,"title":..,"messages":[...]}
//	event: cancelled  {"id":..,"title":..,"messages":[...]}  # partial transcript after cancel
//	event: error      {"error":"..."}
//
// Otherwise (Accept: application/json or ?stream=0) it returns the
// same done-payload as plain JSON after the run completes.
package server

import (
	"context"
	embed "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/DemonGiggle/qwork/internal/agent"
	"github.com/DemonGiggle/qwork/internal/config"
	"github.com/DemonGiggle/qwork/internal/llm"
	"github.com/DemonGiggle/qwork/internal/qlog"
	"github.com/DemonGiggle/qwork/internal/sessions"
	"github.com/DemonGiggle/qwork/internal/tools"
	"github.com/DemonGiggle/qwork/internal/update"
	"github.com/DemonGiggle/qwork/internal/vault"
)

//go:embed web
var webFS embed.FS

// The CLI displays plain text. Only web chats advertise rich reply formats.
const webSystem = agent.DefaultSystem + `
In web replies, present the primary result inline whenever possible so the user can see and use it without leaving the chat. Never give only a download link when a meaningful inline presentation is possible, unless the user explicitly asks for a file only.
- Use web_fetch to read public PDFs. The tool displays a PDF card automatically. Never put a remote URL in an iframe, embed or object in a widget.
- For widgets, interactive visualizations, charts, dashboards, calculators, simulations, and embedded HTML, put the working result directly in your reply. The opening fence must say widget. Reserve html fences for source code examples. Follow this exact format:
` + "```widget\n" + `<button onclick="this.textContent='Done'">Try it</button>
` + "```\n" + `Use self-contained HTML, inline CSS and JavaScript. Label controls. The sandbox blocks network requests. Fetch any required data with tools first and embed it in the widget. Do not offer live network refresh.
- Use a fenced mermaid block for diagrams and flowcharts. Use Markdown for tables and formatted text, and ordinary code fences for code examples.
- Embed workspace images, video, or audio with ![description](filename.ext). Use an ordinary link for remote media. generate_image and generate_svg results are displayed automatically with a download link. Never embed them yourself.
- When a file is requested or useful, include a download link alongside the inline result. For large files or formats the chat cannot display, show a meaningful preview or summary. Use a normal Markdown link with the workspace-relative path (do not prefix it with workspace/), e.g. [report.csv](report.csv). Use angle brackets around paths with spaces, e.g. [slides.pdf](<my slides.pdf>).
Before sending, check that the user can see and use the primary result directly in the chat whenever possible.

Save finished files requested by the user with create_artifact. Give each a clear title and a description explaining its purpose and contents. Keep drafts, scratch work and source uploads out of Vault unless specifically requested. Never save secrets. When revising a deliverable, edit its original file in place. Vault saves changed linked files when the turn finishes. Use save_artifact_version with the latest artifact_id and token to supply a specific change note. Do not call create_artifact again for an existing deliverable. Tell the user the saved title. Keep internal tokens out of replies.`

// Server owns the localhost HTTP front.
type Server struct {
	vault    *vault.Store
	cfg      config.Config
	workRoot string
	version  string
	updates  *update.Manager

	settings *webSettings
	tools    *tools.Registry
	store    *sessions.Store

	// Debug log: every request, session op, chat and agent step goes here
	// (stderr when serving; discard in quiet/tests via NewWithLogger(nil)).
	log *qlog.Logger

	mu    sync.Mutex // guards locks + active maps (read-mostly after New otherwise)
	locks map[string]*sync.Mutex
	// active tracks the cancel func of the in-flight chat per session.
	// Only one run per session at a time; a second POST /chat gets 409.
	active          map[string]context.CancelFunc
	steering        map[string]steerRun
	activeFollowUps map[string]int
	deleting        map[string]bool
	approvals       map[string]*toolApproval
	imageGrants     map[string]bool // In-memory per chat, shared with its follow-ups.

	officePath string
	officeBusy sync.Mutex
	mux        *http.ServeMux
}

// New builds a server. workRoot "" means "." (cwd).
// It resolves the provider, tools (using workspace/, tmp/, and tools/ under workRoot) and the
// session store, and mkdir -p's .qwork/sessions up front.
// Logs to stderr (see NewWithLogger to override).
func New(cfg config.Config, workRoot, version string) (*Server, error) {
	return NewWithLogger(cfg, workRoot, version, qlog.Default())
}

// NewWithLogger is New with an explicit debug logger.
// Nil log means silent (tests / quiet mode).
func NewWithLogger(cfg config.Config, workRoot, version string, log *qlog.Logger) (*Server, error) {
	if log == nil {
		log = qlog.Discard()
	}
	if strings.TrimSpace(workRoot) == "" {
		workRoot = "."
	}
	if strings.TrimSpace(version) == "" {
		version = "dev"
	}
	reg, err := tools.New(workRoot)
	if err != nil {
		return nil, err
	}
	if err := reg.CheckPrivatePaths(cfg); err != nil {
		return nil, err
	}
	reg.ConfigureImages(cfg.ImageGen)
	store, err := sessions.NewStore(workRoot)
	if err != nil {
		return nil, err
	}
	// Constitution: .qwork/ is created on first need; server boot counts
	// as first need. Missing dir must never be a boot error.
	if err := ensureWorkdirs(store); err != nil {
		return nil, err
	}
	settings, err := newWebSettings(cfg, filepath.Join(filepath.Dir(store.Dir()), "selection.json"))
	if err != nil {
		return nil, err
	}
	reg.CheckDocument = func(path string) error {
		settings.catalogMu.RLock()
		defer settings.catalogMu.RUnlock()
		return settings.config.CheckPrivatePaths(path)
	}
	s := &Server{
		cfg: cfg, workRoot: workRoot, version: version, updates: update.New(version),
		settings: settings, tools: reg, store: store,
		log:             log,
		locks:           map[string]*sync.Mutex{},
		active:          map[string]context.CancelFunc{},
		activeFollowUps: map[string]int{},
		steering:        map[string]steerRun{},
		deleting:        map[string]bool{},
		officePath:      libreOfficePath(),
		mux:             http.NewServeMux(),
	}
	s.vault, err = vault.New(workRoot)
	if err != nil {
		return nil, err
	}
	if err = s.migrateVault(); err != nil {
		return nil, err
	}
	s.routes()
	current := settings.snapshot()
	think := current.ThinkingLevel
	if think == "" {
		think = "default"
	}
	s.log.Serverf("init version=%s workdir=%s sessions=%s provider=%s model=%s thinking=%s maxsteps=%d listen=%s",
		version, workRoot, store.Dir(), current.Provider, current.Model, think, cfg.Agent.MaxSteps, cfg.Server.Listen)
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
// It wraps the mux with request logging so every hit shows on stderr:
// `[qwork:http] POST /api/sessions -> 200 (2ms)`.
func (s *Server) Handler() http.Handler {
	return s.loggingMiddleware(http.NewCrossOriginProtection().Handler(s.mux))
}

// SetLogger swaps the debug logger (nil = silent).
func (s *Server) SetLogger(l *qlog.Logger) { s.log = l }

// statusRecorder captures the status code for request logging.
// Plain version intentionally does NOT implement http.Flusher so the
// SSE Flusher check in runChatSSE stays honest (see loggingMiddleware).
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = 200
	}
	return r.ResponseWriter.Write(b)
}

// loggingMiddleware logs one `[qwork:http]` line per request.
func (s *Server) loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		// Preserve http.Flusher (needed for SSE) only when the underlying
		// writer actually supports it; otherwise a wrapper that always
		// implements Flush would hide the unsupported case.
		var rec *statusRecorder
		var rw http.ResponseWriter = w
		if _, ok := w.(http.Flusher); ok {
			fr := &flushRecorder{statusRecorder{ResponseWriter: w}}
			rec = &fr.statusRecorder
			rw = fr
		} else {
			rec = &statusRecorder{ResponseWriter: w}
			rw = rec
		}
		next.ServeHTTP(rw, r)
		status := rec.status
		if status == 0 {
			status = 200
		}
		path := r.URL.Path
		if r.URL.RawQuery != "" {
			path += "?" + r.URL.RawQuery
		}
		s.log.HTTPf("%s %s -> %d (%s)", r.Method, path, status, time.Since(start).Round(time.Millisecond))
	})
}

// flushRecorder is a statusRecorder that also forwards Flush.
// Only used when the underlying writer supports http.Flusher.
type flushRecorder struct {
	statusRecorder
}

func (r *flushRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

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

// sseKeepaliveInterval controls how often SSE streams emit ": keepalive"
// comments during long silent tool calls or model reasoning steps.
// Package var so tests can shrink it.
var sseKeepaliveInterval = 15 * time.Second

// isCancelErr reports a context-cancellation failure (client abort or POST /cancel).
// Provider timeouts (context.DeadlineExceeded) are NOT user cancellations and
// should surface as real errors rather than "Cancelled".
func isCancelErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return true
	}
	return strings.Contains(err.Error(), "context canceled")
}

// tryStart registers a run; false means a chat is already in flight (caller must 409).
func (s *Server) tryStart(id string, cancel context.CancelFunc) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.active[id]; ok {
		return false
	}
	s.active[id] = cancel
	return true
}

// finishRun clears the in-flight marker (idempotent).
func (s *Server) finishRun(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.active, id)
}

// isActive reports whether a chat is currently running.
func (s *Server) isActive(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.active[id]
	return ok
}

// cancelRun asks the in-flight chat to stop; false = nothing to cancel.
func (s *Server) cancelRun(id string) bool {
	s.mu.Lock()
	cancel, ok := s.active[id]
	s.mu.Unlock()
	if !ok || cancel == nil {
		return false
	}
	cancel()
	return true
}

func (s *Server) beginFollowUp(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deleting[id] {
		return false
	}
	if s.activeFollowUps == nil {
		s.activeFollowUps = map[string]int{}
	}
	s.activeFollowUps[id]++
	return true
}

func (s *Server) endFollowUp(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeFollowUps[id] <= 1 {
		delete(s.activeFollowUps, id)
		return
	}
	s.activeFollowUps[id]--
}

func (s *Server) beginDelete(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeFollowUps[id] > 0 || s.deleting[id] {
		return false
	}
	if s.deleting == nil {
		s.deleting = map[string]bool{}
	}
	s.deleting[id] = true
	return true
}

func (s *Server) endDelete(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.deleting, id)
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
	s.vaultRoutes()
	s.achievementRoutes()
	// Plain patterns (no method prefix) to avoid Go 1.22+ ServeMux
	// method/path specificity panics. Methods are checked inside handlers.
	s.mux.HandleFunc("/", withPolicy(pagePolicy, s.handleIndex))
	s.mux.HandleFunc("/widget.html", withPolicy(widgetPolicy, s.serveFile("web/widget.html", "text/html; charset=utf-8")))
	s.mux.HandleFunc("/api/web-preview/", s.tools.ServeWebPreview)
	s.mux.HandleFunc("/web-preview.js", s.serveFile("web/web-preview.js", "text/javascript; charset=utf-8"))
	s.mux.HandleFunc("/app.js", s.serveFile("web/app.js", "text/javascript; charset=utf-8"))
	s.mux.HandleFunc("/markdown-it-15.0.3.min.js", s.serveFile("web/vendor/markdown-it-15.0.3.min.js", "text/javascript; charset=utf-8"))
	s.mux.HandleFunc("/followup.js", s.serveFile("web/followup.js", "text/javascript; charset=utf-8"))
	s.mux.HandleFunc("/providers.js", s.serveFile("web/providers.js", "text/javascript; charset=utf-8"))
	s.mux.HandleFunc("/picker.js", s.serveFile("web/picker.js", "text/javascript; charset=utf-8"))
	s.mux.HandleFunc("/rich.js", s.serveFile("web/rich.js", "text/javascript; charset=utf-8"))
	katex, err := fs.Sub(webFS, "web/vendor/katex")
	if err != nil {
		panic(err)
	}
	s.mux.Handle("/katex/", http.StripPrefix("/katex/", http.FileServerFS(katex)))
	for _, name := range []string{"katex-0.19.1.min.js", "mermaid-12.4.1.min.js", "xlsx-0.20.3.js", "ironcalc-0.9.1/wasm.js", "ironcalc-0.9.1/snippets/ironcalc_base-2500202885b2b58f/inline0.js", "mammoth-1.13.1.js", "purify-3.5.1.js", "pdf-6.5.438.mjs", "pdf.worker-6.5.438.mjs"} {
		s.mux.HandleFunc("/"+name, compressedScript(name))
	}
	s.mux.HandleFunc("/ironcalc-0.9.1/wasm_bg.wasm", compressedScript("ironcalc-0.9.1/wasm_bg.wasm"))
	for _, name := range []string{"viewer.js", "office-worker.js", "diagram.js", "sheet-drawings.js", "word-view.js"} {
		s.mux.HandleFunc("/"+name, s.serveFile("web/"+name, "text/javascript; charset=utf-8"))
	}
	s.mux.HandleFunc("/palettes.js", s.serveFile("web/vendor/themes.js", "text/javascript; charset=utf-8"))
	s.mux.HandleFunc("/themes.js", s.serveFile("web/themes.js", "text/javascript; charset=utf-8"))
	s.mux.HandleFunc("/style.css", s.serveFile("web/style.css", "text/css; charset=utf-8"))
	s.mux.HandleFunc("GET /api/update/status", s.handleUpdate)
	s.mux.HandleFunc("POST /api/update/automatic", s.handleUpdate)
	s.mux.HandleFunc("POST /api/update/channel", s.handleUpdate)
	s.mux.HandleFunc("POST /api/update/check", s.handleUpdate)
	s.mux.HandleFunc("POST /api/update/install", s.handleUpdate)
	s.mux.HandleFunc("/api/health", s.handleHealth)
	s.mux.HandleFunc("HEAD /api/preview/docx", s.handleDOCXPreview)
	s.mux.HandleFunc("POST /api/preview/docx", s.handleDOCXPreview)
	s.mux.HandleFunc("/api/config", s.handlePublicConfig)
	for _, pattern := range []string{"GET /api/provider-types", "GET /api/providers", "POST /api/providers", "PUT /api/providers/{id}", "DELETE /api/providers/{id}", "POST /api/providers/test"} {
		s.mux.HandleFunc(pattern, s.manageProviders)
	}
	s.mux.HandleFunc("GET /api/chatgpt/status", s.chatGPTStatus)
	s.mux.HandleFunc("POST /api/chatgpt/login", s.loginChatGPT)
	s.mux.HandleFunc("POST /api/chatgpt/logout", s.logoutChatGPT)
	s.mux.HandleFunc("GET /api/providers/{provider}/models", s.handleProviderModels)
	s.mux.HandleFunc("GET /api/context", s.handleContext)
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
		if strings.HasPrefix(ctype, "text/javascript") {
			setScriptPolicy(w, name)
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
	choice := s.settings.snapshot()
	writeJSON(w, 200, map[string]any{
		"ok": true, "version": s.version, "image_generation": s.activeImage(choice.Image),
		"provider": choice.Provider, "model": choice.Model,
		"thinking_level": choice.ThinkingLevel,
		"time":           time.Now().Format(time.RFC3339),
	})
}

func (s *Server) handleList(w http.ResponseWriter, _ *http.Request) {
	list, err := s.store.List()
	if err != nil {
		s.log.Sessionf("list error err=%v", err)
		writeErr(w, 500, err)
		return
	}
	if list == nil {
		list = []sessions.Summary{}
	}
	s.log.Sessionf("list n=%d", len(list))
	writeJSON(w, 200, list)
}

func (s *Server) handleCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ModelChoice *selection `json:"model_choice"`
		Title       string     `json:"title"`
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
	var sess *sessions.Session
	err := s.settings.initializeChat(r.Context(), "", body.ModelChoice, func() (string, error) {
		var e error
		sess, e = s.store.Create(body.Title)
		if e != nil {
			return "", &statusError{500, e}
		}
		return sess.ID, nil
	})
	if err != nil {
		if sess != nil {
			_ = s.store.Delete(sess.ID)
		}
		writeChoiceError(w, err)
		return
	}
	if _, err := s.tools.ForSession(sess.ID); err != nil {
		_ = s.store.Delete(sess.ID)
		_ = s.settings.forgetChat(sess.ID)
		s.log.Sessionf("create workspace error id=%s err=%v", sess.ID, err)
		writeErr(w, 500, err)
		return
	}
	s.log.Sessionf("create id=%s title=%q", sess.ID, qlog.Preview(sess.Title, 80))
	writeJSON(w, 200, sess.PublicView())
}

// handleSessionSub dispatches /api/sessions/{id}[...].
func (s *Server) handleSessionSub(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/sessions/")
	id, sub, hasSub := strings.Cut(rest, "/")
	if id == "" {
		http.NotFound(w, r)
		return
	}
	if hasSub {
		switch {
		case strings.HasPrefix(sub, "image-preview/"):
			s.handleImagePreview(w, r, id, strings.TrimPrefix(sub, "image-preview/"))
		case sub == "tool-approval":
			s.handleToolApproval(w, r, id)
		case sub == "follow-up":
			s.handleFollowUp(w, r, id)
		case sub == "chat":
			if r.Method != http.MethodPost {
				writeErr(w, 405, fmt.Errorf("method not allowed"))
				return
			}
			s.handleChat(w, r, id)
		case sub == "steer":
			s.handleSteer(w, r, id)
		case sub == "cancel":
			if r.Method != http.MethodPost {
				writeErr(w, 405, fmt.Errorf("method not allowed"))
				return
			}
			s.handleCancel(w, r, id)
		case sub == "pin":
			s.handlePin(w, r, id)
		case sub == "rename":
			if r.Method != http.MethodPost {
				writeErr(w, 405, fmt.Errorf("method not allowed"))
				return
			}
			s.handleRename(w, r, id)
		case sub == "raw":
			if r.Method != http.MethodGet {
				writeErr(w, 405, fmt.Errorf("method not allowed"))
				return
			}
			s.handleRaw(w, r, id)
		case strings.HasPrefix(sub, "media/"):
			s.handleSessionMedia(w, r, id, strings.TrimPrefix(sub, "media/"))
		case strings.HasPrefix(sub, "files/"):
			s.handleSessionFile(w, r, id, strings.TrimPrefix(sub, "files/"))
		default:
			http.NotFound(w, r)
		}
		return
	}
	// /api/sessions/{id}
	switch r.Method {
	case http.MethodGet:
		sess, err := s.store.Get(id)
		if err != nil {
			s.log.Sessionf("get id=%s error err=%v", id, err)
			writeErr(w, 404, err)
			return
		}
		if err = s.bindLegacy(sess); err != nil {
			writeErr(w, 500, err)
			return
		}
		s.log.Sessionf("get id=%s title=%q msgs=%d", id, qlog.Preview(sess.Title, 80), len(sess.Messages))
		writeJSON(w, 200, sess.PublicView())
	case http.MethodDelete:
		if err := sessions.ValidateID(id); err != nil {
			s.log.Sessionf("delete id=%s reject err=%v", id, err)
			writeErr(w, 400, err)
			return
		}
		lk := s.lockFor(id)
		if !lk.TryLock() {
			s.log.Sessionf("delete id=%s busy", id)
			writeErr(w, 409, fmt.Errorf("chat is running for session %q; cancel first", id))
			return
		}
		defer lk.Unlock()
		if !s.beginDelete(id) {
			s.log.Sessionf("delete id=%s followup-busy", id)
			writeErr(w, 409, fmt.Errorf("follow-up is running for session %q; stop it first", id))
			return
		}
		defer s.endDelete(id)
		lease, err := s.vault.Lease("session/"+id, false)
		if err != nil {
			writeErr(w, 409, err)
			return
		}
		defer lease.Close()
		if _, err := s.store.Get(id); err != nil {
			s.log.Sessionf("delete id=%s missing err=%v", id, err)
			writeErr(w, 404, err)
			return
		}
		if err := s.store.CheckUnpinned(id); err != nil {
			if errors.Is(err, sessions.ErrPinned) {
				writeErr(w, 409, err)
			} else {
				writeErr(w, 500, err)
			}
			return
		}
		if err := s.removeTrees(id); err != nil {
			s.log.Sessionf("delete id=%s workspace error err=%v", id, err)
			writeErr(w, 500, err)
			return
		}
		if err := s.store.Delete(id); err != nil {
			s.log.Sessionf("delete id=%s error err=%v", id, err)
			writeErr(w, 500, err)
			return
		}
		if err := s.settings.forgetChat(id); err != nil {
			s.log.Storef("delete chat settings: %v", err)
		}
		s.mu.Lock()
		delete(s.imageGrants, id)
		s.mu.Unlock()
		s.log.Sessionf("delete id=%s ok", id)
		writeJSON(w, 200, map[string]string{"deleted": id})
	default:
		writeErr(w, 405, fmt.Errorf("method not allowed"))
	}
}

func (s *Server) handlePin(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, fmt.Errorf("method not allowed"))
		return
	}
	if err := sessions.ValidateID(id); err != nil {
		writeErr(w, 400, err)
		return
	}
	var body struct {
		Pinned *bool `json:"pinned"`
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024))
	if err != nil || json.Unmarshal(data, &body) != nil || body.Pinned == nil {
		writeErr(w, 400, fmt.Errorf("pinned must be a boolean"))
		return
	}
	// Delete holds an exclusive lease through workspace and transcript removal.
	lease, err := s.vault.Lease("session/"+id, false, true)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	defer lease.Close()
	if err := s.store.SetPinned(id, *body.Pinned); err != nil {
		if os.IsNotExist(err) {
			writeErr(w, 404, fmt.Errorf("session not found"))
		} else {
			writeErr(w, 500, err)
		}
		return
	}
	writeJSON(w, 200, body)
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
			s.log.Sessionf("rename id=%s error not-found", id)
			writeErr(w, 404, err)
			return
		}
		s.log.Sessionf("rename id=%s error err=%v", id, err)
		writeErr(w, 400, err)
		return
	}
	s.log.Sessionf("rename id=%s title=%q", id, qlog.Preview(sess.Title, 80))
	writeJSON(w, 200, sess.PublicView())
}

// handleRaw serves a debug export for one session: the stored transcript
// (user prompts, assistant replies, tool calls + results, attachments) plus
// the context needed to reproduce/debug a run — active provider/model,
// thinking level, max steps, system prompt, and tool schemas.
// It never includes secrets (no api_key, no cache_session_id).
func (s *Server) handleRaw(w http.ResponseWriter, r *http.Request, id string) {
	if err := sessions.ValidateID(id); err != nil {
		s.log.Sessionf("raw id=%s reject err=%v", id, err)
		writeErr(w, 400, err)
		return
	}
	sess, err := s.store.Get(id)
	if err != nil {
		s.log.Sessionf("raw id=%s error err=%v", id, err)
		writeErr(w, 404, err)
		return
	}
	choice := s.settings.forChat(id)
	reg, err := s.tools.ForSession(id)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	reg.EnableArtifacts(s.vault, id)
	s.applyImageChoice(reg, choice.Image)
	view := sess.PublicView()
	w.Header().Set("Content-Disposition", "attachment; filename=\"qwork-"+id+"-raw.json\"")
	s.log.Sessionf("raw id=%s title=%q msgs=%d provider=%s model=%s thinking=%q", id, qlog.Preview(sess.Title, 80), len(view.Messages), choice.Provider, choice.Model, choice.ThinkingLevel)
	writeJSON(w, 200, map[string]any{
		"exported_at":    time.Now().UTC().Format(time.RFC3339),
		"version":        s.version,
		"provider":       choice.Provider,
		"model":          choice.Model,
		"thinking_level": choice.ThinkingLevel,
		"max_steps":      s.cfg.Agent.MaxSteps,
		"system_prompt":  webSystem,
		"session":        view,
		"tools":          reg.EnabledSchemas(),
	})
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

func (s *Server) handleCancel(w http.ResponseWriter, r *http.Request, id string) {
	if err := sessions.ValidateID(id); err != nil {
		s.log.Chatf("cancel reject session=%s bad-id err=%v", id, err)
		writeErr(w, 400, err)
		return
	}
	if !s.cancelRun(id) {
		s.log.Chatf("cancel reject session=%s idle", id)
		writeErr(w, 404, fmt.Errorf("no active chat for session %q", id))
		return
	}
	s.log.Chatf("cancel session=%s ok", id)
	writeJSON(w, 200, map[string]any{"cancelled": id})
}

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request, id string) {
	if err := sessions.ValidateID(id); err != nil {
		s.log.Chatf("reject session=%s bad-id err=%v", id, err)
		writeErr(w, 400, err)
		return
	}
	// Only one run per session: a second POST /chat while one is in flight
	// gets 409 so the UI can force cancel-first instead of queueing silently.
	lk := s.lockFor(id)
	if !lk.TryLock() {
		s.log.Chatf("reject session=%s busy", id)
		writeErr(w, 409, fmt.Errorf("chat already running for session %q; cancel first", id))
		return
	}
	defer lk.Unlock()

	lease, err := s.vault.Lease("session/"+id, false, true)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	defer lease.Close()
	run, err := s.vault.Lease("run/"+id, false)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	defer run.Close()
	sess, err := s.store.Get(id)
	if err != nil {
		s.log.Chatf("reject session=%s missing err=%v", id, err)
		writeErr(w, 404, err)
		return
	}

	if err = s.bindLegacy(sess); err != nil {
		writeErr(w, 500, err)
		return
	}
	s.ensureSessionCacheID(sess)

	sessionTools, err := s.tools.ForSession(sess.ID)
	if err != nil {
		s.log.Chatf("error session=%s workspace err=%v", id, err)
		writeErr(w, 500, err)
		return
	}

	release, err := s.prepareTurn(id, sessionTools)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	defer release()
	choice, client, secrets := s.settings.capture(id)
	s.applyImageChoice(sessionTools, choice.Image)
	message, cleanup, err := s.readChatMessage(w, r, sessionTools)
	if err != nil {
		status := http.StatusBadRequest
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			status = http.StatusRequestEntityTooLarge
		}
		writeErr(w, status, err)
		return
	}

	// Auto-title the first turn so the sidebar is useful.
	if sess.Title == "New chat" {
		sess.Title = sessions.DefaultTitle(message.Content)
		if strings.TrimSpace(message.Content) == "" && len(message.Attachments) > 0 {
			sess.Title = sessions.DefaultTitle(path.Base(message.Attachments[0]))
		}
	}
	snap, err := s.vault.Capture(id, sessionTools.WorkspaceDir(), "prompt")
	if err != nil {
		cleanup(false)
		writeErr(w, 500, err)
		return
	}
	message.Snapshot = snap.ID
	sess.Messages = append(sess.Messages, message)
	sessions.Touch(sess)
	if err := s.store.Save(sess); err != nil {
		cleanup(false)
		s.log.Chatf("error session=%s save-prompt err=%v", id, err)
		writeErr(w, 500, err)
		return
	}

	cleanup(true)
	sessionTools.BindImageHistory(sess.Messages[:len(sess.Messages)-1])
	sessionTools.BindImageReferences(message.Attachments)
	stream := "json"
	if wantsSSE(r) {
		stream = "sse"
	}
	chatStart := time.Now()
	if len(message.Attachments) > 0 {
		s.log.Chatf("start session=%s prompt=%q attachments=%d paths=%q history=%d stream=%s provider=%s model=%s thinking=%q",
			id, qlog.Preview(message.Content, 120), len(message.Attachments), strings.Join(message.Attachments, ", "), len(sess.Messages), stream, choice.Provider, choice.Model, choice.ThinkingLevel)
	} else {
		s.log.Chatf("start session=%s prompt=%q history=%d stream=%s provider=%s model=%s thinking=%q",
			id, qlog.Preview(message.Content, 120), len(sess.Messages), stream, choice.Provider, choice.Model, choice.ThinkingLevel)
	}

	// Cancellable run: client abort (fetch AbortController) and explicit
	// POST /cancel both funnel through this context.
	ctx, cancel := context.WithCancel(r.Context())
	if !s.tryStart(id, cancel) {
		cancel()
		s.log.Chatf("reject session=%s busy", id)
		writeErr(w, 409, fmt.Errorf("chat already running for session %q; cancel first", id))
		return
	}
	defer cancel()
	defer s.finishRun(id)

	ag := agent.New(client, choice.Model, sessionTools, nil, s.cfg.Agent.MaxSteps, webSystem)
	ag.SetSensitiveValues(secrets)
	ag.SetLogger(s.log)
	ag.SetThinkingLevel(choice.ThinkingLevel)
	ag.SetHistory(sess.Messages[:len(sess.Messages)-1])
	ag.SetCompaction(sess.Compaction)
	if limit, ok := s.settings.cachedContextWindow(choice.Provider, choice.Model); ok && limit > 0 {
		ag.SetAutoCompact(limit, s.cfg.Agent.AutoCompactRemaining)
	}
	ag.SetCacheSessionID(sess.CacheSessionID)

	if wantsSSE(r) {
		s.runChatSSE(w, sess, ag, choice.Provider, choice.Model, chatStart, ctx, sessionTools, localUIRequest(r))
		return
	}
	final, runErr := s.runAgent(ctx, sess, ag)
	if runErr != nil {
		// Cancelled runs already persisted a partial transcript in runAgent;
		// surface 409 so the UI can tell cancel apart from a backend 500.
		if ctx.Err() != nil || isCancelErr(runErr) {
			s.log.Chatf("cancelled session=%s took=%s err=%v", id, time.Since(chatStart).Round(time.Millisecond), runErr)
			updated, err := s.store.Get(sess.ID)
			if err != nil {
				writeErr(w, 409, fmt.Errorf("cancelled"))
				return
			}
			// Return the partial transcript with 409 so a non-aborted client
			// can still render where the run stopped.
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(409)
			_ = json.NewEncoder(w).Encode(updated.PublicView())
			return
		}
		// Persist the user prompt even on failure; assistant turn is absent.
		s.log.Chatf("error session=%s took=%s err=%v", id, time.Since(chatStart).Round(time.Millisecond), runErr)
		writeErr(w, 500, runErr)
		return
	}
	_ = final
	updated, err := s.store.Get(sess.ID)
	if err != nil {
		s.log.Chatf("error session=%s reload err=%v", id, err)
		writeErr(w, 500, err)
		return
	}
	s.log.Chatf("done session=%s answer=%dchars msgs=%d took=%s",
		id, len(final), len(updated.Messages), time.Since(chatStart).Round(time.Millisecond))
	writeJSON(w, 200, updated.PublicView())
}

// runAgent executes one prompt against stored history and persists the result.
// sess.Messages must end with the new user prompt (already saved).
// The agent re-appends the prompt itself, so we hand it history *before*
// that last message to avoid duplication.
func (s *Server) runAgent(ctx context.Context, sess *sessions.Session, ag *agent.Agent) (string, error) {
	userMessage := sess.Messages[len(sess.Messages)-1]
	final, err := ag.RunMessage(ctx, userMessage, nil)
	result, captureErr := s.finishMain(sess, ag, err)
	if captureErr != nil {
		return "", captureErr
	}
	if err != nil {
		if ctx.Err() != nil || isCancelErr(err) {
			// Best-effort: keep tool steps completed before the cancel so
			// the transcript shows where it stopped (user prompt + steps).
			msgs := result
			sess.Messages = msgs
			sess.CacheSessionID = ag.CacheSessionID()
			sess.Compaction = ag.Compaction()
			sessions.Touch(sess)
			if saveErr := s.store.Save(sess); saveErr != nil {
				s.log.Storef("save session=%s partial-cancel error err=%v", sess.ID, saveErr)
			} else {
				s.log.Storef("save session=%s partial-cancel msgs=%d", sess.ID, len(sess.Messages))
			}
		} else if msgs := result; len(msgs) > len(sess.Messages) {
			sess.Messages = msgs
			sess.CacheSessionID = ag.CacheSessionID()
			sess.Compaction = ag.Compaction()
			sessions.Touch(sess)
			if saveErr := s.store.Save(sess); saveErr != nil {
				s.log.Storef("save session=%s partial-error error err=%v", sess.ID, saveErr)
			} else {
				s.log.Storef("save session=%s partial-error msgs=%d", sess.ID, len(sess.Messages))
			}
		}
		return "", err
	}
	// Persist agent's full transcript (drops the synthetic system message).
	msgs := result
	sess.Messages = msgs
	sess.CacheSessionID = ag.CacheSessionID()
	sess.Compaction = ag.Compaction()
	sessions.Touch(sess)
	if err := s.store.Save(sess); err != nil {
		s.log.Storef("save session=%s error err=%v", sess.ID, err)
		return "", err
	}
	s.log.Storef("save session=%s msgs=%d", sess.ID, len(sess.Messages))
	return final, nil
}

// ensureSessionCacheID lazily mints the session's base cache identity for
// legacy sessions predating cache_session_id. New sessions already carry one
// from Store.Create. The base is persisted with the transcript saves below.
func (s *Server) ensureSessionCacheID(sess *sessions.Session) {
	if llm.IsValidCacheSessionID(sess.CacheSessionID) {
		return
	}
	if id, err := llm.NewCacheSessionID(); err == nil {
		sess.CacheSessionID = id
	}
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
// ctx is the cancellable run context (client abort or POST /cancel).
func (s *Server) runChatSSE(w http.ResponseWriter, sess *sessions.Session, ag *agent.Agent, provider, model string, chatStart time.Time, ctx context.Context, sessionTools *tools.Registry, localUI bool) {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	fl, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, 500, fmt.Errorf("streaming not supported"))
		return
	}
	var writeMu sync.Mutex
	send := func(event string, v any) bool {
		data, err := json.Marshal(v)
		if err != nil {
			return false
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, string(data)); err != nil {
			return false
		}
		fl.Flush()
		return true
	}

	unregister := s.registerSteering(w, sess.ID, ag, func(prompt string) {
		send("steer", map[string]string{"prompt": prompt})
	})
	defer unregister()
	// Flush SSE response headers immediately so the client knows the prompt
	// and any uploaded files were accepted before the model finishes thinking.
	w.WriteHeader(http.StatusOK)
	fl.Flush()

	stopKeepalive := make(chan struct{})
	keepaliveDone := make(chan struct{})
	go func() {
		defer close(keepaliveDone)
		interval := sseKeepaliveInterval
		if interval <= 0 {
			return
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stopKeepalive:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				writeMu.Lock()
				_, _ = io.WriteString(w, ": keepalive\n\n")
				fl.Flush()
				writeMu.Unlock()
			}
		}
	}()
	stopPing := func() {
		select {
		case <-stopKeepalive:
		default:
			close(stopKeepalive)
		}
		<-keepaliveDone
	}
	defer stopPing()

	userMessage := sess.Messages[len(sess.Messages)-1]
	sessionTools.OnWebProgress = func(p tools.WebProgress) { send("web_progress", p) }
	ag.SetToolArgumentsObserver(svgPreviews(sessionTools, func(frame map[string]string) { send("svg_preview", frame) }))
	ag.SetThinkingObserver(func() { send("thinking", true) })
	ag.SetStepObserver(func(msgs []llm.Message) {
		if ctx.Err() != nil {
			return
		}
		if st, ok := s.stepContextStatus(provider, model, withoutLeadingSystem(msgs), ag.Compaction(), sessionTools.EnabledSchemas()); ok {
			send("context", st)
		}
	})
	ag.SetCompactionObserver(func(ev agent.CompactionEvent) {
		if ctx.Err() != nil {
			return
		}
		limit, _ := s.settings.cachedContextWindow(provider, model)
		send("compacted", map[string]any{
			"mode":         ev.Mode,
			"saved_tokens": ev.SavedTokens,
			"context":      buildContextStatus(provider, model, limit, ev.AfterTokens),
		})
	})
	ag.SetToolObserver(
		func(tc llm.ToolCall) {
			_ = send("tool_start", map[string]any{"name": tc.Name, "id": tc.ID, "args": string(tc.Arguments), "image_model": sessionTools.ImageModel()})
		},
		func(tc llm.ToolCall, res llm.ToolResult) {
			_ = send("tool_end", map[string]any{"name": tc.Name, "id": tc.ID, "ok": !res.IsError, "content": res.Content, "snapshot": res.Snapshot, "web_preview": res.WebPreview})
		},
	)

	ag.SetToolApprover(func(ctx context.Context, tc llm.ToolCall) bool {
		return s.waitToolApproval(ctx, sess.ID, sess.ID, tc, localUI, sessionTools.ImagePreviews(), send)
	})

	final, err := ag.RunMessage(ctx, userMessage, func(delta string) {
		// If the client already went away, drop deltas instead of blocking on a dead pipe.
		if ctx.Err() != nil {
			return
		}
		send("delta", map[string]string{"delta": delta})
	})
	stopPing()
	result, captureErr := s.finishMain(sess, ag, err)
	if captureErr != nil {
		send("error", map[string]string{"error": captureErr.Error()})
		return
	}
	if err != nil {
		if ctx.Err() != nil || isCancelErr(err) {
			// Persist what completed before the cancel, then tell the UI
			// to render the partial transcript (not an error box).
			msgs := result
			sess.Messages = msgs
			sess.CacheSessionID = ag.CacheSessionID()
			sess.Compaction = ag.Compaction()
			sessions.Touch(sess)
			if saveErr := s.store.Save(sess); saveErr != nil {
				s.log.Chatf("error session=%s save-cancel err=%v", sess.ID, saveErr)
				_ = send("error", map[string]string{"error": saveErr.Error()})
				return
			}
			s.log.Storef("save session=%s partial-cancel msgs=%d", sess.ID, len(sess.Messages))
			s.log.Chatf("cancelled session=%s answer=%dchars msgs=%d took=%s",
				sess.ID, len(final), len(sess.Messages), time.Since(chatStart).Round(time.Millisecond))
			_ = send("cancelled", sess.PublicView())
			return
		}
		// Keep the user prompt (and any completed tool steps); report the error
		// as an event (not HTTP 500, since headers are already sent as 200 SSE).
		if msgs := result; len(msgs) > len(sess.Messages) {
			sess.Messages = msgs
			sess.CacheSessionID = ag.CacheSessionID()
			sess.Compaction = ag.Compaction()
			sessions.Touch(sess)
			if saveErr := s.store.Save(sess); saveErr != nil {
				s.log.Storef("save session=%s partial-error error err=%v", sess.ID, saveErr)
			} else {
				s.log.Storef("save session=%s partial-error msgs=%d", sess.ID, len(sess.Messages))
			}
		}
		s.log.Chatf("error session=%s took=%s err=%v", sess.ID, time.Since(chatStart).Round(time.Millisecond), err)
		_ = send("error", map[string]string{"error": err.Error()})
		return
	}
	msgs := result
	sess.Messages = msgs
	sess.CacheSessionID = ag.CacheSessionID()
	sess.Compaction = ag.Compaction()
	_ = final
	sessions.Touch(sess)
	if err := s.store.Save(sess); err != nil {
		s.log.Chatf("error session=%s save err=%v", sess.ID, err)
		_ = send("error", map[string]string{"error": err.Error()})
		return
	}
	s.log.Storef("save session=%s msgs=%d", sess.ID, len(sess.Messages))
	s.log.Chatf("done session=%s answer=%dchars msgs=%d took=%s",
		sess.ID, len(final), len(sess.Messages), time.Since(chatStart).Round(time.Millisecond))
	_ = send("done", sess.PublicView())
}
