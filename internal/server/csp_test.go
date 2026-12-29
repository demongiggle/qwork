package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBrowserPolicies(t *testing.T) {
	s, err := New(testConfig(), t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, scripts, connect string
	}{
		{"/", "'self'", "'self' blob:"},
		{"/office-worker.js", "'self' 'wasm-unsafe-eval'", "'self'"},
		{"/pdf.worker-6.5.438.mjs?csp=1", "'self'", "'self'"},
		{"/app.js", "'self'", "'self'"},
		{"/widget.html", "'unsafe-inline'", "'none'"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if w.Code != http.StatusOK || w.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Fatalf("unexpected response %d %v", w.Code, w.Header())
			}
			directives := map[string]string{}
			for _, rule := range strings.Split(w.Header().Get("Content-Security-Policy"), ";") {
				key, value, _ := strings.Cut(strings.TrimSpace(rule), " ")
				directives[key] = value
			}
			check := func(key, want string) {
				t.Helper()
				got, ok := directives[key]
				if !ok && key == "connect-src" {
					got = directives["default-src"]
				}
				if got != want {
					t.Errorf("%s = %q, want %q", key, got, want)
				}
			}
			check("default-src", "'none'")
			check("script-src", tc.scripts)
			check("connect-src", tc.connect)
			if tc.path == "/" {
				check("frame-ancestors", "'none'")
				check("form-action", "'none'")
				check("worker-src", "'self'")
				check("img-src", "'self' data: blob:")
				check("font-src", "'self'")
			}
			if tc.path == "/widget.html" {
				check("sandbox", "allow-scripts")
				check("frame-ancestors", "'self'")
				check("form-action", "'none'")
			}
		})
	}
}
