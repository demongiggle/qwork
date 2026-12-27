package tools

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/DemonGiggle/qwork/internal/llm"
	"github.com/DemonGiggle/qwork/internal/previewenv"
)

const (
	previewTimeout = 30 * time.Second
	previewWidth   = 1280
	previewHeight  = 800
	previewMaxHTML = 5 * 1024 * 1024
	maxPreviewErrs = 10
)

// previewFindBrowser locates a Chrome/Chromium/Edge binary. Assigned to a
// variable so tests can stub browser discovery without a real install.
var previewFindBrowser = findPreviewBrowser

// previewRunBrowser runs the headless browser and returns its stderr log
// (which carries CONSOLE messages under --enable-logging=stderr).
// Assigned to a variable so tests can stub execution.
var previewRunBrowser = runPreviewBrowser

// previewHTML opens a workspace HTML file in a headless browser and returns
// its rendered screenshot plus any JavaScript errors in one tool result.
// The screenshot is returned as an attached image (like view_image); the
// text carries the file/line/column location and a source excerpt when the
// browser reports one. Without a browser it reports that directly.
func (r *Registry) previewHTML(ctx context.Context, p string) (string, []llm.Image, error) {
	if strings.TrimSpace(p) == "" {
		return "", nil, fmt.Errorf("path is required")
	}
	ext := strings.ToLower(filepath.Ext(p))
	if ext != ".html" && ext != ".htm" {
		return "", nil, fmt.Errorf("preview_html requires an .html file, got %q", p)
	}
	root, name, err := r.openPath(p)
	if err != nil {
		return "", nil, err
	}
	defer root.Close()
	info, err := root.Stat(name)
	if err != nil {
		return "", nil, err
	}
	if !info.Mode().IsRegular() {
		return "", nil, fmt.Errorf("preview path %q is not a regular file", p)
	}
	if info.Size() > previewMaxHTML {
		return "", nil, fmt.Errorf("preview file %q is larger than the %d MiB limit", p, previewMaxHTML/(1024*1024))
	}
	data, err := root.ReadFile(name)
	if err != nil {
		return "", nil, err
	}
	abs := filepath.Join(root.Name(), name)
	fileURL := previewFileURL(abs)

	browser, err := previewFindBrowser()
	if err != nil {
		return "", nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, previewTimeout)
	defer cancel()

	// Chromium creates a Unix-domain socket under TMPDIR. A long workspace
	// or inherited TMPDIR can exceed the OS socket path limit before rendering.
	base := ""
	if runtime.GOOS != "windows" {
		base = "/tmp"
	}
	dir, err := os.MkdirTemp(base, "qwork-html-")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(dir)
	pngPath := filepath.Join(dir, "preview.png")

	stderr, runErr := previewRunBrowser(ctx, browser, fileURL, pngPath)
	imgData, readErr := os.ReadFile(pngPath)
	if readErr != nil || len(imgData) == 0 {
		msg := strings.TrimSpace(stderr)
		if msg != "" {
			msg = ": " + webOutput(msg)
		}
		if runErr != nil {
			return "", nil, fmt.Errorf("preview_html: browser did not produce a screenshot (%v)%s", runErr, msg)
		}
		return "", nil, fmt.Errorf("preview_html: browser did not produce a screenshot%s", msg)
	}
	if media := http.DetectContentType(imgData); media != "image/png" {
		return "", nil, fmt.Errorf("preview_html: unexpected screenshot type %q", media)
	}

	lines := strings.Split(string(data), "\n")
	errs := parsePreviewErrors(stderr, name, lines)

	var sb strings.Builder
	fmt.Fprintf(&sb, "Previewed %q (%dx%d screenshot, %d bytes).\n", displayPreviewPath(p, name), previewWidth, previewHeight, len(imgData))
	if len(errs) == 0 {
		sb.WriteString("JavaScript errors: none\nScreenshot attached as image.")
	} else {
		fmt.Fprintf(&sb, "JavaScript errors (%d):\n", len(errs))
		for _, e := range errs {
			loc := e.File
			if e.Line > 0 {
				loc += ":" + strconv.Itoa(e.Line)
				if e.Col > 0 {
					loc += ":" + strconv.Itoa(e.Col)
				}
			}
			fmt.Fprintf(&sb, "- %s (%s)\n", e.Message, loc)
			if e.Excerpt != "" {
				fmt.Fprintf(&sb, "  Source excerpt (line %d): %q\n", e.Line, e.Excerpt)
			}
		}
		sb.WriteString("To fix: use the excerpt or read(path, offset, limit) around the reported line, apply the correction with edit, then preview again.\nScreenshot attached as image.")
	}
	content := webOutput(sb.String())
	images := []llm.Image{{MediaType: "image/png", Data: imgData}}
	_ = runErr // A nonzero browser exit with a valid screenshot still yields diagnostics.
	return content, images, nil
}

func displayPreviewPath(given, resolved string) string {
	if strings.TrimSpace(given) != "" {
		return given
	}
	return resolved
}

// previewFileURL converts an absolute filesystem path to a file:// URL,
// handling Windows drive letters and escaping.
func previewFileURL(abs string) string {
	p := filepath.ToSlash(abs)
	if runtime.GOOS == "windows" {
		if len(p) >= 2 && p[1] == ':' {
			p = "/" + p
		}
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p}
	return u.String()
}

func findPreviewBrowser() (string, error) {
	for _, name := range []string{
		"google-chrome", "google-chrome-stable", "chrome",
		"chromium", "chromium-browser",
		"microsoft-edge", "microsoft-edge-stable", "msedge",
		"brave", "brave-browser",
	} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	var candidates []string
	switch runtime.GOOS {
	case "windows":
		roots := []string{
			os.Getenv("ProgramFiles"),
			os.Getenv("ProgramFiles(x86)"),
			os.Getenv("LocalAppData"),
			os.Getenv("ProgramW6432"),
		}
		rel := []string{
			`Google\Chrome\Application\chrome.exe`,
			`Chromium\Application\chrome.exe`,
			`Microsoft\Edge\Application\msedge.exe`,
			`BraveSoftware\Brave-Browser\Application\brave.exe`,
		}
		for _, root := range roots {
			if root == "" {
				continue
			}
			for _, r := range rel {
				candidates = append(candidates, filepath.Join(root, r))
			}
		}
	case "darwin":
		candidates = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
		}
	default:
		candidates = []string{
			"/usr/bin/google-chrome",
			"/usr/bin/chromium",
			"/usr/bin/chromium-browser",
			"/usr/bin/microsoft-edge",
			"/snap/bin/chromium",
		}
	}
	for _, path := range candidates {
		if path == "" {
			continue
		}
		if st, err := os.Stat(path); err == nil && !st.IsDir() {
			return path, nil
		}
	}
	return "", fmt.Errorf("preview_html: no Chrome, Chromium, or Edge browser found on PATH or in standard install locations; install Chrome or Edge, or capture the page manually and inspect it with view_image")
}

func runPreviewBrowser(ctx context.Context, browser, fileURL, pngPath string) (string, error) {
	dir := filepath.Dir(pngPath)
	args := []string{
		"--headless",
		"--user-data-dir=" + filepath.Join(dir, "profile"),
		"--no-first-run",
		"--disable-gpu",
		"--no-sandbox",
		"--disable-dev-shm-usage",
		"--hide-scrollbars",
		fmt.Sprintf("--window-size=%d,%d", previewWidth, previewHeight),
		"--virtual-time-budget=8000",
		"--screenshot=" + pngPath,
		"--enable-logging=stderr",
		"--v=0",
		fileURL,
	}
	cmd, err := previewenv.Command(ctx, dir, browser, args...)
	if err != nil {
		return "", err
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	// Console diagnostics live on stderr; keep the log even on success.
	out := strings.TrimSpace(stderr.String() + "\n" + stdout.String())
	return strings.TrimSpace(out), err
}

type previewJSError struct {
	Message string
	File    string
	Line    int
	Col     int
	Excerpt string
}

var (
	previewConsoleLineRe = regexp.MustCompile(`CONSOLE\((\d+)\)`)
	previewSourceRe      = regexp.MustCompile(`source:\s*(\S+?)\s*\((\d+)(?::(\d+))?\)`)
	previewFilePosRe     = regexp.MustCompile(`(file://\S+|[A-Za-z0-9_./\\-]+\.html?)\s*[:\(](\d+)(?::(\d+))?`)
)

// parsePreviewErrors extracts console diagnostics from headless-browser
// stderr. displayName is the workspace-relative target (used when the log
// omits a filename); htmlLines supplies source excerpts for the previewed
// file when the reported location matches it.
func parsePreviewErrors(stderr, displayName string, htmlLines []string) []previewJSError {
	var out []previewJSError
	seen := map[string]bool{}
	for _, raw := range strings.Split(stderr, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		hasConsole := strings.Contains(line, "CONSOLE(")
		hasUncaught := strings.Contains(line, "Uncaught") || strings.Contains(line, "SyntaxError") ||
			strings.Contains(line, "ReferenceError") || strings.Contains(line, "TypeError")
		if !hasConsole && !hasUncaught {
			continue
		}
		msg := previewConsoleMessage(line)
		file, lnum, col := previewErrorLocation(line, displayName)
		key := msg + "\x00" + file + "\x00" + strconv.Itoa(lnum) + "\x00" + strconv.Itoa(col)
		if seen[key] {
			continue
		}
		seen[key] = true
		excerpt := ""
		if lnum >= 1 && lnum <= len(htmlLines) && previewRefersToTarget(file, displayName) {
			excerpt = strings.TrimSpace(htmlLines[lnum-1])
			if len(excerpt) > 160 {
				excerpt = excerpt[:160]
			}
		}
		out = append(out, previewJSError{Message: msg, File: file, Line: lnum, Col: col, Excerpt: excerpt})
		if len(out) >= maxPreviewErrs {
			break
		}
	}
	return out
}

func previewConsoleMessage(line string) string {
	// Typical: [pid:tid:date:INFO:CONSOLE(1)] "Uncaught ...", source: file:///... (1)
	if idx := strings.Index(line, "] "); idx >= 0 {
		rest := strings.TrimSpace(line[idx+2:])
		if src := strings.Index(rest, ", source:"); src >= 0 {
			rest = strings.TrimSpace(rest[:src])
		}
		rest = strings.Trim(rest, `"`)
		if rest != "" {
			if len(rest) > 300 {
				rest = rest[:300]
			}
			return rest
		}
	}
	trimmed := strings.TrimSpace(line)
	if len(trimmed) > 300 {
		trimmed = trimmed[:300]
	}
	return trimmed
}

func previewErrorLocation(line, displayName string) (string, int, int) {
	if m := previewSourceRe.FindStringSubmatch(line); m != nil {
		raw, lnum, col := m[1], atoiOrZero(m[2]), 0
		if len(m) > 3 {
			col = atoiOrZero(m[3])
		}
		return previewDisplayFile(raw, displayName), lnum, col
	}
	if m := previewConsoleLineRe.FindStringSubmatch(line); m != nil {
		lnum := atoiOrZero(m[1])
		if loc := previewFilePosRe.FindStringSubmatch(line); loc != nil {
			return previewDisplayFile(loc[1], displayName), atoiOrZero(loc[2]), atoiOrZero(loc[3])
		}
		return displayName, lnum, 0
	}
	if loc := previewFilePosRe.FindStringSubmatch(line); loc != nil {
		return previewDisplayFile(loc[1], displayName), atoiOrZero(loc[2]), atoiOrZero(loc[3])
	}
	return displayName, 0, 0
}

func previewDisplayFile(raw, displayName string) string {
	raw = strings.Trim(raw, `"'`)
	if strings.HasPrefix(raw, "file://") {
		if u, err := url.Parse(raw); err == nil {
			base := filepath.Base(filepath.FromSlash(u.Path))
			if base != "" && base != "." && base != "/" {
				// Prefer the workspace-relative target name when the log
				// points at the previewed file (absolute temp or file URL).
				if samePreviewBase(base, displayName) {
					return displayName
				}
				return base
			}
		}
		return displayName
	}
	base := filepath.Base(raw)
	if base == "" || base == "." {
		return displayName
	}
	if samePreviewBase(base, displayName) {
		return displayName
	}
	return base
}

func samePreviewBase(base, displayName string) bool {
	return strings.EqualFold(base, filepath.Base(displayName))
}

func previewRefersToTarget(file, displayName string) bool {
	if file == displayName {
		return true
	}
	return strings.EqualFold(filepath.Base(file), filepath.Base(displayName))
}

func atoiOrZero(s string) int {
	n, _ := strconv.Atoi(s)
	if n < 0 {
		return 0
	}
	return n
}
