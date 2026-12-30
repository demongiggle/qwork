package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/DemonGiggle/qwork/internal/chatgptoauth"
	"github.com/DemonGiggle/qwork/internal/llm"
	"github.com/DemonGiggle/qwork/internal/secretstore"
)

// loginExchange swaps a code for tokens. Variable so tests can stub the token
// endpoint. clientID is the issued client from the callback.
var loginExchange = chatgptoauth.Exchange

// loginVerify checks the ID token against the published JWKS. Variable so
// tests can stub network verification.
var loginVerify = chatgptoauth.VerifyIDTokenWithFetch

// loginOpenBrowser launches the authorization URL in the user's browser.
// Variable so tests don't open a real browser on the ChatGPT login page.
var loginOpenBrowser = OpenBrowser
var loginMu sync.Mutex

// Only these messages may reach the UI. Underlying errors can contain OAuth
// callback parameters, token endpoint responses or local file paths.
type loginMessage string

func (m loginMessage) Error() string { return string(m) }

func loginFailure(message loginMessage, cause error) error {
	return fmt.Errorf("%w: %w", message, cause)
}

// ChatGPTLogin performs dynamic registration (or reauthorization when a
// registration already exists), exchanges the code, validates the ID token and
// plan scope, and saves the doc-shaped credential record.
func ChatGPTLogin(parent context.Context, oauthPath string, stdin io.Reader, stdout io.Writer, doer chatgptoauth.Doer) error {
	return chatGPTLogin(parent, oauthPath, stdin, stdout, doer, nil)
}

// For the provider manager, hand each attempt to the browser that made the
// request. The server may run under WSL or have no desktop browser at all.
func chatGPTLogin(parent context.Context, oauthPath string, stdin io.Reader, stdout io.Writer, doer chatgptoauth.Doer, browser func(string) error) error {
	if !loginMu.TryLock() {
		return loginMessage("ChatGPT sign-in is already in progress. Finish or cancel it before trying again.")
	}
	defer loginMu.Unlock()
	if err := secretstore.Available(); err != nil {
		return loginMessage(err.Error())
	}
	hostPath, err := chatgptoauth.HostPathForOAuth(oauthPath)
	if err != nil {
		return err
	}
	hostID, err := chatgptoauth.GetOrCreateHostID(hostPath)
	if err != nil {
		return loginFailure("Could not read or create the ChatGPT host ID. Check permissions on .qwork/auth.", err)
	}
	var existing chatgptoauth.Tokens
	hasRegistration := false
	t, err := chatgptoauth.Load(oauthPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return loginFailure("Could not read the saved ChatGPT login. Check the credential store and .qwork/auth permissions.", err)
	}
	if err == nil && !t.IsLegacy() && t.ClientID != "" {
		existing = t
		// Keep saved tokens and account hints out of CLI output, browser
		// arguments and URLs. The issued client and verified subject still
		// bind this authorization to the saved account.
		existing.IDToken, existing.Email = "", ""
		hasRegistration = true
	}

	fmt.Fprintln(stdout, "ChatGPT login (Sign in with ChatGPT).")
	fmt.Fprintln(stdout, "")
	fmt.Fprintln(stdout, "Continue with ChatGPT in the browser to connect your ChatGPT plan.")
	fmt.Fprintln(stdout, "")

	// Up to two attempts: a stale code returns invalid_grant and must be
	// discarded for a fresh authorization with the issued client retained.
	var lastErr error
	attempts := 2
	reauth := hasRegistration
	pendingExisting := existing
	for attempt := 0; attempt < attempts; attempt++ {
		verifier, err := chatgptoauth.NewVerifier()
		if err != nil {
			return err
		}
		state, err := chatgptoauth.NewState()
		if err != nil {
			return err
		}
		nonce, err := chatgptoauth.NewNonce()
		if err != nil {
			return err
		}
		preferred := chatgptoauth.DefaultRedirectPort
		if attempt > 0 {
			preferred = 0
		}
		ln, redirectURI, err := chatgptoauth.StartLoopbackListener(preferred)
		if err != nil {
			return loginFailure("Could not listen on 127.0.0.1 for the ChatGPT sign-in callback.", err)
		}
		var authURL string
		var pendingClient string
		if reauth {
			authURL = chatgptoauth.ReauthAuthorizeURLForTokens(pendingExisting, hostID, verifier, state, nonce, redirectURI)
			pendingClient = pendingExisting.ClientID
		} else {
			authURL = chatgptoauth.RegistrationAuthorizeURL(verifier, state, nonce, redirectURI, hostID)
		}
		fmt.Fprintln(stdout, "1. Open this URL in your browser and approve:")
		fmt.Fprintln(stdout, "")
		fmt.Fprintln(stdout, "   "+authURL)
		fmt.Fprintln(stdout, "")
		fmt.Fprintf(stdout, "2. Waiting for the callback on %s ...\n", redirectURI)
		fmt.Fprintln(stdout, "   If your browser is on another machine, paste the full callback URL below.")
		fmt.Fprintln(stdout, "")
		open := browser
		if open == nil {
			open = loginOpenBrowser
		}
		if err := open(authURL); err != nil && stdin == nil {
			ln.Close()
			return loginFailure("Could not open the ChatGPT sign-in page. Reload QWork and try again.", err)
		}
		fmt.Fprint(stdout, "Callback URL> ")

		cb, err := awaitCallback(parent, ln, stdin, state)
		_ = ln.Close()
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return loginFailure("ChatGPT sign-in timed out. Retry on the same computer as QWork.", err)
			}
			return loginFailure("ChatGPT authorization was denied or the callback was invalid. Start sign-in again.", err)
		}
		issued := pendingClient
		if !reauth {
			if cb.ClientID == "" || cb.ClientID == chatgptoauth.DynamicClientID {
				return loginMessage("ChatGPT registration was incomplete. Try signing in again.")
			}
			issued = cb.ClientID
		} else {
			if cb.ClientID != "" && cb.ClientID != pendingExisting.ClientID {
				return loginMessage("The returned client ID does not match the saved ChatGPT account.")
			}
			issued = pendingExisting.ClientID
		}

		ctx, cancel := context.WithTimeout(parent, 30*time.Second)
		tokens, err := loginExchange(ctx, doer, cb.Code, verifier, redirectURI, issued)
		cancel()
		if err != nil {
			if chatgptoauth.IsInvalidGrant(err) && attempt+1 < attempts {
				lastErr = err
				// Retain the issued client and try a fresh authorization.
				if !reauth {
					pendingExisting = chatgptoauth.Tokens{ClientID: issued, ExtAgentHostID: hostID}
				}
				reauth = true
				fmt.Fprintln(stdout, "That code expired; starting a fresh authorization ...")
				continue
			}
			return loginFailure("Could not exchange the ChatGPT authorization code. Check access to auth.openai.com and retry.", err)
		}
		tokens.ClientID = issued
		tokens.ExtAgentHostID = hostID

		ctx2, cancel2 := context.WithTimeout(parent, 30*time.Second)
		claims, err := loginVerify(ctx2, doer, tokens.IDToken, nonce, issued)
		cancel2()
		if err != nil {
			return loginFailure("Could not verify the ChatGPT ID token. Check your system clock and access to auth.openai.com.", err)
		}
		if reauth && pendingExisting.Subject != "" && claims.Subject != pendingExisting.Subject {
			return loginMessage("The returned account does not match the saved ChatGPT account.")
		}
		tokens.Issuer = claims.Issuer
		tokens.Subject = claims.Subject
		if claims.Email != "" {
			tokens.Email = claims.Email
		}
		if !tokens.HasPlanScope() {
			return loginMessage("ChatGPT plan access was not granted. Sign in again and approve plan access.")
		}
		if err := chatgptoauth.Save(oauthPath, tokens); err != nil {
			return loginFailure("Could not save ChatGPT credentials. Check the OS credential store and .qwork/auth permissions.", err)
		}

		fmt.Fprintln(stdout, "")
		fmt.Fprintln(stdout, "Saved ChatGPT credentials in the OS credential store.")
		fmt.Fprintln(stdout, "Next: add ChatGPT in Settings > Providers or set [provider] name = \"chatgpt\" in qwork.toml.")
		return nil
	}
	if lastErr != nil {
		return fmt.Errorf("login failed: %w", lastErr)
	}
	return fmt.Errorf("login failed")
}

// awaitCallback races the loopback listener against a pasted callback URL so
// same-machine browsers complete automatically while remote browsers can still
// paste the 127.0.0.1 URL back.
func awaitCallback(parent context.Context, ln net.Listener, stdin io.Reader, wantState string) (chatgptoauth.CallbackResult, error) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Minute)
	defer cancel()
	if stdin == nil {
		return chatgptoauth.WaitForCallback(ctx, ln, wantState)
	}
	type res struct {
		cb  chatgptoauth.CallbackResult
		err error
	}
	ch := make(chan res, 2)
	go func() {
		cb, err := chatgptoauth.WaitForCallback(ctx, ln, wantState)
		select {
		case ch <- res{cb, err}:
		case <-ctx.Done():
		}
	}()
	go func() {
		line, err := bufio.NewReader(stdin).ReadString('\n')
		if err != nil && len(strings.TrimSpace(line)) == 0 {
			select {
			case ch <- res{err: fmt.Errorf("read callback URL: %w", err)}:
			case <-ctx.Done():
			}
			return
		}
		cb, perr := chatgptoauth.ParseCallbackFull(line, wantState)
		select {
		case ch <- res{cb, perr}:
		case <-ctx.Done():
		}
	}()
	select {
	case <-ctx.Done():
		return chatgptoauth.CallbackResult{}, ctx.Err()
	case out := <-ch:
		return out.cb, out.err
	}
}

func (s *Server) chatGPTStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !managementRequest(r) {
		writeErr(w, 403, errors.New("open QWork on localhost to manage providers"))
		return
	}
	t, err := chatgptoauth.Load("")
	signedIn := err == nil && !t.IsLegacy() && t.AccessToken != ""
	writeJSON(w, 200, map[string]bool{"signed_in": signedIn})
}

func (s *Server) loginChatGPT(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !managementRequest(r) {
		writeErr(w, 403, fmt.Errorf("open QWork on localhost to sign in"))
		return
	}
	// Keep the original JSON response for clients that use the OS opener.
	// Streaming lets the UI receive the link before the callback and a fresh
	// link if the first code expires, with cancellation tied to this request.
	var browser func(string) error
	enc := json.NewEncoder(w)
	started := false
	if r.Header.Get("Accept") == "application/x-ndjson" {
		browser = func(target string) error {
			w.Header().Set("Content-Type", "application/x-ndjson")
			started = true
			if err := enc.Encode(map[string]string{"authorize_url": target}); err != nil {
				return err
			}
			return http.NewResponseController(w).Flush()
		}
	}
	if err := chatGPTLogin(r.Context(), "", nil, io.Discard, http.DefaultClient, browser); err != nil {
		var message loginMessage
		if !errors.As(err, &message) {
			message = "Could not start ChatGPT sign-in. Retry or run qwork login chatgpt in a terminal."
		}
		if started {
			_ = enc.Encode(map[string]string{"error": message.Error()})
		} else {
			writeErr(w, 400, message)
		}
		return
	}
	s.resetChatGPT()
	if started {
		_ = enc.Encode(map[string]bool{"signed_in": true})
	} else {
		writeJSON(w, 200, map[string]bool{"signed_in": true})
	}
}

func (s *Server) logoutChatGPT(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !managementRequest(r) {
		writeErr(w, 403, errors.New("open QWork on localhost to sign out"))
		return
	}
	if !loginMu.TryLock() {
		writeErr(w, 409, errors.New("finish or cancel ChatGPT sign-in first"))
		return
	}
	defer loginMu.Unlock()
	if err := chatgptoauth.Logout(r.Context(), ""); err != nil {
		writeErr(w, 400, errors.New("could not sign out. Unlock the OS credential store and retry"))
		return
	}
	s.resetChatGPT()
	writeJSON(w, 200, map[string]bool{"signed_in": false})
}

// Drop account-specific model catalogs and authenticated socket connections.
func (s *Server) resetChatGPT() {
	w := s.settings
	w.catalogMu.Lock()
	defer w.catalogMu.Unlock()
	// Existing callers can still hold pointers into the old slice.
	entries := append([]providerEntry(nil), w.providers...)
	for i, p := range entries {
		if p.Type != "chatgpt" {
			continue
		}
		if c, ok := p.client.(io.Closer); ok {
			_ = c.Close()
		}
		entries[i].client, _, _ = llm.NewProvider("chatgpt", p.DefaultModel, "", "")
		w.mu.Lock()
		delete(w.catalogs, p.Name)
		for choice := range w.contextWindows {
			if choice.Provider == p.Name {
				delete(w.contextWindows, choice)
			}
		}
		w.mu.Unlock()
	}
	w.providers = entries
}
