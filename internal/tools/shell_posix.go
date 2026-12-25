//go:build !linux && !windows

package tools

import (
	"context"
	"fmt"
)

const shellCommandDescription = "Shell unavailable on this operating system."

func (r *Registry) runShell(context.Context, string, *shellOutput) error {
	return fmt.Errorf("%w: requires Linux with Bubblewrap or Windows with AppContainer", errNoIsolation)
}
