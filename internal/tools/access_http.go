package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// Private services require an exact operator-configured URL as well as a
// user decision. Only literal private or loopback addresses, never DNS.
func localGET(u *url.URL) bool {
	ip, e := netip.ParseAddr(u.Hostname())
	if e != nil || ip.Zone() != "" || !(ip.IsPrivate() || ip.IsLoopback()) || u.Port() == "" {
		return false
	}
	for _, allowed := range strings.Split(os.Getenv("QWORK_LOCAL_GET_URLS"), "\n") {
		if strings.TrimSpace(allowed) == u.String() {
			return true
		}
	}
	return false
}

var transferQuery = regexp.MustCompile("(?i)^(date|start|end|from|to|symbol|stockno|response|format|page|limit|year|month|id|ticker|interval|range)$")

func validateTransferURL(address string, get bool) error {
	u, err := url.Parse(address)
	if err != nil || len(address) > 2048 || u.String() != address || u.User != nil || u.Hostname() == "" || u.Fragment != "" || strings.ContainsAny(address, "#\\") || strings.Contains(u.Path, "@") || privateName.MatchString(u.Path) {
		return errAccess
	}
	for _, r := range address {
		if r < 33 || r > 126 {
			return errAccess
		}
	}
	query, e := url.ParseQuery(u.RawQuery)
	if e != nil {
		return errAccess
	}
	for key, values := range query {
		if !transferQuery.MatchString(key) || len(values) != 1 || !packageName.MatchString(values[0]) {
			return errAccess
		}
	}
	if get && (u.Scheme == "https" || u.Scheme == "http") && localGET(u) {
		return nil
	}
	if u.Scheme != "https" || validateWebURL(u) != nil {
		return errAccess
	}
	return nil
}

var errTransfer = errors.New("transfer failed: check the approved URL, network and response size")

func (r *Registry) requestBytes(ctx context.Context, method, address string, data []byte, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(data))
	if err != nil {
		return nil, errTransfer
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	client := *r.web.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if method == http.MethodGet && localGET(req.URL) {
		// This client never follows proxy settings, redirects or a DNS name.
		client.Transport = &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 32768}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errTransfer
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("transfer returned HTTP %d", resp.StatusCode)
	}
	if method == http.MethodPost {
		return nil, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(body)) > limit {
		return nil, errTransfer
	}
	return body, ctx.Err()
}

func (r *Registry) transferHTTP(ctx context.Context, operation, address, name string) (string, error) {
	ws, err := r.OpenWorkspace()
	if err != nil {
		return "", errDocument
	}
	defer ws.Close()
	if operation == "upload_file" {
		data, err := readDocument(ws, name)
		if err != nil {
			return "", err
		}
		if _, err = r.requestBytes(ctx, http.MethodPost, address, data, 0); err != nil {
			return "", err
		}
		return "Uploaded " + name, nil
	}
	data, err := r.requestBytes(ctx, http.MethodGet, address, nil, transferLimit)
	if err != nil {
		return "", err
	}
	if err = writeDocument(ctx, ws, name, data, false); err != nil {
		return "", err
	}
	return "Downloaded " + name, nil
}

// Fetch metadata and one universal wheel only. Never let host pip execute
// build scripts or resolve dependencies. Installation stays in the sandbox.
func (r *Registry) installWheel(ctx context.Context, project, version string) (string, error) {
	meta, err := r.requestBytes(ctx, http.MethodGet, "https://pypi.org/pypi/"+project+"/"+version+"/json", nil, webBodyLimit)
	if err != nil {
		return "", err
	}
	var release struct {
		URLs []struct {
			Filename, URL string
			Yanked        bool
			Digests       struct{ SHA256 string }
		}
	}
	if json.Unmarshal(meta, &release) != nil {
		return "", errTransfer
	}
	normalized := regexp.MustCompile("[-_.]+").ReplaceAllString(strings.ToLower(project), "_")
	for _, wheel := range release.URLs {
		file := wheel.Filename
		if wheel.Yanked || !strings.EqualFold(file, normalized+"-"+version+"-py3-none-any.whl") {
			continue
		}
		u, e := url.Parse(wheel.URL)
		if e != nil || u.Scheme != "https" || u.Host != "files.pythonhosted.org" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !strings.HasSuffix(u.Path, "/"+file) {
			return "", errTransfer
		}
		data, e := r.requestBytes(ctx, http.MethodGet, wheel.URL, nil, transferLimit)
		if e != nil {
			return "", e
		}
		digest := sha256.Sum256(data)
		if hex.EncodeToString(digest[:]) != wheel.Digests.SHA256 {
			return "", errTransfer
		}
		return r.installOffline(ctx, file, data)
	}
	return "", errors.New("no supported py3-none-any wheel for that exact version")
}

func (r *Registry) installOffline(ctx context.Context, file string, data []byte) (string, error) {
	tmp, e := openCheckedRoot(r.tmp)
	if e != nil {
		return "", errDocument
	}
	defer tmp.Close()
	stage, e := os.MkdirTemp(tmp.Name(), "wheel-")
	if e != nil {
		return "", errDocument
	}
	defer os.RemoveAll(stage)
	dir, e := os.OpenRoot(stage)
	if e != nil {
		return "", errDocument
	}
	if e = writeDocument(ctx, dir, file, data, false); e != nil {
		dir.Close()
		return "", e
	}
	dir.Close()
	// File matched a trusted, strictly restricted name. Pass only the random
	// subdirectory basename and wheel filename, never host paths or URLs.
	sub := filepath.Base(stage)
	const flags = " --isolated install --no-index --no-deps --only-binary=:all: --disable-pip-version-check "
	cmd := "python3 -I -m pip" + flags + "--target \"$TMPDIR/packages\" \"$TMPDIR/" + sub + "/" + file + "\""
	if runtime.GOOS == "windows" {
		// Python 3.12.4+ on Windows gives mkdir(0700) a user-only ACL.
		// pip's temporary directories then exclude its own AppContainer SID.
		// In this isolated pip process only, inherit the private staging ACL
		// (owner + this package) for those directories. No host ACLs change.
		const pip = `python -I -c "import os,runpy; mkdir=os.mkdir; os.mkdir=lambda path,mode=0o777,**kw: mkdir(path,0o777 if mode==0o700 else mode,**kw); runpy.run_module('pip',run_name='__main__',alter_sys=True)"`
		cmd = pip + flags + "--target \"%TMPDIR%\\packages\" \"%TMPDIR%\\" + sub + "\\" + file + "\""
	}
	if _, e = r.shell(ctx, cmd); e != nil {
		return "", fmt.Errorf("offline wheel installation failed: %w", e)
	}
	return "Installed " + file + " into TMPDIR/packages. Add this directory to sys.path in the sandbox.", nil
}
