//go:build unix

package credentialfile

import (
	"os"
	"syscall"
)

// A replacement between Lstat and Open must not follow a symlink or block
// on a FIFO. ReadFile verifies identity and permissions on the result.
func openForRead(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}

// Unix permission checks use the metadata already obtained with Lstat.
func CheckReplacement(path string) error { return nil }

func CreateTemp(dir, prefix string) (*os.File, error) {
	return os.CreateTemp(dir, prefix+"*")
}
