package server

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAchievementRoutes(t *testing.T) {
	dir := t.TempDir()
	srv, err := New(testConfig(), dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	const origin = "http://localhost:7788"
	request := func(method, path, from, body string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, origin+path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set("Origin", from)
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s returned %d", method, path, w.Code)
		}
		return w.Body.String()
	}
	const endpoint = "/api/achievements"
	const key = "1234567890abcdef1234567890abcdef"
	const batch = `[{"action":"chat","key":"` + key + `"}]`
	request("POST", endpoint, "https://untrusted.example", batch, 403)
	request("POST", endpoint, origin, batch+batch, 400)
	request("POST", endpoint, origin, `[{"action":"chat","key":"private.txt"}]`, 400)
	request("POST", endpoint, origin, `[{"action":"pip_install","key":"`+key+`"}]`, 400)
	request("POST", endpoint, origin, batch, 200)
	v := request("GET", endpoint, origin, "", 200)
	if strings.Contains(v, key) || !strings.Contains(v, `"xp":35,`) {
		t.Fatal("unexpected public progress")
	}
	path := filepath.Join(dir, ".qwork", "achievements", "progress.json")
	if err := os.WriteFile(path, []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	srv, err = New(testConfig(), dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	request("GET", endpoint, origin, "", 503)
	request("POST", endpoint, origin, batch, 503)
	request("POST", "/api/sessions", origin, "{}", 200)
	request("GET", "/api/config", origin, "", 200)
}
