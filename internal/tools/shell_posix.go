//go:build !windows

package tools

import (
	"context"
	"os/exec"
)

const shellCommandDescription = "Command string in sh syntax."

func (r *Registry) shellCommand(ctx context.Context, command string) (*exec.Cmd, error) {
	return exec.CommandContext(ctx, "sh", "-c", command), nil
}
