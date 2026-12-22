package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DemonGiggle/qwork/internal/config"
)

func TestManageProviders(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "custom.toml")
	initial := "# keep this\n[agent]\nmax_steps = 17\n[provider]\nname = 'echo' # offline\n"
	if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "work.key"), []byte("work-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PERSONAL_GO", "personal-secret")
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
		if strings.Contains(w.Body.String(), "secret") || strings.Contains(w.Body.String(), "work.key") || strings.Contains(w.Body.String(), "PERSONAL_GO") {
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
	work := providerForm{ID: "work", Type: "opencode-go", Auth: "file", Credential: "work.key", URL: upstream.URL + "/v1"}
	home := providerForm{ID: "home", Type: "opencode-go", Auth: "env", Credential: "PERSONAL_GO", URL: work.URL}
	for _, f := range []providerForm{work, home, {ID: "gpu1", Type: "ollama", URL: upstream.URL + "/gpu1", Auth: "none"}, {ID: "gpu2", Type: "ollama", URL: upstream.URL + "/gpu2", Auth: "none"}} {
		call("POST", "providers", f, 200)
	}
	call("POST", "providers", work, 409)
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
	choice, client, secrets := s.settings.capture()
	if choice.Provider != "work" || client.Name() != "opencode-go" || !strings.Contains(strings.Join(secrets, ","), "work-secret") {
		t.Fatal("wrong active client or redaction values")
	}
	work.Auth, work.Credential, work.Name = "keep", "", "Work #1"
	call("PUT", "providers/work", work, 200)
	call("POST", "providers/test", work, 200)
	work.URL += "/other"
	call("POST", "providers/test", work, 400)
	call("PUT", "providers/work", work, 400)
	s = start()
	if got := call("GET", "config", nil, 200); !strings.Contains(got, "Work #1") || s.settings.snapshot().Provider != "work" {
		t.Fatal(got)
	}
	data, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(data), initial) || strings.Contains(string(data), "secret") {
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
