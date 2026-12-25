package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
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
