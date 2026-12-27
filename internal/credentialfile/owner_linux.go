package credentialfile

import (
	"errors"
	"os"
	"syscall"
)

func checkOwner(stat os.FileInfo) error {
	native, ok := stat.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("file ownership unknown")
	}
	if native.Uid != uint32(os.Getuid()) {
		return errors.New("file must be owned by the current user")
	}
	return nil
}
