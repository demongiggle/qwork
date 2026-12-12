//go:build !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !windows

package migration

import (
	"errors"
	"os"
)

func lock(_ *os.File, _ bool) error {
	return errors.New("workdir locking is not supported on this operating system")
}

func syncDir(_ *os.Root) error { return nil }
