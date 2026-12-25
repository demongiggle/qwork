package tools

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/DemonGiggle/qwork/internal/config"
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

// Only the trusted standalone runtime beside the binary can extend the system
// runtime. Never expose the installation directory or resolve programs via PATH.
func portableRuntime() string {
	exe, err := os.Executable()
	if err != nil || filepath.Base(filepath.Dir(exe)) != "bin" {
		return ""
	}
	return filepath.Join(filepath.Dir(exe), "python-dist")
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
	return cfg.CheckPrivatePaths(r.workspace.path, r.tmp.path, r.tools.path, r.runtimeDir,
		filepath.Join(filepath.Dir(r.workspace.path), ".qwork", "branches"))
}
