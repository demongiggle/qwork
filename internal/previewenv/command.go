// Package previewenv launches headless renderers with a disposable home.
// Executable discovery and provider authentication stay in the parent.
package previewenv

import (
	"context"
	"os/exec"
)

// Command uses the caller's private, per-preview directory. Build the child
// environment from scratch: credentials can have arbitrary variable names.
func Command(ctx context.Context, dir, exe string, args ...string) (*exec.Cmd, error) {
	env, err := platformEnv(dir)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = dir
	cmd.Env = append(env, "HOME="+dir, "TMPDIR="+dir, "TMP="+dir, "TEMP="+dir)
	return cmd, nil
}
