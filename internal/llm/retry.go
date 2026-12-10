// Retry helper for transient LLM backend failures.
//
// Why: a local ollama daemon returns 503 "server busy, please try again.
// maximum pending requests exceeded" when its run queue is full. That is a
// transient overload, not a bad prompt — failing the whole chat immediately
// is the wrong behavior. The client should wait out the queue with
// exponential backoff and only give up after the queue had a fair chance
// to drain.
//
// What retries: HTTP 429 / 502 / 503 / 504, temporary network blips
// (timeouts, connection resets), and 200-responses whose {"error":...}
// text matches a transient phrase ("server busy", "please try again", ...).
// Deliberately NOT retried: 400/401/403/404/422 (bad request, auth, model
// not found) and HTTP 500 (fail fast; ollama uses it for real errors and
// retrying it would mask bugs and slow tests).
//
// Timing (package vars so tests can shrink them):
//
//	retryMaxAttempts = 6, retryBaseDelay = 1s, retryMaxDelay = 15s
//	delays: 1s, 2s, 4s, 8s, 15s, 15s  (~30s of waiting + request time)
//
// A Retry-After response header (seconds or HTTP date) overrides the
// computed backoff for that attempt. Context cancellation always aborts
// the wait immediately, so closing the browser / Ctrl-C never hangs.
package llm

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Retry tuning. Vars (not consts) so tests can shrink the waits.
var (
	retryMaxAttempts = 6
	retryBaseDelay   = 1 * time.Second
	retryMaxDelay    = 15 * time.Second
)

// newProviderHTTPClient returns an HTTP client suited for long-running LLM
// turns and streaming responses: dial, TLS, and response-header timeouts stay
// bounded, while the streaming body is not cut off by a fixed Client.Timeout
// (cancellation still comes from ctx).
func newProviderHTTPClient(responseHeaderTimeout time.Duration) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext
	tr.TLSHandshakeTimeout = 15 * time.Second
	tr.ResponseHeaderTimeout = responseHeaderTimeout
	tr.ExpectContinueTimeout = 1 * time.Second
	return &http.Client{Transport: tr}
}

// isRetryableHTTPStatus reports whether an HTTP status is worth waiting out.
func isRetryableHTTPStatus(code int) bool {
	switch code {
	case 429, 502, 503, 504:
		return true
	default:
		return false
	}
}

// isRetryableWireError reports whether a 200-body {"error":...} looks
// transient (ollama busy, rate limits, timeouts) rather than permanent
// (model not found, bad request).
func isRetryableWireError(msg string) bool {
	s := strings.ToLower(strings.TrimSpace(msg))
	if s == "" {
		return false
	}
	for _, sub := range []string{
		"server busy",
		"please try again",
		"maximum pending",
		"max pending",
		"queue",
		"overloaded",
		"overload",
		"rate limit",
		"too many requests",
		"temporarily unavailable",
		"timeout",
		"timed out",
		"service unavailable",
		"bad gateway",
		"gateway timeout",
	} {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// isRetryableNetError reports whether an http.Client.Do error looks like a
// transient blip (timeout, reset, EOF) rather than a permanent setup error
// (connection refused = daemon down, DNS, TLS). Refused is fail-fast on
// purpose: retrying a dead daemon for 30s just hangs the chat window.
func isRetryableNetError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var nerr net.Error
	if errors.As(err, &nerr) && nerr.Timeout() {
		return true
	}
	s := strings.ToLower(err.Error())
	for _, sub := range []string{
		"connection reset",
		"broken pipe",
		"unexpected eof",
		"eof",
		"i/o timeout",
		"timeout",
	} {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// retryDelay returns the wait before the next attempt (1-based failed
// attempt number). A positive Retry-After overrides the backoff.
func retryDelay(attempt int, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		capAfter := retryMaxDelay * 2
		if retryAfter > capAfter {
			return capAfter
		}
		return retryAfter
	}
	if attempt < 1 {
		attempt = 1
	}
	d := retryBaseDelay << (attempt - 1) // 1s, 2s, 4s, 8s, ...
	if d <= 0 || d > retryMaxDelay {
		return retryMaxDelay
	}
	return d
}

// parseRetryAfter parses a Retry-After header: delay-seconds or HTTP date.
// Returns 0 when absent/unparseable.
func parseRetryAfter(h string) time.Duration {
	h = strings.TrimSpace(h)
	if h == "" {
		return 0
	}
	if secs, err := strconv.Atoi(h); err == nil {
		if secs < 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if t, err := time.Parse(time.RFC1123, h); err == nil {
		d := time.Until(t)
		if d < 0 {
			return 0
		}
		return d
	}
	// Some servers send IMF-fixdate with GMT explicitly.
	if t, err := time.Parse("Mon, 02 Jan 2006 15:04:05 GMT", h); err == nil {
		d := time.Until(t)
		if d < 0 {
			return 0
		}
		return d
	}
	return 0
}

// sleepCtx waits d or returns early when ctx is cancelled.
func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
