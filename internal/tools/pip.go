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
	if len(args) >= 3 && isPythonBin(args[0]) && args[1] == "-m" {
		args = args[2:]
	}
	if len(args) == 0 || !isPipBin(args[0]) {
		return nil, false
	}
	args = args[1:]
	for len(args) > 0 && isHarmlessPipGlobalFlag(args[0]) {
		args = args[1:]
	}
	if len(args) == 0 || args[0] != "install" {
		return nil, false
	}
	var packages []string
	for _, arg := range args[1:] {
		if isHarmlessPipInstallFlag(arg) {
			continue
		}
		packages = append(packages, unquotePipArg(arg))
	}
	return packages, true
}

func isPythonBin(arg string) bool {
	name := stripRuntimeBin(arg)
	return name == "python" || name == "python3" || isVersionedBin(name, "python3.")
}

func isPipBin(arg string) bool {
	name := stripRuntimeBin(arg)
	return name == "pip" || name == "pip3" || isVersionedBin(name, "pip3.")
}

func stripRuntimeBin(arg string) string {
	arg = strings.TrimPrefix(arg, "/runtime/bin/")
	if strings.ContainsAny(arg, `/\`) {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(arg), ".exe")
}

func isVersionedBin(name, prefix string) bool {
	rest, ok := strings.CutPrefix(name, prefix)
	if !ok || rest == "" {
		return false
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] < '0' || rest[i] > '9' {
			return false
		}
	}
	return true
}

func isHarmlessPipGlobalFlag(arg string) bool {
	switch arg {
	case "-q", "-qq", "--quiet", "--no-cache-dir", "--disable-pip-version-check", "--isolated":
		return true
	default:
		return false
	}
}

func isHarmlessPipInstallFlag(arg string) bool {
	if isHarmlessPipGlobalFlag(arg) {
		return true
	}
	switch arg {
	case "-U", "--upgrade", "-qU", "-Uq", "--break-system-packages", "--user":
		return true
	default:
		return false
	}
}

func unquotePipArg(arg string) string {
	if len(arg) >= 2 && ((arg[0] == '"' && arg[len(arg)-1] == '"') || (arg[0] == '\'' && arg[len(arg)-1] == '\'')) {
		return arg[1 : len(arg)-1]
	}
	return arg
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
	if !r.ToolEnabled("pip_install") {
		return "", errors.New("pip_install is disabled")
	}
	if r.sessionID == "" || len(packages) == 0 {
		return "", errors.New("pip_install requires a session and PyPI package names")
	}
	for _, s := range packages {
		if len(s) > 256 || !requirement.MatchString(s) || strings.Contains(s, "..") {
			return "", errors.New("use the pip_install tool with PyPI names and optional version constraints, without paths, URLs, shell syntax or unsupported pip flags")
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
