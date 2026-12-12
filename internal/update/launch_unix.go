//go:build unix

package update

import (
	"os"
	"syscall"
)

func launch(next string, args []string) (int, error) {
	return 1, syscall.Exec(next, append([]string{next}, args...), os.Environ())
}

func syncInstallDir(dir string) error {
	for _, p := range []string{dir, dir + "/.."} {
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		err = f.Sync()
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}
