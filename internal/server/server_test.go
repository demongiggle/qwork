package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DemonGiggle/qwork/internal/config"
)

func testConfig() config.Config {
	cfg := config.Defaults()
	cfg.Provider.Name = "echo"
	cfg.Provider.Model = "echo"
	return cfg
}

func TestHealthAndConfigNoKeyLeak(t *testing.T) {
	dir := t.TempDir()
	srv, err := New(testConfig(), dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/api/health", nil)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("health = %d", w.Code)
	}
	r = httptest.NewRequest("GET", "/api/config", nil)
	w = httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, r)
	var body map[string]any
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	for k := range body {
		if strings.Contains(strings.ToLower(k), "key") {
			t.Fatalf("config leaks key: %v", body)
		}
	}
	if body["provider"] != "echo" {
		t.Fatalf("provider = %v", body)
	}
}

func TestWebIndexServed(t *testing.T) {
	srv, err := New(testConfig(), t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/", "/app.js", "/style.css", "/palettes.js", "/themes.js"} {
		r := httptest.NewRequest("GET", p, nil)
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, r)
		if w.Code != 200 || w.Body.Len() == 0 {
			t.Fatalf("%s = %d len=%d", p, w.Code, w.Body.Len())
		}
	}
}

func TestSidebarResizeHandleServed(t *testing.T) {
	srv, err := New(testConfig(), t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	get := func(p string) string {
		r := httptest.NewRequest("GET", p, nil)
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("%s = %d", p, w.Code)
		}
		return w.Body.String()
	}
	for _, want := range []string{`id="sidebar-resize"`, `role="separator"`, `aria-controls="sidebar"`, `aria-valuenow="260"`} {
		if !strings.Contains(get("/"), want) {
			t.Fatalf("/ missing sidebar resize handle %q", want)
		}
	}
	for _, want := range []string{"sidebarResize.onpointerdown", "setPointerCapture", "qwork.sidebarWidth", "aria-valuenow", "window.innerWidth <= 760 ? 200 : 260"} {
		if !strings.Contains(get("/app.js"), want) {
			t.Fatalf("/app.js missing sidebar resize wiring %q", want)
		}
	}
	css := strings.ReplaceAll(get("/style.css"), "\r\n", "\n")
	for _, want := range []string{"#sidebar-resize", "col-resize", "#sidebar {\n  width: 260px;"} {
		if !strings.Contains(css, want) {
			t.Fatalf("/style.css missing sidebar resize styles %q", want)
		}
	}
}

func TestSessionCRUD(t *testing.T) {
	dir := t.TempDir()
	srv, err := New(testConfig(), dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	// Create.
	r := httptest.NewRequest("POST", "/api/sessions", strings.NewReader(`{"title":"hi"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
	var created map[string]any
	_ = json.NewDecoder(w.Body).Decode(&created)
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("no id: %v", created)
	}

	// Get.
	r = httptest.NewRequest("GET", "/api/sessions/"+id, nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("get = %d", w.Code)
	}

	// Rename.
	r = httptest.NewRequest("POST", "/api/sessions/"+id+"/rename", strings.NewReader(`{"title":"renamed"}`))
	r.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("rename = %d %s", w.Code, w.Body.String())
	}

	// List contains it.
	r = httptest.NewRequest("GET", "/api/sessions", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var list []map[string]any
	_ = json.NewDecoder(w.Body).Decode(&list)
	if len(list) != 1 || list[0]["title"] != "renamed" {
		t.Fatalf("list = %v", list)
	}

	// File lives under .qwork/sessions and session workspace/tmp dirs are created.
	if _, err := os.Stat(filepath.Join(dir, ".qwork", "sessions", id+".json")); err != nil {
		t.Fatalf("session file missing: %v", err)
	}
	wsDir := filepath.Join(dir, "workspace", id)
	tmpDir := filepath.Join(dir, "tmp", id)
	if _, err := os.Stat(wsDir); err != nil {
		t.Fatalf("session workspace missing: %v", err)
	}
	if _, err := os.Stat(tmpDir); err != nil {
		t.Fatalf("session tmp missing: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "artifact.txt"), []byte("keep-until-delete"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "scratch.txt"), []byte("tmp"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tools", "shared.py"), []byte("print(1)\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, step := range []struct {
		method, suffix, body string
		code                 int
	}{
		{"POST", "/pin", `{"pinned":true}`, 200},
		{"POST", "/pin", `{}`, 400},
		{"DELETE", "", "", 409},
		{"POST", "/pin", `{"pinned":false}`, 200},
	} {
		w = httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(step.method, "/api/sessions/"+id+step.suffix, strings.NewReader(step.body)))
		if w.Code != step.code {
			t.Fatalf("%+v got %d %s", step, w.Code, w.Body.String())
		}
	}
	for _, path := range []string{filepath.Join(wsDir, "artifact.txt"), filepath.Join(tmpDir, "scratch.txt")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}

	// Delete removes session JSON, workspace/<id>/, and tmp/<id>/ while preserving shared tools/.
	r = httptest.NewRequest("DELETE", "/api/sessions/"+id, nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("delete = %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(wsDir); !os.IsNotExist(err) {
		t.Fatalf("session workspace still exists after delete: %v", err)
	}
	if _, err := os.Stat(tmpDir); !os.IsNotExist(err) {
		t.Fatalf("session tmp still exists after delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "tools", "shared.py")); err != nil {
		t.Fatalf("shared tools affected by session delete: %v", err)
	}
	r = httptest.NewRequest("GET", "/api/sessions/"+id, nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 404 {
		t.Fatalf("get after delete = %d", w.Code)
	}
}

func TestChatEchoJSON(t *testing.T) {
	dir := t.TempDir()
	srv, err := New(testConfig(), dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	// Create session.
	r := httptest.NewRequest("POST", "/api/sessions", strings.NewReader(`{}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var created map[string]any
	_ = json.NewDecoder(w.Body).Decode(&created)
	id, _ := created["id"].(string)

	// Chat (non-streaming JSON).
	r = httptest.NewRequest("POST", "/api/sessions/"+id+"/chat", strings.NewReader(`{"prompt":"hello"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("chat = %d %s", w.Code, w.Body.String())
	}
	var sess map[string]any
	_ = json.NewDecoder(w.Body).Decode(&sess)
	msgs, _ := sess["messages"].([]any)
	if len(msgs) < 2 {
		t.Fatalf("messages = %v", sess)
	}
	// Title auto-set from first prompt.
	if title, _ := sess["title"].(string); title == "New chat" || title == "" {
		t.Fatalf("title not auto-set: %q", title)
	}
	// Second turn keeps history (no duplicate user).
	r = httptest.NewRequest("POST", "/api/sessions/"+id+"/chat", strings.NewReader(`{"prompt":"again"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("chat2 = %d %s", w.Code, w.Body.String())
	}
	var sess2 map[string]any
	_ = json.NewDecoder(w.Body).Decode(&sess2)
	msgs2, _ := sess2["messages"].([]any)
	if len(msgs2) != len(msgs)+2 {
		t.Fatalf("history not appended correctly: %d -> %d", len(msgs), len(msgs2))
	}
}

func TestChatSSE(t *testing.T) {
	dir := t.TempDir()
	srv, err := New(testConfig(), dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	r := httptest.NewRequest("POST", "/api/sessions", strings.NewReader(`{}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var created map[string]any
	_ = json.NewDecoder(w.Body).Decode(&created)
	id, _ := created["id"].(string)

	r = httptest.NewRequest("POST", "/api/sessions/"+id+"/chat", strings.NewReader(`{"prompt":"hi sse"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "text/event-stream")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("chat sse = %d", w.Code)
	}
	ct := w.Header().Get("Content-Type")
	if !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("content-type = %q", ct)
	}
	body := w.Body.String()
	if !strings.Contains(body, "event: done") {
		t.Fatalf("missing done event: %q", body)
	}
	if !strings.Contains(body, "event: delta") {
		t.Fatalf("missing delta event (echo should stream): %q", body)
	}
}

func TestBadIDsRejected(t *testing.T) {
	srv, _ := New(testConfig(), t.TempDir(), "test")
	h := srv.Handler()
	for _, p := range []string{"/api/sessions/../x", "/api/sessions/a/b"} {
		r := httptest.NewRequest("GET", p, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code == 200 {
			t.Fatalf("%s should not be 200", p)
		}
	}
	r := httptest.NewRequest("POST", "/api/sessions/nope/chat", strings.NewReader(`{"prompt":"x"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 404 && w.Code != 400 {
		t.Fatalf("chat missing session = %d", w.Code)
	}
}

func TestEnsureWorkdirOnBoot(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "fresh")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := New(testConfig(), work, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(work, ".qwork", "sessions")); err != nil {
		t.Fatalf(".qwork/sessions not created: %v", err)
	}
}

func TestEmptyPromptRejected(t *testing.T) {
	srv, _ := New(testConfig(), t.TempDir(), "test")
	h := srv.Handler()
	r := httptest.NewRequest("POST", "/api/sessions", strings.NewReader(`{}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var created map[string]any
	_ = json.NewDecoder(w.Body).Decode(&created)
	id, _ := created["id"].(string)

	r = httptest.NewRequest("POST", "/api/sessions/"+id+"/chat", strings.NewReader(`{"prompt":"  "}`))
	r.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 400 {
		t.Fatalf("empty prompt = %d", w.Code)
	}
}

func TestHealthHandler(t *testing.T) {
	srv, _ := New(testConfig(), t.TempDir(), "v9")
	if got := srv.Version(); got != "v9" {
		t.Fatalf("version = %q", got)
	}
	r := httptest.NewRequest("GET", "/nope", nil)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, r)
	if w.Code != 404 {
		t.Fatalf("unknown path = %d", w.Code)
	}
	_ = http.MethodGet
}
