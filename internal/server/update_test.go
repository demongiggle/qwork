package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DemonGiggle/qwork/internal/update"
)

func TestUpdateBoundary(t *testing.T) {
	s := &Server{mux: http.NewServeMux(), updates: update.New("dev")}
	s.routes()
	for _, tc := range []struct {
		method, action, peer, host, origin, site string
		want                                     int
	}{
		{"GET", "status", "127.0.0.1:42", "localhost:7788", "", "same-origin", 200},
		{"GET", "status", "[::1]:42", "[::1]:7788", "http://[::1]:7788", "", 200},
		{"GET", "status", "192.0.2.1:42", "localhost", "", "", 403},
		{"GET", "status", "127.0.0.1:42", "example.org", "", "", 403},
		{"GET", "status", "127.0.0.1:42", "localhost", "", "cross-site", 403},
		{"POST", "install", "127.0.0.1:42", "localhost", "", "", 403},
		{"POST", "check", "127.0.0.1:42", "localhost", "http://localhost:8000", "", 403},
		{"POST", "install", "127.0.0.1:42", "localhost", "https://localhost", "", 403},
		{"POST", "check", "127.0.0.1:42", "localhost", "http://localhost", "same-origin", 502},
		{"POST", "automatic", "127.0.0.1:42", "localhost", "", "", 403},
		{"POST", "automatic", "127.0.0.1:42", "localhost", "http://localhost", "same-origin", 400},
		{"POST", "channel", "127.0.0.1:42", "localhost", "", "", 403},
		{"POST", "channel", "127.0.0.1:42", "localhost", "http://localhost", "same-origin", 400},
	} {
		r := httptest.NewRequest(tc.method, "/api/update/"+tc.action, nil)
		r.RemoteAddr, r.Host = tc.peer, tc.host
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Sec-Fetch-Site", tc.site)
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, r)
		if w.Code != tc.want || tc.want == 200 && !strings.Contains(w.Body.String(), `"enabled":false`) {
			t.Errorf("%+v: %d %s", tc, w.Code, w.Body)
		}
	}
	for _, body := range []string{`{}`, `{"channel":"nightly"}`} {
		r := httptest.NewRequest("POST", "/api/update/channel", strings.NewReader(body))
		r.RemoteAddr, r.Host = "127.0.0.1:42", "localhost"
		r.Header.Set("Origin", "http://localhost")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, r)
		if w.Code != 400 {
			t.Errorf("channel %s: %d %s", body, w.Code, w.Body)
		}
	}
	// Valid channel request on a dev build fails cleanly via update manager.
	r := httptest.NewRequest("POST", "/api/update/channel", strings.NewReader(`{"channel":"beta"}`))
	r.RemoteAddr, r.Host = "127.0.0.1:42", "localhost"
	r.Header.Set("Origin", "http://localhost")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, r)
	if w.Code != 502 {
		t.Errorf("dev beta channel: %d %s", w.Code, w.Body)
	}
}
