package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DemonGiggle/qwork/internal/chatgptoauth"
	"github.com/DemonGiggle/qwork/internal/testutil"
)

// stateEchoReader answers the callback prompt by echoing back the state from
// the already-printed authorize URL, proving the paste-back round trip. It
// includes the issued client the spec returns on new registration.
type stateEchoReader struct {
	t      *testing.T
	stdout *bytes.Buffer
	sent   bool
}

func (r *stateEchoReader) Read(p []byte) (int, error) {
	if r.sent {
		return 0, io.EOF
	}
	r.sent = true
	raw := r.stdout.String()
	idx := strings.Index(raw, "state=")
	if idx < 0 {
		r.t.Fatal("authorize URL not printed before prompt")
	}
	state := raw[idx+len("state="):]
	if end := strings.IndexAny(state, " \n"); end >= 0 {
		state = state[:end]
	}
	state, _ = url.QueryUnescape(state)
	url := "http://127.0.0.1:1455/auth/callback?code=TESTCODE&state=" + url.QueryEscape(state) + "&client_id=oaiapp_test123&scope=openid+profile+email\n"
	return copy(p, url), nil
}

type loginStubDoer struct{ t *testing.T }

func (d loginStubDoer) Do(*http.Request) (*http.Response, error) {
	d.t.Fatal("token endpoint must not be called")
	return nil, nil
}

func chatgptoauthStubDoer(t *testing.T) chatgptoauth.Doer { return loginStubDoer{t: t} }

// stubBrowser records authorization URLs instead of launching a real browser,
// so tests never pop the ChatGPT login page.
func stubBrowser(t *testing.T) *[]string {
	t.Helper()
	var opened []string
	prev := loginOpenBrowser
	loginOpenBrowser = func(target string) error { opened = append(opened, target); return nil }
	t.Cleanup(func() { loginOpenBrowser = prev })
	return &opened
}

func assertAuthorizeURLOpened(t *testing.T, opened []string) {
	t.Helper()
	if len(opened) != 1 {
		t.Fatalf("browser opened %d times, want 1 (%v)", len(opened), opened)
	}
	if !strings.Contains(opened[0], "auth.openai.com/api/accounts/authorize") {
		t.Fatalf("browser opened %q, want authorize URL", opened[0])
	}
}

func TestChatGPTLoginFlowSavesTokens(t *testing.T) {
	testutil.FakeStore(t)
	opened := stubBrowser(t)
	oldExchange := loginExchange
	oldVerify := loginVerify
	defer func() { loginExchange = oldExchange; loginVerify = oldVerify }()
	loginExchange = func(ctx context.Context, do chatgptoauth.Doer, code, verifier, redirectURI, clientID string) (chatgptoauth.Tokens, error) {
		if code != "TESTCODE" || verifier == "" {
			t.Fatalf("exchange got code=%q verifier=%q", code, verifier)
		}
		if clientID != "oaiapp_test123" {
			t.Fatalf("exchange clientID=%q", clientID)
		}
		if !strings.HasPrefix(redirectURI, "http://127.0.0.1:") || !strings.HasSuffix(redirectURI, "/auth/callback") {
			t.Fatalf("redirectURI=%q", redirectURI)
		}
		return chatgptoauth.Tokens{
			AccessToken:  "a1",
			RefreshToken: "r1",
			IDToken:      "idt-1",
			ExpiresIn:    3600,
			ExpiresAt:    time.Now().Add(time.Hour).Unix(),
			TokenType:    "Bearer",
			Scopes:       []string{"openid", "profile", "email", "offline_access", "resource.invoke", "chatgpt.tokens.use.direct"},
			SavedAt:      time.Now().UTC().Format(time.RFC3339),
			ClientID:     clientID,
		}, nil
	}
	loginVerify = func(ctx context.Context, do chatgptoauth.Doer, idToken, nonce, clientID string) (chatgptoauth.Claims, error) {
		if idToken != "idt-1" || clientID != "oaiapp_test123" || nonce == "" {
			t.Fatalf("verify got idToken=%q nonce=%q client=%q", idToken, nonce, clientID)
		}
		return chatgptoauth.Claims{Issuer: chatgptoauth.Issuer, Subject: "sub-1", Email: "user@example.com"}, nil
	}
	var stdout bytes.Buffer
	stdin := &stateEchoReader{t: t, stdout: &stdout}
	path := filepath.Join(t.TempDir(), "chatgpt-oauth.json")
	// stubDoer is unused by the stubbed exchange but satisfies the signature.
	if err := ChatGPTLogin(context.Background(), path, stdin, &stdout, chatgptoauthStubDoer(t)); err != nil {
		t.Fatal(err)
	}
	assertAuthorizeURLOpened(t, *opened)
	out := stdout.String()
	if !strings.Contains(out, "auth.openai.com/api/accounts/authorize") || !strings.Contains(out, "Saved") {
		t.Fatalf("output = %q", out)
	}
	if strings.Contains(out, "localhost") {
		t.Fatalf("must not use localhost: %q", out)
	}
	got, err := chatgptoauth.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.AccessToken != "a1" || got.ClientID != "oaiapp_test123" || got.Subject != "sub-1" {
		t.Fatalf("saved = %+v", got)
	}
	if !got.HasPlanScope() {
		t.Fatalf("saved scopes = %+v", got.Scopes)
	}
	if got.ExtAgentHostID == "" || got.IDToken != "idt-1" {
		t.Fatalf("saved identity = %+v", got)
	}
}

func TestChatGPTLoginFlowRejectsDeniedCallback(t *testing.T) {
	testutil.FakeStore(t)
	opened := stubBrowser(t)
	called := false
	oldExchange := loginExchange
	defer func() { loginExchange = oldExchange }()
	loginExchange = func(ctx context.Context, do chatgptoauth.Doer, code, verifier, redirectURI, clientID string) (chatgptoauth.Tokens, error) {
		called = true
		return chatgptoauth.Tokens{}, nil
	}
	var stdout bytes.Buffer
	path := filepath.Join(t.TempDir(), "chatgpt-oauth.json")
	err := ChatGPTLogin(context.Background(), path, strings.NewReader("http://127.0.0.1:1455/auth/callback?error=access_denied\n"), &stdout, chatgptoauthStubDoer(t))
	if err == nil {
		t.Fatal("expected authorization error")
	}
	if called {
		t.Fatal("exchange must not run after denied callback")
	}
	assertAuthorizeURLOpened(t, *opened)
}

func TestChatGPTLoginFlowRejectsMismatchedClient(t *testing.T) {
	testutil.FakeStore(t)
	opened := stubBrowser(t)
	oldExchange := loginExchange
	oldVerify := loginVerify
	defer func() { loginExchange = oldExchange; loginVerify = oldVerify }()
	// Seed a registration for account A.
	dir := t.TempDir()
	path := filepath.Join(dir, "chatgpt-oauth.json")
	seed := chatgptoauth.Tokens{
		AccessToken: "old", RefreshToken: "old-r", IDToken: "old-idt",
		ClientID: "oaiapp_aaaa", Subject: "sub-a", Issuer: chatgptoauth.Issuer,
		Email: "a@example.com", ExtAgentHostID: "urn:uuid:host-1",
		ExpiresIn: 3600, ExpiresAt: time.Now().Add(time.Hour).Unix(),
		Scopes: []string{"openid", "chatgpt.tokens.use.direct"}, SavedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if err := chatgptoauth.Save(path, seed); err != nil {
		t.Fatal(err)
	}
	loginExchange = func(ctx context.Context, do chatgptoauth.Doer, code, verifier, redirectURI, clientID string) (chatgptoauth.Tokens, error) {
		t.Fatal("exchange must not run after mismatched client")
		return chatgptoauth.Tokens{}, nil
	}
	loginVerify = func(ctx context.Context, do chatgptoauth.Doer, idToken, nonce, clientID string) (chatgptoauth.Claims, error) {
		t.Fatal("verify must not run after mismatched client")
		return chatgptoauth.Claims{}, nil
	}
	var stdout bytes.Buffer
	stdin := &stateEchoReader{t: t, stdout: &stdout} // returns oaiapp_test123, not oaiapp_aaaa
	err := ChatGPTLogin(context.Background(), path, stdin, &stdout, chatgptoauthStubDoer(t))
	if err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("err = %v, want client mismatch", err)
	}
	assertAuthorizeURLOpened(t, *opened)
	for _, output := range []string{stdout.String(), (*opened)[0]} {
		if strings.Contains(output, "old-idt") || strings.Contains(output, "login_hint") || strings.Contains(output, "id_token_hint") {
			t.Fatal("returning login exposed saved credentials")
		}
	}
}

// Drive the real HTTP handler and loopback listener. Only the calls that
// would send a code to OpenAI or fetch its keys are stubbed.
func TestChatGPTBrowserLogin(t *testing.T) {
	testutil.FakeStore(t)
	t.Chdir(t.TempDir())
	opened := stubBrowser(t)
	oldExchange, oldVerify := loginExchange, loginVerify
	t.Cleanup(func() { loginExchange, loginVerify = oldExchange, oldVerify })
	loginExchange = func(_ context.Context, _ chatgptoauth.Doer, code, verifier, redirect, client string) (chatgptoauth.Tokens, error) {
		if client != "oaiapp_test" || verifier == "" || redirect == "" {
			t.Error("missing registration or PKCE parameters")
		}
		if code == "expired" {
			return chatgptoauth.Tokens{}, errors.New("invalid_grant")
		}
		if code != "valid" {
			t.Error("unexpected exchange")
		}
		return chatgptoauth.Tokens{AccessToken: "private-access", IDToken: "private-id", Scopes: []string{chatgptoauth.PlanScope}}, nil
	}
	loginVerify = func(_ context.Context, _ chatgptoauth.Doer, _, _, _ string) (chatgptoauth.Claims, error) {
		return chatgptoauth.Claims{Subject: "test-user", Email: "private@example.com"}, nil
	}
	s, err := NewWithLogger(testConfig(), ".", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	client := &http.Client{Timeout: 5 * time.Second}
	checkStatus := func(want bool) {
		t.Helper()
		unapproved, err := client.Get(ts.URL + "/api/chatgpt/status")
		if err != nil {
			t.Fatal(err)
		}
		unapproved.Body.Close()
		if unapproved.StatusCode != 403 {
			t.Fatalf("unapproved status response %d, want 403", unapproved.StatusCode)
		}
		req, _ := http.NewRequest("GET", ts.URL+"/api/chatgpt/status", nil)
		req.Header.Set("X-Qwork-Approval", "1")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("status returned %s %v: %s", resp.Status, resp.Header, body)
		}
		if strings.Contains(string(body), "private") {
			t.Fatalf("status leaked credentials: %s", body)
		}
		var got map[string]bool
		if err := json.Unmarshal(body, &got); err != nil || len(got) != 1 || got["signed_in"] != want {
			t.Fatalf("status = %s, want signed_in=%v", body, want)
		}
	}
	checkStatus(false)
	start := func() *json.Decoder {
		t.Helper()
		req, _ := http.NewRequest("POST", ts.URL+"/api/chatgpt/login", nil)
		req.Header.Set("Origin", ts.URL)
		req.Header.Set("X-Qwork-Approval", "1")
		req.Header.Set("Accept", "application/x-ndjson")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Content-Type") != "application/x-ndjson" {
			t.Fatalf("login returned %s, %v", resp.Status, resp.Header)
		}
		return json.NewDecoder(resp.Body)
	}
	authorize := func(dec *json.Decoder, clientID string, params url.Values) string {
		t.Helper()
		var event struct {
			URL string `json:"authorize_url"`
		}
		if err := dec.Decode(&event); err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(event.URL)
		if err != nil || !strings.HasPrefix(event.URL, chatgptoauth.AuthorizeEndpoint+"?") || strings.Contains(event.URL, "private") {
			t.Fatal("invalid or sensitive authorization URL")
		}
		q := u.Query()
		if q.Get("client_id") != clientID || q.Get("state") == "" || q.Has("id_token_hint") || q.Has("login_hint") {
			t.Fatal("wrong client, state or account hints")
		}
		params.Set("state", q.Get("state"))
		resp, err := client.Get(q.Get("redirect_uri") + "?" + params.Encode())
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || !bytes.Contains(body, []byte("Return to QWork")) || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("callback response: %v %q", err, body)
		}
		return q.Get("state")
	}
	dec := start()
	first := authorize(dec, chatgptoauth.DynamicClientID, url.Values{"client_id": {"oaiapp_test"}, "code": {"expired"}})
	if next := authorize(dec, "oaiapp_test", url.Values{"code": {"valid"}}); first == next {
		t.Fatal("expired grant reused state")
	}
	var result map[string]any
	if err := dec.Decode(&result); err != nil || len(result) != 1 || result["signed_in"] != true {
		t.Fatalf("login did not complete: %v", err)
	}
	saved, err := chatgptoauth.Load("")
	if err != nil || saved.ClientID != "oaiapp_test" || saved.Subject != "test-user" {
		t.Fatalf("registration not saved: %v", err)
	}
	checkStatus(true)
	dec = start()
	authorize(dec, "oaiapp_test", url.Values{"error": {"access_denied"}, "error_description": {"private-message"}})
	var failure map[string]string
	if err := dec.Decode(&failure); err != nil || !strings.Contains(failure["error"], "denied") || strings.Contains(failure["error"], "private") {
		t.Fatalf("expected safe denial message: %v", err)
	}
	if len(*opened) != 0 {
		t.Fatal("web login launched a browser on the server")
	}
	for _, approved := range []bool{false, true} {
		req, _ := http.NewRequest("POST", ts.URL+"/api/chatgpt/logout", nil)
		req.Header.Set("Origin", ts.URL)
		want := 403
		if approved {
			req.Header.Set("X-Qwork-Approval", "1")
			want = 200
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("logout response %d", resp.StatusCode)
		}
		_, err = chatgptoauth.Load("")
		if approved != (errors.Is(err, os.ErrNotExist)) {
			t.Fatal("unexpected login state", err)
		}
		checkStatus(!approved)
	}
}

func TestChatGPTStatusLegacyAndLocked(t *testing.T) {
	store := testutil.FakeStore(t)
	t.Chdir(t.TempDir())
	s, err := NewWithLogger(testConfig(), ".", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	getStatus := func() bool {
		t.Helper()
		req := httptest.NewRequest("GET", "http://localhost:7788/api/chatgpt/status", nil)
		req.RemoteAddr = "127.0.0.1:9999"
		req.Header.Set("X-Qwork-Approval", "1")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("status = %d: %s", w.Code, w.Body)
		}
		var got map[string]bool
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got["signed_in"]
	}
	// Legacy credentials require re-signing in.
	if err := chatgptoauth.Save("", chatgptoauth.Tokens{AccessToken: "legacy", ClientID: chatgptoauth.LegacyClientID}); err != nil {
		t.Fatal(err)
	}
	if getStatus() {
		t.Fatal("legacy token reported signed_in=true")
	}
	// Valid credentials report signed_in=true unless the OS store is locked.
	if err := chatgptoauth.Save("", chatgptoauth.Tokens{AccessToken: "valid", ClientID: "oaiapp_valid"}); err != nil {
		t.Fatal(err)
	}
	if !getStatus() {
		t.Fatal("valid token reported signed_in=false")
	}
	store.Locked = true
	if getStatus() {
		t.Fatal("locked store reported signed_in=true")
	}
	store.Locked = false
	if !getStatus() {
		t.Fatal("unlocked store reported signed_in=false")
	}
}
