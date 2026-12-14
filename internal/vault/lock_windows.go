package vault

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func lock(f *os.File, wait, shared bool) error {
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK)
	if shared {
		flags = 0
	}
	if !wait {
		flags |= windows.LOCKFILE_FAIL_IMMEDIATELY
	}
	return windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &windows.Overlapped{})
}

func longName(name string) string {
	abs, e := filepath.Abs(name)
	if e != nil || strings.HasPrefix(abs, `\\?\`) {
		return name
	}
	if strings.HasPrefix(abs, `\\`) {
		return `\\?\UNC\` + abs[2:]
	}
	return `\\?\` + abs
}

func replace(src, dst string) error {
	a, e := windows.UTF16PtrFromString(longName(src))
	if e != nil {
		return e
	}
	b, e := windows.UTF16PtrFromString(longName(dst))
	if e != nil {
		return e
	}
	return windows.MoveFileEx(a, b, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

func flushDir(string) error { return nil }
