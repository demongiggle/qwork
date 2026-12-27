// Package credentialfile protects OAuth and API key files.
package credentialfile

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
)

// ReadFile checks the directory entry before opening it (in particular, avoid
// opening a FIFO), then checks the same handle used to read the secret.
func ReadFile(path string, maxSize int64) ([]byte, error) {
	entry, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if err := Check(entry, maxSize); err != nil {
		return nil, err
	}
	f, err := openForRead(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	live, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if err := Check(live, maxSize); err != nil {
		return nil, err
	}
	if !os.SameFile(entry, live) {
		return nil, errors.New("credential file changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxSize {
		return nil, fmt.Errorf("file exceeds %d bytes", maxSize)
	}
	return data, nil
}

// Check validates metadata without including a potentially expanded path in errors.
// Windows additionally checks the owner and ACL on the open handle.
func Check(stat os.FileInfo, maxSize int64) error {
	if stat.Mode()&os.ModeSymlink != 0 {
		return errors.New("file must not be a symlink")
	}
	if !stat.Mode().IsRegular() {
		return errors.New("file must be a regular file")
	}
	if perm := stat.Mode().Perm(); runtime.GOOS != "windows" && perm != 0600 && perm != 0400 {
		return fmt.Errorf("file must have mode 0600 or 0400 (has %04o)", perm)
	}
	if err := checkOwner(stat); err != nil {
		return err
	}
	if stat.Size() > maxSize {
		return fmt.Errorf("file exceeds %d bytes", maxSize)
	}
	return nil
}
