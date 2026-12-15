//go:build !windows

package vault

import (
	"os"

	"golang.org/x/sys/unix"
)

func lock(f *os.File, wait, shared bool) error {
	flags := unix.LOCK_EX
	if shared {
		flags = unix.LOCK_SH
	}
	if !wait {
		flags |= unix.LOCK_NB
	}
	return unix.Flock(int(f.Fd()), flags)
}

func replace(src, dst string) error { return os.Rename(src, dst) }

func flushDir(dir string) error {
	f, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}
