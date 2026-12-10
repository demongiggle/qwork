package tools

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
)

const shellCommandDescription = "Command string in Windows Command Prompt (cmd.exe) syntax."

func (r *Registry) shellCommand(ctx context.Context, command string) (*exec.Cmd, error) {
	// cmd.exe silently falls back to the Windows directory for a UNC working directory.
	if strings.HasPrefix(r.workspace.path, `\\`) {
		return nil, fmt.Errorf("cmd.exe requires a drive-letter workspace path, got %q", r.workspace.path)
	}
	cmd := exec.CommandContext(ctx, "cmd.exe")
	// cmd.exe parses the text after /c itself. /s strips the outer pair of
	// quotes while preserving quotes and shell operators inside the command.
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /d /s /c "` + command + `"`}
	return cmd, nil
}
