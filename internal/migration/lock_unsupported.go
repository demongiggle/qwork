//go:build !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !windows

package migration

import "os"

func syncDir(_ *os.Root) error { return nil }
