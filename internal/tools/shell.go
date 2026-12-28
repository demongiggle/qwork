package tools

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/DemonGiggle/qwork/internal/config"
	"github.com/DemonGiggle/qwork/internal/update"
)

// Drain stdout and stderr even after the model's output budget is exhausted.
type shellOutput struct {
	pip       *pipBroker
	buf       bytes.Buffer
	truncated bool
}

func (o *shellOutput) Write(p []byte) (int, error) {
	if o.pip != nil {
		o.pip.receive(p)
	}
	n := min(len(p), maxOutput-o.buf.Len())
	o.buf.Write(p[:n])
	o.truncated = o.truncated || n < len(p)
	return len(p), nil
}

func (o *shellOutput) String() string {
	if o.truncated {
		return o.buf.String() + "\n…(truncated)"
	}
	return o.buf.String()
}

var errNoIsolation = errors.New("shell disabled: isolation unavailable")

// Resolve the installation independently of the active session or branch.
// Managed release slots share the original portable bin directory.
func portablePaths() (string, string) {
	exe, err := os.Executable()
	if err != nil {
		return "", ""
	}
	bin, ok := update.PortableBin(exe)
	if !ok || bin == "/bin" || bin == "/usr/bin" || bin == "/usr/local/bin" {
		return "", ""
	}
	return bin, filepath.Join(bin, "python-dist")
}

// Build the same executable search order on both systems. Only direct
// package directories and their bin children qualify, never host PATH.
func (r *Registry) portableEnv(mount string, paths []string, system ...string) ([]string, error) {
	var env []string
	if r.binDir != "" {
		info, err := os.Lstat(r.binDir)
		if err != nil || !info.IsDir() || !safeStageEntry(info) {
			return nil, fmt.Errorf("%w: expected a portable bin directory", errNoIsolation)
		}
		entries, err := os.ReadDir(r.binDir)
		if err != nil {
			return nil, err
		}
		env = append(env, "QWORK_BIN_DIR="+mount)
		paths = append(paths, mount)
		for _, entry := range entries {
			name := entry.Name()
			if !entry.IsDir() || strings.HasPrefix(name, ".") || strings.EqualFold(name, "python-dist") || strings.ContainsRune(name, os.PathListSeparator) {
				continue
			}
			pkg := filepath.Join(mount, name)
			if info, err := os.Lstat(filepath.Join(r.binDir, name, "bin")); err == nil && info.IsDir() && safeStageEntry(info) {
				paths = append(paths, filepath.Join(pkg, "bin"))
			}
			paths = append(paths, pkg)
		}
	}
	return append(env, "PATH="+strings.Join(append(paths, system...), string(os.PathListSeparator))), nil
}

func (r *Registry) runtimePath() (string, error) {
	if r.runtimeDir == "" {
		return "", nil
	}
	info, err := os.Lstat(r.runtimeDir)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%w: expected a standalone python-dist directory", errNoIsolation)
	}
	return r.runtimeDir, nil
}

// CheckPrivatePaths is called on the base registry before opening a session
// or committing provider changes. A pinned snapshot would also copy tools/.
func (r *Registry) CheckPrivatePaths(cfg config.Config) error {
	// A custom -root inside the installation's bin would expose every
	// session and the whole vault through the shared read-only mount.
	if r.binDir != "" {
		root := config.Config{Path: filepath.Dir(r.workspace.path)}
		if err := root.CheckPrivatePaths(r.binDir); err != nil {
			return errors.New("keep the work root outside the portable bin directory")
		}
	}
	return cfg.CheckPrivatePaths(r.workspace.path, r.tmp.path, r.tools.path, r.binDir, r.runtimeDir,
		filepath.Join(filepath.Dir(r.workspace.path), ".qwork", "branches"))
}
