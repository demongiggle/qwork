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
	"github.com/DemonGiggle/qwork/internal/testutil"
)

func TestStoredAPIKey(t *testing.T) {
	store := testutil.FakeStore(t)
	root := t.TempDir()
	path := filepath.Join(root, "qwork.toml")
	if err := os.WriteFile(path, []byte("[provider]\nname = 'echo'\n"), 0600); err != nil {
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
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret-one" {
			t.Error("wrong credential")
		}
		fmt.Fprint(w, `{"data":[{"id":"model"}]}`)
	}))
	defer upstream.Close()
	t.Setenv("OPENAI_API_KEY", "ambient-secret")
	f := providerForm{ID: "other", Type: "openai", URL: upstream.URL, Model: "model", Auth: "store", Credential: "secret-one"}
	call := func(method, route string, status int) string {
		t.Helper()
		body, _ := json.Marshal(f)
		req := httptest.NewRequest(method, "http://localhost:7788/api/"+route, strings.NewReader(string(body)))
		req.RemoteAddr = "127.0.0.1:1000"
		req.Header.Set("Origin", "http://localhost:7788")
		req.Header.Set("X-Qwork-Approval", "1")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, req)
		if w.Code != status || strings.Contains(w.Body.String(), "secret-") || strings.Contains(w.Body.String(), "api_key_ref") {
			t.Fatalf("%s %s returned %d or leaked credentials", method, route, w.Code)
		}
		return w.Body.String()
	}
	call("POST", "providers/test", 200)
	if store.Count() != 0 {
		t.Fatal("test persisted key")
	}
	store.Locked = true
	call("POST", "providers", 400)
	store.Locked = false
	call("POST", "providers", 200)
	if !strings.Contains(call("GET", "providers", 200), `"auth":"store"`) {
		t.Fatal("missing authentication type")
	}
	verify := func(want string) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil || strings.Contains(string(data), "secret-") || !strings.Contains(string(data), "api_key_ref") || store.Count() != 1 {
			t.Fatal("unexpected persisted key state")
		}
		loaded, _, err := config.Load(path)
		if err != nil || len(loaded.Providers) != 1 || loaded.Providers[0].APIKey != want {
			t.Fatal("wrong key on restart", err)
		}
		raw := loaded.RawProviders()[1]
		raw.BaseURL += "/other"
		if p, err := loaded.Resolve(raw); err == nil || p.APIKey != "" {
			t.Fatal("stored key followed endpoint change")
		}
	}
	verify("secret-one")
	store.Locked = true
	locked, _, err := config.Load(path)
	if err != nil || locked.Providers[0].KeyError == nil || locked.Providers[0].APIKey != "" {
		t.Fatal("locked key used ambient credentials or prevented startup")
	}
	if _, err := newWebSettings(locked, filepath.Join(root, "missing")); err != nil {
		t.Fatal(err)
	}
	store.Locked = false
	f.Auth, f.Credential = "keep", ""
	call("POST", "providers/test", 200)
	call("PUT", "providers/other", 200)
	verify("secret-one")
	f.Auth, f.Credential = "store", "secret-two"
	call("PUT", "providers/other", 200)
	verify("secret-two")
	call("DELETE", "providers/other", 200)
	if store.Count() != 0 {
		t.Fatal("credential left after delete")
	}
	if err := os.WriteFile(path, []byte("# external edit"), 0600); err != nil {
		t.Fatal(err)
	}
	call("POST", "providers", 409)
	if store.Count() != 0 {
		t.Fatal("failed commit leaked credential")
	}
}
