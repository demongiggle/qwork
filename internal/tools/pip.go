package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/DemonGiggle/qwork/internal/filelock"
)

//go:embed pip_runner.py
var pipRunner []byte

var requirement = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*(\[[a-zA-Z0-9_,.-]+\])?([~=!<>]=?[a-zA-Z0-9._+*-]+(,[~=!<>]=?[a-zA-Z0-9._+*-]+)*)?$`)
var indexURL = regexp.MustCompile(`^https://pypi\.org/simple/[a-z0-9][a-z0-9-]*/$`)

func pipCommand(command string) ([]string, bool) {
	args := strings.Fields(command)
	if len(args) >= 3 && (args[0] == "python" || args[0] == "python3") && args[1] == "-m" {
		args = args[2:]
	}
	if len(args) < 2 || (args[0] != "pip" && args[0] != "pip3") || args[1] != "install" {
		return nil, false
	}
	args = args[2:]
	if len(args) > 0 && (args[0] == "-U" || args[0] == "--upgrade") {
		args = args[1:]
	}
	return args, true
}

// The installer runs in an empty sandbox. Requests travel over its output
// pipe. Only QWork can fetch indexes and the exact files they advertise.
type pipBroker struct {
	ctx     context.Context
	client  http.Client
	dir     string
	hashes  map[string]string
	pending []byte
	seq     int
	err     error
	cancel  context.CancelFunc
}

func (b *pipBroker) receive(p []byte) {
	for len(p) > 0 && b.err == nil {
		line, rest, done := bytes.Cut(p, []byte("\n"))
		if len(b.pending)+len(line) > 8192 {
			b.pending = nil
		} else {
			b.pending = append(b.pending, line...)
		}
		if !done {
			return
		}
		s := strings.TrimSuffix(string(b.pending), "\r")
		b.pending = nil
		p = rest
		if address, ok := strings.CutPrefix(s, "QWORK_PYPI "); ok {
			b.seq++
			if err := b.fetch(address); err != nil {
				b.err = err
				b.cancel()
			}
		}
	}
}

func (b *pipBroker) fetch(address string) error {
	index := indexURL.MatchString(address)
	digest := b.hashes[address]
	if b.seq > 512 || (!index && digest == "") {
		return errors.New("pip requested an unlisted distribution or unsupported source")
	}
	req, err := http.NewRequestWithContext(b.ctx, "GET", address, nil)
	if err != nil {
		return errTransfer
	}
	if index {
		req.Header.Set("Accept", "application/vnd.pypi.simple.v1+json")
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return errTransfer
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("PyPI returned HTTP %d", resp.StatusCode)
	}
	root, err := os.OpenRoot(b.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	name := fmt.Sprintf("response-%d", b.seq)
	f, err := root.OpenFile(name+".part", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if index {
		data, e := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		if e == nil {
			e = b.register(data)
		}
		if e == nil {
			_, e = f.Write(data)
		}
		err = e
	} else {
		h := sha256.New()
		_, err = io.Copy(io.MultiWriter(f, h), resp.Body)
		if err == nil && hex.EncodeToString(h.Sum(nil)) != digest {
			err = errors.New("PyPI SHA-256 mismatch")
		}
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return root.Rename(name+".part", name)
}

func (b *pipBroker) register(data []byte) error {
	var index struct {
		Files []struct {
			URL    string
			Hashes map[string]string
			Core   json.RawMessage `json:"core-metadata"`
			Dist   json.RawMessage `json:"dist-info-metadata"`
		}
	}
	if err := json.Unmarshal(data, &index); err != nil {
		return errors.New("invalid PyPI project index")
	}
	for _, f := range index.Files {
		u, e := url.Parse(f.URL)
		if e != nil || u.Scheme != "https" || u.Host != "files.pythonhosted.org" || u.User != nil || !strings.HasPrefix(u.Path, "/packages/") || strings.Contains(u.Path, "..") || u.RawQuery != "" || u.Fragment != "" {
			continue
		}
		if hash := f.Hashes["sha256"]; len(hash) == 64 {
			b.hashes[f.URL] = hash
		}
		for _, raw := range []json.RawMessage{f.Core, f.Dist} {
			var hashes map[string]string
			if json.Unmarshal(raw, &hashes) == nil && len(hashes["sha256"]) == 64 {
				b.hashes[f.URL+".metadata"] = hashes["sha256"]
			}
		}
	}
	return nil
}

func (r *Registry) installPackages(ctx context.Context, packages []string) (string, error) {
	if r.sessionID == "" || !r.ToolEnabled("pip_install") || len(packages) == 0 {
		return "", errors.New("pip_install requires a session and PyPI package names")
	}
	for _, s := range packages {
		if len(s) > 256 || !requirement.MatchString(s) || strings.Contains(s, "..") {
			return "", errors.New("use PyPI names with optional version constraints, without paths, URLs or pip flags")
		}
	}
	dist, err := r.runtimePath()
	if err != nil || dist == "" {
		return "", errors.New("install the portable Python runtime in bin/python-dist first")
	}
	lock, err := os.OpenFile(filepath.Join(filepath.Dir(dist), ".qwork-pip.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	if err = filelock.Try(lock, true); err != nil {
		return "", fmt.Errorf("shared Python installation busy: %w", err)
	}
	dir, err := os.MkdirTemp("", "qwork-pip-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	base, err := New(dir)
	if err != nil {
		return "", err
	}
	installer, err := base.ForCLI()
	if err != nil {
		return "", err
	}
	installer.binDir = "" // The installer needs only Python.
	installer.runtimeDir = dist
	args, _ := json.Marshal(packages)
	for path, data := range map[string][]byte{"install.py": pipRunner, "packages.json": args} {
		if err := os.WriteFile(filepath.Join(installer.workspace.path, path), data, 0600); err != nil {
			return "", err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	broker := &pipBroker{ctx: ctx, cancel: cancel, client: *r.web.client, hashes: map[string]string{}}
	broker.client.Timeout = 5 * time.Minute
	broker.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	output := &shellOutput{pip: broker}
	cmd := "/runtime/bin/python3 -I install.py"
	if runtime.GOOS == "windows" {
		cmd = `"%QWORK_INSTALL_PYTHON%" -I install.py`
	}
	err = installer.runShell(ctx, cmd, output)
	if broker.err != nil {
		return "", broker.err
	}
	if err != nil {
		return "", fmt.Errorf("shared pip installation failed: %w\n%s", err, output.String())
	}
	if err = publishPackages(ctx, dist, filepath.Join(installer.workspace.path, "installed")); err != nil {
		return "", err
	}
	return "Installed for all sessions in bin/python-dist/qwork-packages.\n" + output.String(), nil
}
