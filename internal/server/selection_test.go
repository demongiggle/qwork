package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/DemonGiggle/qwork/internal/config"
	"github.com/DemonGiggle/qwork/internal/testutil"
)

func configRequest(s *Server, method, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest(method, "/api/config", strings.NewReader(body)))
	return w
}

// The public config must never expose credentials: neither an inline
// api_key nor an api_key_path (or the key it points at).
func TestPublicConfigExcludesKeyAndPath(t *testing.T) {
	cfg := testConfig()
	cfg.Provider = config.Provider{
		Name:       "openai",
		Model:      "one",
		APIKey:     "test-secret-do-not-leak",
		APIKeyPath: filepath.Join(t.TempDir(), "secret-dir", "openai.key"),
	}
	s, err := NewWithLogger(cfg, t.TempDir(), "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	w := configRequest(s, http.MethodGet, "")
	if w.Code != 200 {
		t.Fatalf("GET /api/config = %d: %s", w.Code, w.Body)
	}
	body := w.Body.String()
	for _, leaked := range []string{"test-secret-do-not-leak", "secret-dir", "openai.key", "api_key"} {
		if strings.Contains(body, leaked) {
			t.Fatalf("public config leaks %q: %s", leaked, body)
		}
	}
}

func TestWebSelectionPersistence(t *testing.T) {
	cfg := testConfig()
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "GET" || r.URL.Path != "/models" || r.Header.Get("Authorization") != "Bearer test-secret" {
			t.Errorf("unexpected model list request %s %s", r.Method, r.URL.Path)
		}
		fmt.Fprint(w, `{"data":[{"id":"two"},{"id":"three"},{"id":"two"},{"id":"unselected"}]}`)
	}))
	defer upstream.Close()
	cfg.Providers = []config.Provider{{Name: "openai", Model: "one", APIKey: "test-secret", BaseURL: upstream.URL}}
	root := t.TempDir()
	start := func() *Server {
		s, err := NewWithLogger(cfg, root, "test", nil)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := start()
	for _, model := range []string{"two", "one", "three", "two"} {
		body := fmt.Sprintf(`{"provider":"openai","model":%q,"thinking_level":"high"}`, model)
		w := configRequest(s, "PUT", body)
		if w.Code != 200 {
			t.Fatalf("save %s: %s", model, w.Body)
		}
	}
	if requests.Load() != 1 {
		t.Fatalf("discovery fetched %d times", requests.Load())
	}
	want := s.settings.snapshot()
	if want.Model != "two" || !reflect.DeepEqual(want.Recents, []modelChoice{{"openai", "two"}, {"openai", "three"}}) {
		t.Fatalf("saved %+v", want)
	}
	for _, body := range []string{
		`{"provider":"unknown","model":"one"}`,
		`{"provider":"openai","model":"other"}`,
		`{"provider":"openai","model":"one","thinking_level":"off"}`,
	} {
		if w := configRequest(s, "PUT", body); w.Code != 400 {
			t.Fatalf("invalid selection accepted: %s", w.Body)
		}
	}
	s = start()
	if got := s.settings.snapshot(); !reflect.DeepEqual(got, want) {
		t.Fatalf("after restart %+v, want %+v", got, want)
	}
	data, err := os.ReadFile(filepath.Join(root, ".qwork", "selection.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, output := range []string{string(data), configRequest(s, "GET", "").Body.String()} {
		if strings.Contains(output, "test-secret") || strings.Contains(output, upstream.URL) {
			t.Fatal("connection details exposed")
		}
	}
	// A failed disk save must not activate an unsaved choice.
	s.settings.path = filepath.Join(root, "missing", "selection.json")
	if w := configRequest(s, "PUT", `{"provider":"echo","model":"echo"}`); w.Code != 500 || !reflect.DeepEqual(s.settings.snapshot(), want) {
		t.Fatalf("failed save: %d, state %+v", w.Code, s.settings.snapshot())
	}
	if strings.Contains(string(data), "unselected") {
		t.Fatal("catalog persisted to disk")
	}
	if requests.Load() != 1 {
		t.Fatal("restart or config read fetched models eagerly")
	}
	fresh := httptest.NewRecorder()
	s.Handler().ServeHTTP(fresh, httptest.NewRequest("GET", "/api/providers/openai/models", nil))
	if fresh.Code != 200 || requests.Load() != 2 {
		t.Fatalf("cold cache after restart: %d, calls %d", fresh.Code, requests.Load())
	}
	cfg.Providers = nil
	s = start()
	if got := s.settings.snapshot(); got.Provider != "echo" || len(got.Recents) != 0 {
		t.Fatalf("removed provider fallback: %+v", got)
	}
}

func TestWebSelectionDuringToolRun(t *testing.T) {
	var s *Server
	openAI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if r.URL.Path != "/chat/completions" || req["model"] != "other" || req["reasoning_effort"] != nil || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("second provider request path=%s model=%v effort=%v", r.URL.Path, req["model"], req["reasoning_effort"])
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"second model answered"}}]}`)
	}))
	defer openAI.Close()
	var calls int
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/api/tags" {
			fmt.Fprint(w, `{"models":[{"name":"local-b"}]}`)
			return
		}
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if r.URL.Path != "/api/chat" || req["model"] != "local-b" || req["think"] != false || r.Header.Get("Authorization") != "" {
			t.Errorf("first provider request path=%s model=%v effort=%v", r.URL.Path, req["model"], req["think"])
		}
		calls++
		w.Header().Set("Content-Type", "application/x-ndjson")
		if calls == 1 {
			// Simulate another client picking a different provider before the
			// first model has returned its tool call.
			if changed := configRequest(s, "PUT", `{"provider":"openai","model":"other","thinking_level":""}`); changed.Code != 200 {
				t.Error(changed.Body)
			}
			fmt.Fprintln(w, `{"message":{"role":"assistant","tool_calls":[{"function":{"name":"read","arguments":{"path":"missing.txt"}}}]},"done":true}`)
			return
		}
		fmt.Fprintln(w, `{"message":{"role":"assistant","thinking":"private trace"},"done":false}`)
		fmt.Fprintln(w, `{"message":{"role":"assistant","content":"first model finished"},"done":true}`)
	}))
	defer ollama.Close()
	cfg := testConfig()
	cfg.Providers = []config.Provider{
		{Name: "ollama", Model: "local-a", BaseURL: ollama.URL},
		{Name: "openai", Model: "other", APIKey: "test-key", BaseURL: openAI.URL, ThinkingLevel: "high"},
	}
	var err error
	s, err = NewWithLogger(cfg, t.TempDir(), "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if w := configRequest(s, "PUT", `{"provider":"ollama","model":"local-b","thinking_level":"off"}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	session, err := s.store.Create("")
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/sessions/" + session.ID + "/chat"
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	file, err := form.CreateFormFile("files", "note.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = fmt.Fprint(file, "hello"); err != nil {
		t.Fatal(err)
	}
	if err = form.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", path, &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Accept", "text/event-stream")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if !strings.Contains(w.Body.String(), "event: thinking") || strings.Contains(w.Body.String(), "private trace") {
		t.Fatalf("expected only reasoning status in stream: %s", w.Body)
	}
	if w.Code != 200 || !strings.Contains(w.Body.String(), "event: done") || !strings.Contains(w.Body.String(), "first model finished") || calls != 2 {
		t.Fatalf("first run %d calls=%d: %s", w.Code, calls, w.Body)
	}
	w = httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(`{"prompt":"again"}`)))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "second model answered") {
		t.Fatalf("next send %d: %s", w.Code, w.Body)
	}
}

func TestLazyModelDiscovery(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/v1/models" || r.Header.Get("x-opencode-session") == "" || r.UserAgent() != "qwork" || r.Header.Get("Authorization") != "Bearer gateway-key" {
			t.Errorf("wrong OpenCode Go discovery request: %s %s", r.Method, r.URL.Path)
		}
		switch calls.Add(1) {
		case 1:
			http.Error(w, "private upstream error", 503)
		case 2:
			fmt.Fprint(w, `{"missing":[]}`)
		default:
			fmt.Fprint(w, `{"data":[{"id":" z "},{"id":"z"},{"id":"default"},{"id":""}]}`)
		}
	}))
	defer upstream.Close()
	cfg := testConfig()
	cfg.Providers = []config.Provider{{Name: "opencode-go", Model: "default", BaseURL: upstream.URL + "/v1", APIKey: "gateway-key"}}
	s, err := NewWithLogger(cfg, t.TempDir(), "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	list := func(provider string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/providers/"+provider+"/models", nil))
		return w
	}
	if list("echo").Code != 200 || list("unknown").Code != 404 || configRequest(s, "GET", "").Code != 200 || calls.Load() != 0 {
		t.Fatal("unexpected eager lookup")
	}
	for i := 0; i < 2; i++ {
		w := list("opencode-go")
		if w.Code != 502 || strings.Contains(w.Body.String(), "private upstream error") {
			t.Fatalf("failed lookup %d: %s", w.Code, w.Body)
		}
	}
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := list("opencode-go")
			if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `["default","z"]` {
				t.Errorf("models %d: %s", w.Code, w.Body)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 3 {
		t.Fatalf("concurrent discovery upstream calls = %d", calls.Load())
	}
}

func TestEmptyModelCatalogIsCached(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer local-key" {
			t.Error("missing configured Ollama credential")
		}
		calls.Add(1)
		fmt.Fprint(w, `{"models":[]}`)
	}))
	defer upstream.Close()
	cfg := testConfig()
	cfg.Provider = config.Provider{Name: "ollama", Model: "fallback", BaseURL: upstream.URL, APIKey: "local-key"}
	settings, err := newWebSettings(cfg, filepath.Join(t.TempDir(), "selection.json"))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		ids, err := settings.models(context.Background(), settings.entry("ollama"))
		if err != nil || !reflect.DeepEqual(ids, []string{"fallback"}) {
			t.Fatalf("empty model catalog: %v, %v", ids, err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream calls = %d", calls.Load())
	}
}

func TestWorkspaceImageChoice(t *testing.T) {
	cfg := testConfig()
	cfg.ImageGen = config.ImageGen{Provider: "openai", Providers: map[string]config.ImageProvider{
		"openai": {Model: "gpt-image-1.5", Key: "private-test-key"},
		"gemini": {Model: "gemini-3.1-flash-image", Key: "private-test-key"},
	}}
	root := t.TempDir()
	start := func() *Server {
		s, err := New(cfg, root, "test")
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := start()
	check := func(want string) {
		t.Helper()
		w := configRequest(s, "GET", "")
		if w.Code != 200 || strings.Contains(w.Body.String(), "private-test-key") || !strings.Contains(w.Body.String(), `"image_active":"`+want+`"`) {
			t.Fatal(w.Body)
		}
		reg, err := s.tools.ForSession("settings")
		if err != nil {
			t.Fatal(err)
		}
		s.applyImageChoice(reg, s.settings.snapshot().Image)
		if reg.ImageModel() != want {
			t.Fatal(reg.ImageModel())
		}
	}
	put := func(extra string, code int) {
		t.Helper()
		w := configRequest(s, "PUT", `{"provider":"echo","model":"echo"`+extra+`}`)
		if w.Code != code {
			t.Fatal(w.Code, w.Body)
		}
	}
	check("openai/gpt-image-1.5")
	put(`,"image_choice":"off"`, 200)
	put("", 200)
	s = start()
	check("")
	put(`,"image_choice":"unconfigured"`, 400)
	check("")
	put(`,"image_choice":"gemini/gemini-3.1-flash-image"`, 200)
	s = start()
	check("gemini/gemini-3.1-flash-image")
	delete(cfg.ImageGen.Providers, "gemini")
	s = start()
	check("")
	put(`,"image_choice":""`, 200)
	check("openai/gpt-image-1.5")
}

func TestImageConfigWithKeyFile(t *testing.T) {
	dir := t.TempDir()
	testutil.WriteKey(t, filepath.Join(dir, "private.key"), "fixture-secret\n")
	for _, model := range []string{"gpt-image-2.6-flare", "future-image-model", "   "} {
		t.Run(model, func(t *testing.T) {
			path := filepath.Join(dir, "qwork.toml")
			data := fmt.Sprintf(`[image_gen]
provider = "openai"
[image_gen.openai]
model = %q
api_key_path = "private.key"
`, model)
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			loaded, _, err := config.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			cfg := testConfig()
			cfg.ImageGen = loaded.ImageGen
			s, err := New(cfg, t.TempDir(), "test")
			if err != nil {
				t.Fatal(err)
			}
			w := configRequest(s, "GET", "")
			if w.Code != 200 || strings.Contains(w.Body.String(), "fixture-secret") || strings.Contains(w.Body.String(), "private.key") {
				t.Fatal("config request failed or exposed private key details")
			}
			var got struct {
				Options []string `json:"image_options"`
				Default string   `json:"image_default"`
				Active  string   `json:"image_active"`
				Warning string   `json:"image_warning"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if strings.TrimSpace(model) == "" {
				if len(got.Options) != 0 || got.Default != "" || got.Active != "" || !strings.Contains(got.Warning, "needs a model") {
					t.Fatalf("unexpected unavailable config %+v", got)
				}
				return
			}
			want := "openai/" + model
			if !reflect.DeepEqual(got.Options, []string{want}) || got.Default != want || got.Active != want || got.Warning != "" {
				t.Fatalf("unexpected image config %+v", got)
			}
		})
	}
}

func TestPerChatAndFollowUpModels(t *testing.T) {
	root := t.TempDir()
	cfg := testConfig()
	cfg.Providers = []config.Provider{{Name: "openai", Model: "alternate", APIKey: "local-test"}}
	start := func() *Server {
		t.Helper()
		s, err := New(cfg, root, "test")
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := start()
	recorder := &followUpRecorder{}
	s.settings.entry("openai").client = recorder
	request := func(method, path, body string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if strings.HasSuffix(path, "/chat") {
			r.Header.Set("Accept", "text/event-stream")
		}
		s.Handler().ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	create := func() string {
		t.Helper()
		var out struct{ ID string }
		if err := json.Unmarshal([]byte(request("POST", "/api/sessions", "{}", 200)), &out); err != nil || out.ID == "" {
			t.Fatal(err)
		}
		return out.ID
	}
	first, second := create(), create()
	main := "?session=" + first
	chat := "/api/sessions/" + first
	const alternate = `{"provider":"openai","model":"alternate","thinking_level":"high"}`
	const echo = `{"provider":"echo","model":"echo","thinking_level":""}`
	request("PUT", "/api/config"+main, alternate, 200)
	request("POST", chat+"/chat", `{"prompt":"start"}`, 200)
	if recorder.req.Model != "alternate" || recorder.req.ThinkingLevel != "high" {
		t.Fatal("main used the wrong model or effort")
	}
	fork := func(body string) string {
		t.Helper()
		result := request("POST", chat+"/follow-up", body, 200)
		var out struct {
			ID string `json:"branch_id"`
		}
		if err := json.NewDecoder(strings.NewReader(result)).Decode(&out); err != nil || out.ID == "" {
			t.Fatal(result)
		}
		return out.ID
	}
	firstBranch := fork(`{"index":1,"prompt":"inherited"}`)
	secondBranch := fork(`{"index":1,"prompt":"override","model_choice":` + echo + `}`)
	nested := fork(fmt.Sprintf(`{"index":0,"parent_id":%q,"prompt":"nested"}`, firstBranch))
	branch := func(id string) string { return main + "&branch=" + id }
	request("PUT", "/api/config"+branch(firstBranch), echo, 200)
	request("PUT", "/api/config", alternate, 200)
	request("PUT", "/api/config"+branch("missing"), echo, 404)
	request("GET", "/api/config?session="+second+"&branch="+firstBranch, "", 404)
	request("PUT", "/api/config"+main, `{"provider":"echo","model":"echo","image_choice":"off"}`, 400)
	request("POST", chat+"/follow-up", `{"index":1,"prompt":"invalid","model_choice":{"provider":"missing","model":"x"}}`, 400)
	if all, err := s.store.Branches(first); err != nil || len(all) != 3 {
		t.Fatal("invalid choice created a branch", err)
	}
	s = start()
	check := func(scope, want string) {
		t.Helper()
		var got selection
		raw := request("GET", "/api/config"+scope, "", 200)
		if strings.Contains(raw, first) || strings.Contains(raw, second) {
			t.Fatal("config exposed other conversation IDs")
		}
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatal(err)
		}
		var expected selection
		if err := json.Unmarshal([]byte(want), &expected); err != nil {
			t.Fatal(err)
		}
		if got != expected {
			t.Fatalf("scope %s got %+v, want %+v", scope, got, expected)
		}
	}
	check(main, alternate)
	check("?session="+second, echo)
	check(branch(firstBranch), echo)
	check(branch(secondBranch), echo)
	check(branch(nested), alternate)
	check("?session="+create(), alternate)
	result := request("POST", chat+"/follow-up", fmt.Sprintf(`{"branch_id":%q,"revision":1,"prompt":"continue"}`, firstBranch), 200)
	if !strings.Contains(result, "echo: continue") {
		t.Fatalf("wrong continuation: %s", result)
	}
	if raw := request("GET", "/api/context"+branch(firstBranch), "", 200); !strings.Contains(raw, `"provider":"echo"`) {
		t.Fatal(raw)
	}
	request("DELETE", chat, "", 200)
	data, err := os.ReadFile(s.settings.path)
	if err != nil || bytes.Contains(data, []byte(first)) {
		t.Fatal("orphaned selection", err)
	}
	check("?session="+second, echo)
}
