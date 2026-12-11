package tools

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/DemonGiggle/qwork/internal/llm"
)

// fixtureWeb keeps production URL and redirect checks, but directs a public
// fixture hostname to a local httptest server.
func fixtureWeb(t *testing.T, handler http.HandlerFunc) *Registry {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	r, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	transport := r.web.client.Transport.(*http.Transport)
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	t.Cleanup(transport.CloseIdleConnections)
	r.web.client.Transport = fixtureTransport{transport}
	return r
}

type fixtureTransport struct{ base *http.Transport }

func (f fixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = "http"
	return f.base.RoundTrip(clone)
}

func webResult(t *testing.T, r *Registry, name string, args map[string]any) llm.ToolResult {
	t.Helper()
	res, err := r.ExecuteDetailed(context.Background(), call(name, args))
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestWebFetch(t *testing.T) {
	r := fixtureWeb(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/redirect":
			http.Redirect(w, req, "/html", http.StatusFound)
		case "/html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<html><head><title>Hidden title</title></head><body><h1>Hello &amp; 世界</h1><p>A <b>bold</b> word.</p><script>secretScript()</script><style>secretStyle</style></body></html>`)
		case "/text":
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, "plain\x1b[31m text")
		case "/json":
			if got := req.Header.Get("Accept"); !strings.Contains(got, "application/json") {
				t.Errorf("Accept %q missing application/json", got)
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			fmt.Fprint(w, `{"daily":{"temperature_2m_max":[21.5,22.0],"time":["2026-12-11","2026-12-12"]}}`)
		case "/json-suffix":
			w.Header().Set("Content-Type", "application/ld+json")
			fmt.Fprint(w, `{"@type":"Forecast","temp":18}`)
		case "/large":
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, strings.Repeat("世", maxOutput))
		case "/accepted":
			w.WriteHeader(http.StatusAccepted)
		case "/oversize":
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, strings.Repeat("x", webBodyLimit+1))
		case "/binary":
			w.Header().Set("Content-Type", "application/pdf")
			fmt.Fprint(w, "%PDF")
		case "/charset":
			w.Header().Set("Content-Type", "text/html; charset=iso-8859-1")
		case "/private":
			http.Redirect(w, req, "http://127.0.0.1/", http.StatusFound)
		case "/loop":
			http.Redirect(w, req, "/loop", http.StatusFound)
		case "/rate":
			w.WriteHeader(429)
		default:
			w.WriteHeader(500)
		}
	})

	for _, tc := range []struct {
		path, want string
		failure    bool
	}{
		{"/redirect", "Source: http://fixture.example/html", false},
		{"/html", "A bold word.", false},
		{"/text", "plain[31m text", false},
		{"/json", `"temperature_2m_max":[21.5,22.0]`, false},
		{"/json-suffix", `"temp":18`, false},
		{"/large", "[truncated:", false},
		{"/oversize", "2 MiB", true},
		{"/accepted", "HTTP 202", true},
		{"/binary", "unsupported web content type", true},
		{"/charset", "charset", true},
		{"/private", "public address", true},
		{"/loop", "redirect limit", true},
		{"/rate", "HTTP 429", true},
		{"/error", "HTTP 500", true},
	} {
		t.Run(tc.path, func(t *testing.T) {
			res := webResult(t, r, "web_fetch", map[string]any{"url": "http://fixture.example" + tc.path})
			if tc.failure {
				if !res.IsError || !strings.Contains(res.Content, tc.want) {
					t.Fatalf("got %q", res.Content)
				}
				return
			}
			if res.IsError || !strings.Contains(res.Content, tc.want) {
				t.Fatalf("got %q", res.Content)
			}
			if strings.Contains(res.Content, "secretScript") || strings.Contains(res.Content, "secretStyle") || strings.Contains(res.Content, "Hidden title") {
				t.Fatal(res.Content)
			}
			if len(res.Content) > maxOutput || !utf8.ValidString(res.Content) {
				t.Fatal("invalid output bounds or UTF-8")
			}
		})
	}
}

func TestWebFetchJSON(t *testing.T) {
	r := fixtureWeb(t, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		fmt.Fprint(w, `{"daily":{"time":["2026-12-11"],"temperature_2m_max":[21.5]}}`)
	})
	res := webResult(t, r, "web_fetch", map[string]any{"url": "http://fixture.example/forecast"})
	if res.IsError {
		t.Fatalf("json fetch failed: %q", res.Content)
	}
	for _, want := range []string{
		"Content-Type: application/json",
		"[Untrusted web content]",
		`"temperature_2m_max":[21.5]`,
		`"time":["2026-12-11"]`,
	} {
		if !strings.Contains(res.Content, want) {
			t.Fatalf("missing %q in %q", want, res.Content)
		}
	}
	if len(res.Content) > maxOutput || !utf8.ValidString(res.Content) {
		t.Fatal("invalid output bounds or UTF-8")
	}
}

func TestWebSearch(t *testing.T) {
	r := fixtureWeb(t, func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/html/" || req.URL.Query().Get("q") != "Go & documentation" {
			t.Errorf("request: %s", req.URL)
		}
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, ddgFixture)
	})
	res := webResult(t, r, "web_search", map[string]any{"query": "Go & documentation", "max_results": 1})
	if res.IsError || !strings.Contains(res.Content, "https://go.dev/doc/") || strings.Contains(res.Content, "Another result") {
		t.Fatalf("got %q", res.Content)
	}
	for _, args := range []map[string]any{{"query": " "}, {"query": "Go", "max_results": -1}, {"query": "Go", "max_results": 11}} {
		if res := webResult(t, r, "web_search", args); !res.IsError {
			t.Fatalf("accepted %v", args)
		}
	}
}

const ddgFixture = `<html><div class="result"><a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fgo.dev%2Fdoc%2F">Go <b>documentation</b></a><a class="result__snippet">Read &amp; learn Go.</a></div><div class="result"><a class="result__a" href="https://example.com/">Example</a><a class="result__snippet">Another result.</a></div></html>`

func TestDuckDuckGoParsing(t *testing.T) {
	for _, tc := range []struct {
		name, html string
		count      int
		failure    string
	}{
		{"results", ddgFixture, 2, ""},
		{"empty", `<div class="no-results__message">No results found.</div>`, 0, ""},
		{"challenge", `<form id="challenge-form" action="//duckduckgo.com/anomaly.js"><div class="anomaly-modal">Solve</div></form>`, 0, "challenge"},
		{"changed", `<html>New search interface</html>`, 0, "unrecognized"},
		{"malformed", `<a class="result__a" href="https://example.com">unfinished`, 0, "unrecognized"},
		{"unsafe", `<a class="result__a" href="javascript:alert(1)">bad</a>`, 0, "unrecognized"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			results, err := parseDuckDuckGo(context.Background(), tc.html, 5)
			if tc.failure != "" {
				if err == nil || !strings.Contains(err.Error(), tc.failure) {
					t.Fatalf("got %v, %v", results, err)
				}
				return
			}
			if err != nil || len(results) != tc.count {
				t.Fatalf("got %v, %v", results, err)
			}
			if tc.count > 0 && (results[0].URL != "https://go.dev/doc/" || results[0].Title != "Go documentation" || results[0].Snippet != "Read & learn Go.") {
				t.Fatal(results)
			}
		})
	}
}

func TestWebNetworkPolicy(t *testing.T) {
	for _, value := range []string{"127.0.0.1", "10.0.0.1", "172.16.0.1", "192.168.1.1", "169.254.169.254", "100.64.0.1", "0.0.0.1", "224.0.0.1", "240.0.0.1", "::1", "::ffff:127.0.0.1", "fc00::1", "fe80::1", "64:ff9b::a00:1", "2002:a00:1::"} {
		if publicWebIP(netip.MustParseAddr(value)) {
			t.Errorf("allowed %s", value)
		}
	}
	for _, value := range []string{"1.1.1.1", "8.8.8.8", "2606:4700:4700::1111"} {
		if !publicWebIP(netip.MustParseAddr(value)) {
			t.Errorf("rejected %s", value)
		}
	}
	for _, value := range []string{"file:///tmp/a", "ftp://example.com/a", "https://user:pass@example.com", "http://127.0.0.1", "http://[::1]", "/relative"} {
		u, _ := url.Parse(value)
		if validateWebURL(u) == nil {
			t.Errorf("allowed %s", value)
		}
	}
	if conn, err := publicDialContext(context.Background(), "tcp", "localhost:80"); err == nil {
		conn.Close()
		t.Fatal("allowed localhost DNS destination")
	}
}

// Opt-in smoke test; ordinary tests never depend on external search availability.
func TestWebLive(t *testing.T) {
	if os.Getenv("QWORK_TEST_WEB_LIVE") != "1" {
		t.Skip("set QWORK_TEST_WEB_LIVE=1 for live smoke test")
	}
	r, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"web_fetch", map[string]any{"url": "https://example.com"}},
		{"web_search", map[string]any{"query": "golang documentation"}},
	} {
		res := webResult(t, r, tc.name, tc.args)
		if res.IsError {
			t.Fatalf("%s: %s", tc.name, res.Content)
		}
		t.Log(res.Content)
	}
}

func TestWebTextExtraction(t *testing.T) {
	for _, tc := range []struct{ html, want string }{
		{"<p>Hello   <b>bold</b>\n world</p>", "Hello bold world"},
		{"<pre>  line\n    indent</pre>", "line\n    indent"},
		{"<p>Recover <b>unclosed", "Recover unclosed"},
	} {
		got, err := extractWebText(context.Background(), tc.html)
		if err != nil || got != tc.want {
			t.Fatalf("got %q, %v; want %q", got, err, tc.want)
		}
	}
	got, err := extractWebText(context.Background(), "<p>"+strings.Repeat("世", maxOutput)+"</p>")
	if err != nil || !strings.Contains(got, "[truncated:") || len(webOutput(got)) > maxOutput || !utf8.ValidString(webOutput(got)) {
		t.Fatalf("truncation failed: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := extractWebText(ctx, "<p>text</p>"); err == nil {
		t.Fatal("cancelled extraction should fail")
	}
}
