//go:build !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !windows

package filelock

import (
	"errors"
	"os"
)

func Try(_ *os.File, _ bool) error {
	return errors.New("file locking is not supported on this operating system")
}
