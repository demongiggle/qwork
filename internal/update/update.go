// Package update installs official stable releases into a portable qwork package.
// It does not open or migrate the working directory.
package update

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
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	repo            = "demongiggle/qwork"
	releaseEndpoint = "https://api.github.com/repos/" + repo + "/releases/latest"
	downloadBase    = "https://github.com/" + repo + "/releases/download/"
	slots           = ".qwork-update"
	maxBinary       = 128 << 20
	maxMetadata     = 1 << 20
)

var stableTag = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

type version [3]uint64

func parseVersion(tag string) (version, bool) {
	var v version
	parts := stableTag.FindStringSubmatch(tag)
	if parts == nil {
		return v, false
	}
	for i, p := range parts[1:] {
		n, err := strconv.ParseUint(p, 10, 64)
		if err != nil {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

func (v version) newerThan(other version) bool {
	for i := range v {
		if v[i] != other[i] {
			return v[i] > other[i]
		}
	}
	return false
}

func binarySuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// portableBin recognizes the original executable and managed versioned copies.
func portableBin(exe string) (string, bool) {
	name, dir := filepath.Base(exe), filepath.Dir(exe)
	if filepath.Base(dir) == "bin" && name == "qwork"+binarySuffix() {
		return dir, true
	}
	if filepath.Base(dir) == slots && filepath.Base(filepath.Dir(dir)) == "bin" {
		if _, ok := slotVersion(name); ok {
			return filepath.Dir(dir), true
		}
	}
	return "", false
}

func slotVersion(name string) (version, bool) {
	suffix := binarySuffix()
	if !strings.HasPrefix(name, "qwork-") || !strings.HasSuffix(name, suffix) {
		return version{}, false
	}
	return parseVersion(strings.TrimSuffix(strings.TrimPrefix(name, "qwork-"), suffix))
}

func slotDir(bin string, create bool) (string, error) {
	dir := filepath.Join(bin, slots)
	if create {
		if err := os.Mkdir(dir, 0755); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("update path is not a directory: %s", dir)
	}
	return dir, nil
}

// newerSlot selects the highest installed version. Incomplete downloads cannot
// match a slot name. It never picks an older version after a failed launch.
func newerSlot(bin string, current version) (string, error) {
	dir, err := slotDir(bin, false)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var next string
	for _, entry := range entries {
		v, ok := slotVersion(entry.Name())
		if !ok || !v.newerThan(current) {
			continue
		}
		if !entry.Type().IsRegular() {
			return "", fmt.Errorf("invalid installed update: %s", entry.Name())
		}
		current, next = v, filepath.Join(dir, entry.Name())
	}
	return next, nil
}

// Dispatch runs an installed newer executable before opening user data.
func Dispatch(tag string, args []string) (bool, int, error) {
	v, ok := parseVersion(tag)
	if !ok {
		return false, 0, nil
	} // development builds never use release slots
	exe, err := os.Executable()
	if err != nil {
		return false, 0, err
	}
	bin, ok := portableBin(exe)
	if !ok {
		return false, 0, nil
	}
	if filepath.Base(filepath.Dir(exe)) == slots && filepath.Base(exe) != "qwork-"+tag+binarySuffix() {
		return false, 0, errors.New("installed executable does not match its release tag")
	}
	next, err := newerSlot(bin, v)
	if err != nil || next == "" {
		return false, 0, err
	}
	code, err := launch(next, args)
	return true, code, err
}

type asset struct {
	Name   string
	Size   int64
	Digest string
	State  string
}

type release struct {
	Tag        string `json:"tag_name"`
	Draft      bool
	Prerelease bool
	Assets     []asset
}

func isReleaseRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 || req.URL.Scheme != "https" || req.URL.User != nil || req.URL.Port() != "" {
		return errors.New("unsafe release redirect")
	}
	// Release metadata is never fetched from another endpoint.
	if via[0].URL.Host != "github.com" || req.URL.Host != "release-assets.githubusercontent.com" {
		return errors.New("unexpected release redirect host")
	}
	// A signed CDN URL need not see the download request's original path.
	req.Header.Del("Referer")
	return nil
}

func get(ctx context.Context, client *http.Client, url, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "qwork-updater")
	return client.Do(req)
}

// Run is only called from the explicit update command.
func Run(ctx context.Context, tag string, out io.Writer) error {
	if (runtime.GOOS != "linux" && runtime.GOOS != "windows") || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		return fmt.Errorf("official updates are unavailable on %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	bin, ok := portableBin(exe)
	if !ok {
		return errors.New("use the launcher from an official portable qwork installation")
	}
	client := &http.Client{Timeout: 5 * time.Minute, CheckRedirect: isReleaseRedirect}
	name := "qwork-" + runtime.GOOS + "-" + runtime.GOARCH + binarySuffix()
	return install(ctx, client, bin, tag, name, out)
}

func install(ctx context.Context, client *http.Client, bin, tag, name string, out io.Writer) error {
	current, ok := parseVersion(tag)
	if !ok {
		return errors.New("self-update requires a stable qwork release (vMAJOR.MINOR.PATCH)")
	}
	// Use the newest installed version even if it cannot launch. The
	// original executable can still fetch a forward fix.
	installed, err := newerSlot(bin, current)
	if err != nil {
		return err
	}
	if installed != "" {
		tag = strings.TrimSuffix(strings.TrimPrefix(filepath.Base(installed), "qwork-"), binarySuffix())
		current, _ = parseVersion(tag)
	}
	resp, err := get(ctx, client, releaseEndpoint, "application/vnd.github+json")
	if err != nil {
		return fmt.Errorf("check GitHub Releases: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return errors.New("no stable release is published yet")
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("check GitHub Releases: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadata+1))
	if err != nil {
		return err
	}
	if len(body) > maxMetadata {
		return errors.New("release metadata exceeds size limit")
	}
	var rel release
	if err := json.Unmarshal(body, &rel); err != nil {
		return fmt.Errorf("invalid release metadata: %w", err)
	}

	next, ok := parseVersion(rel.Tag)
	if !ok || rel.Draft || rel.Prerelease {
		return errors.New("GitHub did not return a stable release")
	}
	if !next.newerThan(current) {
		fmt.Fprintf(out, "qwork %s: no newer stable release (latest: %s)\n", tag, rel.Tag)
		return nil
	}

	var found *asset
	for i := range rel.Assets {
		if rel.Assets[i].Name == name {
			if found != nil {
				return fmt.Errorf("duplicate release asset %s", name)
			}
			found = &rel.Assets[i]
		}
	}
	if found == nil || found.State != "uploaded" || found.Size < 1 || found.Size > maxBinary {
		return fmt.Errorf("missing or invalid release asset %s", name)
	}
	rawDigest, ok := strings.CutPrefix(found.Digest, "sha256:")
	hash, err := hex.DecodeString(rawDigest)
	if !ok || err != nil || len(hash) != sha256.Size {
		return fmt.Errorf("no valid SHA-256 for %s", name)
	}

	dir, err := slotDir(bin, true)
	if err != nil {
		return err
	}
	dst := filepath.Join(dir, "qwork-"+rel.Tag+binarySuffix())
	if err := download(ctx, client, downloadBase+rel.Tag+"/"+name, dst, found.Size, hash); err != nil {
		return err
	}
	fmt.Fprintf(out, "Installed qwork %s (was %s). Restart qwork to use the new release.\n", rel.Tag, tag)
	return nil
}

func download(ctx context.Context, client *http.Client, url, dst string, size int64, hash []byte) error {
	resp, err := get(ctx, client, url, "application/octet-stream")
	if err != nil {
		return fmt.Errorf("download update: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download update: HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength >= 0 && resp.ContentLength != size {
		return errors.New("update size mismatch")
	}
	f, err := os.CreateTemp(filepath.Dir(dst), ".download-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, size+1))
	if err != nil {
		return err
	}
	if n != size || !bytes.Equal(h.Sum(nil), hash) {
		return errors.New("update size or SHA-256 mismatch; nothing activated")
	}
	if err := f.Chmod(0755); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	// Same directory: a verified executable appears under its final name in one
	// operation. On Windows the executable currently running has a different path.
	if err := os.Rename(f.Name(), dst); err != nil {
		return err
	}
	return syncInstallDir(filepath.Dir(dst))
}
