//go:build !unix

package update

import (
	"errors"
	"os"
	"os/exec"
)

func launch(next string, args []string) (int, error) {
	cmd := exec.Command(next, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), nil
		}
		return 1, err
	}
	return 0, nil
}

func syncInstallDir(_ string) error { return nil }
