package server

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/DemonGiggle/qwork/internal/chatgptoauth"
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

// ChatGPTLogin performs dynamic registration (or reauthorization when a
// registration already exists), exchanges the code, validates the ID token and
// plan scope, and saves the doc-shaped credential record.
func ChatGPTLogin(parent context.Context, oauthPath string, stdin io.Reader, stdout io.Writer, doer chatgptoauth.Doer) error {
	if !loginMu.TryLock() {
		return fmt.Errorf("ChatGPT sign-in already in progress")
	}
	defer loginMu.Unlock()
	hostPath, err := chatgptoauth.HostPathForOAuth(oauthPath)
	if err != nil {
		return err
	}
	hostID, err := chatgptoauth.GetOrCreateHostID(hostPath)
	if err != nil {
		return err
	}
	var existing chatgptoauth.Tokens
	hasRegistration := false
	if t, err := chatgptoauth.Load(oauthPath); err == nil && !t.IsLegacy() && t.ClientID != "" {
		existing = t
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
			return err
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
		if err := loginOpenBrowser(authURL); err != nil && stdin == nil {
			ln.Close()
			return err
		}
		fmt.Fprint(stdout, "Callback URL> ")

		cb, err := awaitCallback(parent, ln, stdin, state)
		_ = ln.Close()
		if err != nil {
			return err
		}
		issued := pendingClient
		if !reauth {
			if cb.ClientID == "" || cb.ClientID == chatgptoauth.DynamicClientID {
				return fmt.Errorf("registration incomplete: callback did not return an issued client_id")
			}
			issued = cb.ClientID
		} else {
			if cb.ClientID != "" && cb.ClientID != pendingExisting.ClientID {
				return fmt.Errorf("callback client_id does not match the saved ChatGPT account; refusing to overwrite it")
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
			return fmt.Errorf("login failed: %w", err)
		}
		tokens.ClientID = issued
		tokens.ExtAgentHostID = hostID

		ctx2, cancel2 := context.WithTimeout(parent, 30*time.Second)
		claims, err := loginVerify(ctx2, doer, tokens.IDToken, nonce, issued)
		cancel2()
		if err != nil {
			return fmt.Errorf("login failed: ID token validation: %w", err)
		}
		if reauth && pendingExisting.Subject != "" && claims.Subject != pendingExisting.Subject {
			return fmt.Errorf("login failed: returned account does not match the saved ChatGPT account")
		}
		tokens.Issuer = claims.Issuer
		tokens.Subject = claims.Subject
		if claims.Email != "" {
			tokens.Email = claims.Email
		}
		if !tokens.HasPlanScope() {
			return fmt.Errorf("login failed: ChatGPT plan use isn't enabled (missing %s scope); re-approve with plan access", chatgptoauth.PlanScope)
		}
		if err := chatgptoauth.Save(oauthPath, tokens); err != nil {
			return err
		}
		resolved, _ := chatgptoauth.ResolvePath(oauthPath)
		fmt.Fprintln(stdout, "")
		fmt.Fprintf(stdout, "Saved %s (0600).\n", resolved)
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

func (s *Server) loginChatGPT(w http.ResponseWriter, r *http.Request) {
	if !managementRequest(r) {
		writeErr(w, 403, fmt.Errorf("open QWork on localhost to sign in"))
		return
	}
	if err := ChatGPTLogin(r.Context(), "", nil, io.Discard, http.DefaultClient); err != nil {
		writeErr(w, 400, fmt.Errorf("ChatGPT sign-in failed. Retry or run qwork login chatgpt in a terminal."))
		return
	}
	writeJSON(w, 200, map[string]bool{"signed_in": true})
}
