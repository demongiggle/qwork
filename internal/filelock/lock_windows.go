package filelock

import (
	"os"
	"syscall"
	"unsafe"
)

var lockFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

func Try(f *os.File, exclusive bool) error {
	const (
		lockFailImmediately = 1
		lockExclusive       = 2
		lockViolation       = syscall.Errno(33)
	)
	flags := uintptr(lockFailImmediately)
	if exclusive {
		flags |= lockExclusive
	}
	var offset syscall.Overlapped
	ok, _, err := lockFileEx.Call(f.Fd(), flags, 0, 1, 0, uintptr(unsafe.Pointer(&offset)))
	if ok != 0 {
		return nil
	}
	if err == lockViolation {
		return ErrBusy
	}
	return err
}
