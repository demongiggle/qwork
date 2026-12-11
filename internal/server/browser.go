package server

import (
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// Browser auto-open on serve, so `run.bat serve` (or a bare `run.bat` on a
// terminal) pops the web UI without a manual copy-paste of the URL.
// CLI one-shot prompts never trigger it: only runServe calls this path.

// browserOpener opens a URL in the default browser. Assigned to a variable
// so tests can stub the OS launch.
var browserOpener = OpenBrowser

// AutoOpenBrowser reports whether serve should pop the browser.
// QWORK_NO_BROWSER=1 disables it (headless / CI / remote machines).
func AutoOpenBrowser() bool {
	return os.Getenv("QWORK_NO_BROWSER") != "1"
}

// BrowserURL normalizes a server listen addr to the http:// URL to open.
// Wildcard hosts (0.0.0.0, ::, empty) become 127.0.0.1; a bare port
// (":7788") works too.
func BrowserURL(listen string) string {
	listen = strings.TrimSpace(listen)
	if listen == "" {
		return "http://127.0.0.1:7788"
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		// Not host:port (e.g. "127.0.0.1" or ":7788" without brackets):
		// prefix a scheme and let the caller deal with it.
		if strings.HasPrefix(listen, "http://") || strings.HasPrefix(listen, "https://") {
			return listen
		}
		if strings.HasPrefix(listen, ":") {
			return "http://127.0.0.1" + listen
		}
		return "http://" + listen
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	if port == "" {
		return "http://" + host
	}
	return "http://" + net.JoinHostPort(host, port)
}

// OpenBrowser opens url in the default browser (best effort).
func OpenBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		// Uses the default http handler without blocking the server.
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		// Linux and the rest: freedesktop opener; fails silently headless.
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}

// OpenBrowserWhenReady waits until addr accepts TCP (up to timeout), then
// opens the normalized browser URL. Best effort: never returns an error
// that should stop the server; callers run it in a goroutine.
func OpenBrowserWhenReady(addr string, timeout time.Duration) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		conn, err := net.DialTimeout("tcp", addr, 300*time.Millisecond)
		if err == nil {
			conn.Close()
			break
		}
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = browserOpener(BrowserURL(addr))
}
