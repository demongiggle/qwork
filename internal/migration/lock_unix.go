//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package migration

import "os"

func syncDir(root *os.Root) error {
	f, err := root.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
