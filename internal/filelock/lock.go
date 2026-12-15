// Package filelock provides non-blocking shared and exclusive file locks.
// Try holds the lock until the caller closes the open file.
package filelock

import "errors"

var ErrBusy = errors.New("file already locked")
