// Package update installs official releases into a portable qwork package.
// It does not open or migrate the working directory.
package update

import (
	"archive/zip"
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
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/DemonGiggle/qwork/internal/version"
)

const (
	repo             = "demongiggle/qwork"
	releasesEndpoint = "https://api.github.com/repos/" + repo + "/releases"
	releaseEndpoint  = releasesEndpoint + "/latest"
	downloadBase     = "https://github.com/" + repo + "/releases/download/"
	slots            = ".qwork-update"
	maxBinary        = 128 << 20
	maxMetadata      = 4 << 20
)

func binarySuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// PortableBin recognizes the original executable and managed versioned copies.
func PortableBin(exe string) (string, bool) {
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

func slotVersion(name string) (version.Version, bool) {
	suffix := binarySuffix()
	if !strings.HasPrefix(name, "qwork-") || !strings.HasSuffix(name, suffix) {
		return version.Version{}, false
	}
	return version.Parse(strings.TrimSuffix(strings.TrimPrefix(name, "qwork-"), suffix))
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
func newerSlot(bin string, current version.Version) (string, error) {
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
		if !ok || v.Compare(current) <= 0 {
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
	v, ok := version.Parse(tag)
	if !ok {
		return false, 0, nil
	} // development builds never use release slots
	exe, err := os.Executable()
	if err != nil {
		return false, 0, err
	}
	bin, ok := PortableBin(exe)
	if !ok {
		return false, 0, nil
	}
	if filepath.Base(filepath.Dir(exe)) == slots && filepath.Base(exe) != "qwork-"+tag+binarySuffix() {
		return false, 0, errors.New("installed executable does not match its release tag")
	}
	next, err := newerSlot(bin, v)
	if err == nil && next == "" && filepath.Base(filepath.Dir(exe)) == slots {
		if err := finishLaunchers(bin, tag, v); err != nil && !errors.Is(err, ErrBusy) {
			fmt.Fprintf(os.Stderr, "qwork: launcher update failed, will retry on next start: %v\n", err)
		}
	}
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

// Status describes the running executable and any upgrade staged for restart.
type Status struct {
	Automatic *bool  `json:"automatic,omitempty"` // absent on unsupported installations
	Beta      *bool  `json:"beta,omitempty"`      // absent on unsupported installations
	Current   string `json:"current"`
	Channel   string `json:"channel"`
	Latest    string `json:"latest"`
	Progress  string `json:"progress"`
	Pending   string `json:"pending_restart"`
	Available bool   `json:"available"`
	Enabled   bool   `json:"enabled"`
}

type Manager struct {
	bin, tag, name   string
	client           *http.Client
	mu               sync.Mutex
	progress, latest string
}

var ErrBusy = errors.New("an update operation is already in progress")

func New(tag string) *Manager {
	m := &Manager{
		tag:    tag,
		client: &http.Client{Timeout: 5 * time.Minute, CheckRedirect: isReleaseRedirect},
		name:   "qwork-" + runtime.GOOS + "-" + runtime.GOARCH + binarySuffix(),
	}
	if (runtime.GOOS == "linux" || runtime.GOOS == "windows") && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64") {
		if exe, err := os.Executable(); err == nil {
			m.bin, _ = PortableBin(exe)
		}
	}
	return m
}

func (m *Manager) Status() (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := Status{Current: m.tag, Channel: "Development", Progress: m.progress, Latest: m.latest}
	current, ok := version.Parse(m.tag)
	if !ok {
		return s, nil
	}
	s.Channel = "Stable"
	if current.RC != 0 {
		s.Channel = "Release Candidate"
	}
	if m.bin == "" {
		return s, nil
	}
	path, err := newerSlot(m.bin, current)
	if err != nil {
		return s, err
	}
	automatic, err := m.automatic()
	if err != nil {
		return s, err
	}
	beta, err := m.beta()
	if err != nil {
		return s, err
	}
	s.Automatic = &automatic
	s.Beta = &beta
	if beta {
		s.Channel = "Beta"
	}
	if path != "" {
		s.Pending = strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), "qwork-"), binarySuffix())
		return s, nil
	}
	s.Enabled = true
	v, ok := version.Parse(s.Latest)
	s.Available = ok && v.Compare(current) > 0
	return s, nil
}

// Markers shared by all workdirs and release slots control update preferences.
const (
	manualOnly  = ".manual-only"
	betaChannel = ".beta-channel"
)

func (m *Manager) automatic() (bool, error) {
	dir, err := slotDir(m.bin, false)
	if err == nil {
		_, err = os.Lstat(filepath.Join(dir, manualOnly))
	}
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	return false, err
}

func (m *Manager) beta() (bool, error) {
	dir, err := slotDir(m.bin, false)
	if err == nil {
		_, err = os.Lstat(filepath.Join(dir, betaChannel))
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (m *Manager) SetBeta(on bool) error {
	if _, ok := version.Parse(m.tag); !ok || m.bin == "" {
		return errors.New("update channel unavailable")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.progress != "" {
		return ErrBusy
	}
	dir, err := slotDir(m.bin, on)
	if errors.Is(err, os.ErrNotExist) && !on {
		m.latest = ""
		return nil
	}
	if err != nil {
		return err
	}
	path := filepath.Join(dir, betaChannel)
	if on {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if f != nil {
			if err := f.Close(); err != nil {
				return err
			}
		}
	} else {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	m.latest = ""
	return nil
}

func (m *Manager) SetAutomatic(on bool) error {
	if _, ok := version.Parse(m.tag); !ok || m.bin == "" {
		return errors.New("automatic updates unavailable")
	}
	dir, err := slotDir(m.bin, true)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, manualOnly)
	if on {
		err = os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return f.Close()
}

// RunAutomatic checks once at startup and serially on each tick, even
// when a previous update is still waiting for a restart.
func (m *Manager) RunAutomatic(ctx context.Context, ticks <-chan time.Time, logf func(string, ...any)) {
	if _, ok := version.Parse(m.tag); !ok || m.bin == "" {
		return
	}
	logf("automatic updater started for %s (portable executable, run.sh and run.bat)", m.bin)
	for ctx.Err() == nil {
		on, err := m.automatic()
		if on {
			var s Status
			s, err = m.Execute(ctx, true)
			if err == nil && s.Pending != "" {
				logf("qwork %s installed, restart required", s.Pending)
			}
		}
		if err != nil {
			logf("automatic update skipped: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case _, ok := <-ticks:
			if !ok {
				return
			}
		}
	}
}

func (m *Manager) setProgress(stage, latest string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.progress, m.latest = stage, latest
}

// Execute rechecks eligibility under the installation lock, including when
// the CLI is invoked through an older base executable.
func (m *Manager) Execute(ctx context.Context, apply bool) (Status, error) {
	m.mu.Lock()
	if m.progress != "" {
		m.mu.Unlock()
		return Status{}, ErrBusy
	}
	m.progress = "Checking for updates"
	m.mu.Unlock()
	err := m.perform(ctx, apply)
	m.mu.Lock()
	m.progress = ""
	m.mu.Unlock()
	if err != nil {
		return Status{}, err
	}
	return m.Status()
}

func (m *Manager) perform(ctx context.Context, apply bool) error {
	if _, ok := version.Parse(m.tag); !ok || m.bin == "" {
		return errors.New("self-update requires an official Linux or Windows portable release")
	}
	var dir string
	if apply {
		var err error
		dir, err = slotDir(m.bin, true)
		if err != nil {
			return err
		}
		lock, err := installLock(dir)
		if err != nil {
			return err
		}
		defer lock.Close()
	}
	s, err := m.Status()
	if err != nil {
		return err
	}
	tag := m.tag
	if s.Pending != "" {
		tag = s.Pending
	}
	current, _ := version.Parse(tag)
	rel, err := discover(ctx, m.client, current, s.Beta != nil && *s.Beta)
	if err != nil {
		return err
	}
	m.setProgress("Checking for updates", rel.Tag)
	next, ok := version.Parse(rel.Tag)
	if !ok || next.Compare(current) <= 0 || !apply {
		return nil
	}
	m.setProgress("Downloading and verifying", rel.Tag)
	return activate(ctx, m.client, dir, m.name, rel)
}

func Run(ctx context.Context, tag string, out io.Writer) error {
	s, err := New(tag).Execute(ctx, true)
	if err != nil {
		return err
	}
	if s.Pending != "" {
		fmt.Fprintf(out, "Installed qwork %s. Restart with run.sh or run.bat to use the new release.\n", s.Pending)
	} else {
		fmt.Fprintf(out, "qwork %s: no newer release available.\n", tag)
	}
	return nil
}

func metadata(ctx context.Context, client *http.Client, url string, target any) error {
	resp, err := get(ctx, client, url, "application/vnd.github+json")
	if err != nil {
		return fmt.Errorf("check GitHub Releases: %w", err)
	}
	defer resp.Body.Close()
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
	if err := json.Unmarshal(body, target); err != nil {
		return fmt.Errorf("invalid release metadata: %w", err)
	}
	return nil
}

func discover(ctx context.Context, client *http.Client, current version.Version, beta bool) (release, error) {
	var best release
	if !beta && current.RC == 0 {
		if err := metadata(ctx, client, releaseEndpoint, &best); err != nil {
			return release{}, err
		}
		v, ok := version.Parse(best.Tag)
		if !ok || v.RC != 0 || best.Draft || best.Prerelease {
			return release{}, errors.New("GitHub did not return a stable release")
		}
		return best, nil
	}
	// The list includes prereleases and is ordered by creation time, not version.
	var highest version.Version
	for page := 1; ; page++ {
		var list []release
		url := fmt.Sprintf("%s?per_page=30&page=%d", releasesEndpoint, page)
		if err := metadata(ctx, client, url, &list); err != nil {
			return release{}, err
		}
		for _, rel := range list {
			v, ok := version.Parse(rel.Tag)
			if !ok || rel.Draft || rel.Prerelease != (v.RC != 0) {
				continue
			}
			if !beta && v.RC != 0 && v.Series != current.Series {
				continue
			}
			if v.Compare(current) >= 0 && (best.Tag == "" || v.Compare(highest) > 0) {
				best, highest = rel, v
			}
		}
		if len(list) < 30 {
			return best, nil
		}
	}
}

func releaseAsset(rel release, name string, limit int64) (asset, []byte, error) {
	var found *asset
	for i := range rel.Assets {
		if rel.Assets[i].Name == name {
			if found != nil {
				return asset{}, nil, fmt.Errorf("duplicate release asset %s", name)
			}
			found = &rel.Assets[i]
		}
	}
	if found == nil || found.State != "uploaded" || found.Size < 1 || found.Size > limit {
		return asset{}, nil, fmt.Errorf("missing or invalid release asset %s", name)
	}
	raw, ok := strings.CutPrefix(found.Digest, "sha256:")
	hash, err := hex.DecodeString(raw)
	if !ok || err != nil || len(hash) != sha256.Size {
		return asset{}, nil, fmt.Errorf("no valid SHA-256 for %s", name)
	}
	return *found, hash, nil
}

func activate(ctx context.Context, client *http.Client, dir, name string, rel release) error {
	binary, digest, err := releaseAsset(rel, name, maxBinary)
	if err != nil {
		return err
	}
	prefix := strings.TrimSuffix(name, ".exe")
	archiveName := "qwork-" + rel.Tag + "-" + strings.TrimPrefix(prefix, "qwork-") + ".zip"
	stage, err := os.MkdirTemp(dir, ".download-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	executable := filepath.Join(stage, "binary")
	dst := filepath.Join(dir, "qwork-"+rel.Tag+binarySuffix())
	commit := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return os.Rename(executable, dst)
	}
	// Releases predating portable archives can still provide a verified binary.
	// Never silently downgrade to this path if a package fails verification.
	hasPackages := false
	for _, a := range rel.Assets {
		if strings.HasSuffix(a.Name, ".zip") {
			hasPackages = true
			break
		}
	}
	if !hasPackages {
		if err := download(ctx, client, rel.Tag, binary, digest, executable); err != nil {
			return err
		}
		if err := commit(); err != nil {
			return err
		}
	} else {
		archive, hash, err := releaseAsset(rel, archiveName, maxBinary+(4<<20))
		if err != nil {
			return err
		}
		path := filepath.Join(stage, "package.zip")
		if err := download(ctx, client, rel.Tag, archive, hash, path); err != nil {
			return err
		}
		files, err := unpack(path, prefix, executable, binary, digest)
		if err != nil {
			return err
		}
		if err := installScripts(dir, rel.Tag, files, commit); err != nil {
			return err
		}
	}
	return syncInstallDir(dir)
}

// Read only the three exact entries. Never extract archive-supplied paths.
func unpack(path, prefix, executable string, binary asset, digest []byte) (scripts, error) {
	z, err := zip.OpenReader(path)
	if err != nil {
		return scripts{}, err
	}
	defer z.Close()
	exe := prefix + "/bin/qwork" + binarySuffix()
	sh, bat := prefix+"/run.sh", prefix+"/run.bat"
	wanted := map[string]*zip.File{exe: nil, sh: nil, bat: nil}
	for _, f := range z.File {
		prev, ok := wanted[f.Name]
		if !ok {
			continue
		}
		if prev != nil || !f.Mode().IsRegular() {
			return scripts{}, fmt.Errorf("invalid or duplicate package entry %s", f.Name)
		}
		wanted[f.Name] = f
	}
	for name, f := range wanted {
		if f == nil {
			return scripts{}, fmt.Errorf("missing package entry %s", name)
		}
	}
	read := func(f *zip.File) ([]byte, error) {
		if f.UncompressedSize64 == 0 || f.UncompressedSize64 > maxLauncher {
			return nil, fmt.Errorf("invalid launcher size: %s", f.Name)
		}
		r, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer r.Close()
		data, err := io.ReadAll(io.LimitReader(r, maxLauncher+1))
		if err != nil {
			return nil, err
		}
		if len(data) > maxLauncher || bytes.IndexByte(data, 0) >= 0 {
			return nil, fmt.Errorf("invalid launcher %s", f.Name)
		}
		return data, nil
	}
	var files scripts
	if files.shell, err = read(wanted[sh]); err != nil {
		return scripts{}, err
	}
	if files.batch, err = read(wanted[bat]); err != nil {
		return scripts{}, err
	}
	r, err := wanted[exe].Open()
	if err != nil {
		return scripts{}, err
	}
	defer r.Close()
	// Check the extracted executable against the standalone asset as well.
	return files, writeVerified(executable, r, binary.Size, digest)
}

func download(ctx context.Context, client *http.Client, tag string, a asset, hash []byte, path string) error {
	resp, err := get(ctx, client, downloadBase+tag+"/"+a.Name, "application/octet-stream")
	if err != nil {
		return fmt.Errorf("download update: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download update: HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength >= 0 && resp.ContentLength != a.Size {
		return errors.New("update size mismatch")
	}
	return writeVerified(path, resp.Body, a.Size, hash)
}

func writeVerified(path string, src io.Reader, size int64, hash []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(src, size+1))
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
	return f.Close()
}
