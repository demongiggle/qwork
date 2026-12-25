//go:build !linux && !windows

package tools

import (
	"context"
	"fmt"
	"os"
)

const shellCommandDescription = "Shell unavailable on this operating system."

func (r *Registry) runShell(context.Context, string, *shellOutput) error {
	return fmt.Errorf("%w: requires Linux with Bubblewrap or Windows with AppContainer", errNoIsolation)
}

func safeStageEntry(os.FileInfo) bool { return false }
func checkStageFile(*os.File) error   { return errNoIsolation }

func publishPackages(context.Context, string, string) error { return errNoIsolation }
