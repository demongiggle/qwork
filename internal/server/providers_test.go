package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DemonGiggle/qwork/internal/config"
	"github.com/DemonGiggle/qwork/internal/testutil"
)

func TestManageProviders(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "custom.toml")
	initial := "# keep this\n[agent]\nmax_steps = 17\n[provider]\nname = 'echo' # offline\n"
	if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	testutil.WriteKey(t, filepath.Join(root, "work.key"), "work-secret\n")
	testutil.WriteKey(t, filepath.Join(root, "home.key"), "personal-secret")
	t.Setenv("OLLAMA_API_KEY", "ambient-secret")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			switch r.Header.Get("Authorization") {
			case "Bearer work-secret":
				fmt.Fprint(w, `{"data":[{"id":"work-model"}]}`)
			case "Bearer personal-secret":
				fmt.Fprint(w, `{"data":[{"id":"home-model"}]}`)
			default:
				t.Error("incorrect account credential")
				w.WriteHeader(401)
			}
		case "/gpu1/api/tags", "/gpu2/api/tags":
			if r.Header.Get("Authorization") != "" {
				t.Error("unexpected ambient credential")
			}
			fmt.Fprintf(w, `{"models":[{"name":"%s"}]}`, strings.Split(r.URL.Path, "/")[1])
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	start := func() *Server {
		cfg, _, err := config.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		s, err := NewWithLogger(cfg, root, "test", nil)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := start()
	call := func(method, route string, body any, want int) string {
		t.Helper()
		data, _ := json.Marshal(body)
		r := httptest.NewRequest(method, "http://localhost:7788/api/"+route, strings.NewReader(string(data)))
		r.RemoteAddr = "127.0.0.1:9999"
		r.Header.Set("Origin", "http://localhost:7788")
		r.Header.Set("X-Qwork-Approval", "1")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d %s", method, route, w.Code, w.Body)
		}
		if strings.Contains(w.Body.String(), "secret") || strings.Contains(w.Body.String(), "work.key") || strings.Contains(w.Body.String(), "home.key") {
			t.Fatal("credential leaked")
		}
		return w.Body.String()
	}
	for _, method := range []string{"GET", "POST"} {
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest(method, "/api/providers", nil))
		if w.Code != 403 {
			t.Fatal("allowed nonlocal request")
		}
	}
	call("POST", "providers", providerForm{ID: "chatgpt", Type: "chatgpt", Auth: "default", URL: upstream.URL}, 400)
	call("POST", "providers", providerForm{ID: "chatgpt", Type: "chatgpt", Auth: "default"}, 200)
	if got := call("GET", "providers", nil, 200); !strings.Contains(got, `"auth":"chatgpt"`) {
		t.Fatal(got)
	}
	call("DELETE", "providers/chatgpt", nil, 200)
	work := providerForm{ID: "work", Type: "opencode-go", Auth: "file", Credential: "work.key", URL: upstream.URL + "/v1"}
	home := providerForm{ID: "home", Type: "opencode-go", Auth: "file", Credential: "home.key", URL: work.URL}
	for _, f := range []providerForm{work, home, {ID: "gpu1", Type: "ollama", URL: upstream.URL + "/gpu1", Auth: "none"}, {ID: "gpu2", Type: "ollama", URL: upstream.URL + "/gpu2", Auth: "none"}} {
		call("POST", "providers", f, 200)
	}
	call("POST", "providers", work, 409)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"key", "env", "file", "keep", "default", "none"} {
		bad := providerForm{ID: "work", Type: "opencode-go", Auth: method, Credential: "synthetic-secret", URL: work.URL}
		call("POST", "providers/test", bad, 400)
		call("PUT", "providers/work", bad, 400)
		bad.ID = "rejected"
		call("POST", "providers", bad, 400)
	}
	call("POST", "providers", map[string]string{"id": "extra", "type": "ollama", "auth": "none", "api_key": "synthetic-secret"}, 400)
	if after, err := os.ReadFile(path); err != nil || string(before) != string(after) {
		t.Fatal("rejected credentials changed TOML")
	}

	// "default" auth stores no credential source and resolves the ambient env key.
	t.Setenv("OPENCODE_API_KEY", "personal-secret")
	ambient := providerForm{ID: "ambient", Type: "opencode-go", Auth: "default", URL: work.URL}
	call("POST", "providers", ambient, 200)
	if got := call("GET", "providers/ambient/models", nil, 200); !strings.Contains(got, "home-model") {
		t.Fatalf("ambient: %s", got)
	}
	for id, model := range map[string]string{"home": "home-model", "work": "work-model", "gpu1": "gpu1", "gpu2": "gpu2"} {
		if got := call("GET", "providers/"+id+"/models", nil, 200); !strings.Contains(got, model) {
			t.Fatalf("%s: %s", id, got)
		}
	}
	call("GET", "providers", nil, 200)
	call("PUT", "config", map[string]string{"provider": "work", "model": "work-model"}, 200)
	choice, client, secrets := s.settings.capture("")
	if choice.Provider != "work" || client.Name() != "opencode-go" || !strings.Contains(strings.Join(secrets, ","), "work-secret") {
		t.Fatal("wrong active client or redaction values")
	}
	work.Auth, work.Credential, work.Name = "keep", "", "Work #1"
	call("PUT", "providers/work", work, 200)
	call("POST", "providers/test", work, 200)
	// Recheck credentials even when the user keeps a previously saved key.
	key := filepath.Join(root, "work.key")
	testutil.MakeKeyPublic(t, key)
	call("POST", "providers/test", work, 400)
	call("PUT", "providers/work", work, 400)
	testutil.WriteKey(t, key, "work-secret")
	work.URL += "/other"
	call("POST", "providers/test", work, 400)
	call("PUT", "providers/work", work, 400)
	s = start()
	if got := call("GET", "config", nil, 200); !strings.Contains(got, "Work #1") || s.settings.snapshot().Provider != "work" {
		t.Fatal(got)
	}
	data, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(data), initial) || strings.Contains(string(data), "secret") || strings.Contains(string(data), "api_key =") || strings.Contains(string(data), "api_key_env") || !strings.Contains(string(data), `api_key_path = "work.key"`) {
		t.Fatal("configuration damaged or credential materialized")
	}
	call("DELETE", "providers/work", nil, 200)
	if active, _, _ := s.ActiveSelection(); active != "echo" {
		t.Fatal(active)
	}
	if err := os.WriteFile(path, []byte("# external edit"), 0600); err != nil {
		t.Fatal(err)
	}
	call("DELETE", "providers/home", nil, 409)
	if s.settings.entry("home") == nil {
		t.Fatal("failed update changed running catalog")
	}
}

// A hanging model-discovery request must not hold catalogMu and block
// provider edits, config reads, or fresh lookups after fixing the URL.
func TestSlowModelDiscoveryDoesNotBlockProviderManagement(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "qwork.toml")
	started := make(chan struct{})
	release := make(chan struct{})
	hung := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-started:
		default:
			close(started)
		}
		<-release
		http.Error(w, "upstream down", http.StatusServiceUnavailable)
	}))
	defer hung.Close()
	var healthyCalls atomic.Int32
	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		healthyCalls.Add(1)
		fmt.Fprint(w, `{"models":[{"name":"fixed-model"}]}`)
	}))
	defer healthy.Close()

	initial := fmt.Sprintf("[provider]\nname = 'ollama'\nmodel = 'default-model'\nbase_url = %q\n", hung.URL)
	if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewWithLogger(cfg, root, "test", nil)
	if err != nil {
		t.Fatal(err)
	}

	// Start a hanging GET /api/providers/ollama/models request.
	slowDone := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/providers/ollama/models", nil))
		slowDone <- w.Code
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("slow lookup never reached upstream")
	}

	// Editing the hung provider and reading config must complete immediately.
	editDone := make(chan error, 1)
	go func() {
		body, _ := json.Marshal(providerForm{ID: "ollama", Type: "ollama", URL: healthy.URL, Model: "default-model", Auth: "none"})
		r := httptest.NewRequest("PUT", "http://localhost:7788/api/providers/ollama", strings.NewReader(string(body)))
		r.RemoteAddr = "127.0.0.1:9999"
		r.Header.Set("Origin", "http://localhost:7788")
		r.Header.Set("X-Qwork-Approval", "1")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != 200 {
			editDone <- fmt.Errorf("PUT /api/providers/ollama = %d: %s", w.Code, w.Body)
			return
		}
		if cfgResp := configRequest(s, "GET", ""); cfgResp.Code != 200 {
			editDone <- fmt.Errorf("GET /api/config = %d: %s", cfgResp.Code, cfgResp.Body)
			return
		}
		modelsResp := httptest.NewRecorder()
		s.Handler().ServeHTTP(modelsResp, httptest.NewRequest("GET", "/api/providers/ollama/models", nil))
		if modelsResp.Code != 200 || !strings.Contains(modelsResp.Body.String(), "fixed-model") {
			editDone <- fmt.Errorf("GET /api/providers/ollama/models = %d: %s", modelsResp.Code, modelsResp.Body)
			return
		}
		editDone <- nil
	}()
	select {
	case err := <-editDone:
		if err != nil {
			close(release)
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("provider edit or config read blocked on slow model discovery")
	}

	// Unblock the stale lookup; its failure must not evict the new catalog entry.
	close(release)
	if code := <-slowDone; code != 502 {
		t.Fatalf("stale slow lookup = %d, want 502", code)
	}
	cachedResp := httptest.NewRecorder()
	s.Handler().ServeHTTP(cachedResp, httptest.NewRequest("GET", "/api/providers/ollama/models", nil))
	if cachedResp.Code != 200 || !strings.Contains(cachedResp.Body.String(), "fixed-model") {
		t.Fatalf("cached models after stale failure = %d: %s", cachedResp.Code, cachedResp.Body)
	}
	if healthyCalls.Load() != 1 {
		t.Fatalf("stale failure evicted new catalog cache: healthyCalls=%d", healthyCalls.Load())
	}
}

// A slow PUT /api/config validating a non-default model must not hold
// catalogMu, and must re-validate if the provider changes while waiting.
func TestSlowConfigSaveDoesNotBlockAndRevalidates(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "qwork.toml")
	started := make(chan struct{})
	release := make(chan struct{})
	oldUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-started:
		default:
			close(started)
		}
		<-release
		fmt.Fprint(w, `{"models":[{"name":"old-only-model"}]}`)
	}))
	defer oldUpstream.Close()
	newUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"models":[{"name":"new-only-model"}]}`)
	}))
	defer newUpstream.Close()

	initial := fmt.Sprintf("[provider]\nname = 'ollama'\nmodel = 'default-model'\nbase_url = %q\n", oldUpstream.URL)
	if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewWithLogger(cfg, root, "test", nil)
	if err != nil {
		t.Fatal(err)
	}

	putDone := make(chan int, 1)
	go func() {
		w := configRequest(s, "PUT", `{"provider":"ollama","model":"old-only-model"}`)
		putDone <- w.Code
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("PUT /api/config never reached upstream")
	}

	editDone := make(chan error, 1)
	go func() {
		if w := configRequest(s, "GET", ""); w.Code != 200 {
			editDone <- fmt.Errorf("GET /api/config = %d: %s", w.Code, w.Body)
			return
		}
		body, _ := json.Marshal(providerForm{ID: "ollama", Type: "ollama", URL: newUpstream.URL, Model: "default-model", Auth: "none"})
		r := httptest.NewRequest("PUT", "http://localhost:7788/api/providers/ollama", strings.NewReader(string(body)))
		r.RemoteAddr = "127.0.0.1:9999"
		r.Header.Set("Origin", "http://localhost:7788")
		r.Header.Set("X-Qwork-Approval", "1")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != 200 {
			editDone <- fmt.Errorf("PUT /api/providers/ollama = %d: %s", w.Code, w.Body)
			return
		}
		editDone <- nil
	}()
	select {
	case err := <-editDone:
		if err != nil {
			close(release)
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("config read or provider edit blocked on slow PUT /api/config")
	}

	close(release)
	if code := <-putDone; code != 400 {
		t.Fatalf("PUT /api/config with old endpoint model after provider update = %d, want 400", code)
	}
	if _, model, _ := s.ActiveSelection(); model != "default-model" {
		t.Fatalf("active model = %q, want default-model", model)
	}
}
