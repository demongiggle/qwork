package update

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	launchers "github.com/DemonGiggle/qwork"
	"github.com/DemonGiggle/qwork/internal/filelock"
	"github.com/DemonGiggle/qwork/internal/version"
)

const maxLauncher = 1 << 20

type scripts struct {
	shell, batch []byte
}

func installLock(dir string) (*os.File, error) {
	lock, err := os.OpenFile(filepath.Join(dir, ".install-lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = filelock.Try(lock, true); err != nil {
		lock.Close()
		if errors.Is(err, filelock.ErrBusy) {
			return nil, ErrBusy
		}
		return nil, err
	}
	return lock, nil
}

// Old base executables can only download a versioned binary. Let the selected
// slot complete that upgrade offline, exactly once, using its own embedded files.
// Never let a stale process revert a newer installation.
func finishLaunchers(bin, tag string, current version.Version) error {
	dir, err := slotDir(bin, false)
	if err != nil {
		return err
	}
	marker := filepath.Join(dir, ".launchers-"+tag)
	if _, err := os.Lstat(marker); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	lock, err := installLock(dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	if next, err := newerSlot(bin, current); err != nil || next != "" {
		return err
	}
	if _, err := os.Lstat(marker); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return installScripts(dir, tag, scripts{[]byte(launchers.Shell), []byte(launchers.Batch)}, nil)
}

type launcherChange struct {
	path           string
	data, previous []byte
	mode, oldMode  os.FileMode
	existed        bool
}

// Write alongside the destination so a launcher can never be read half-written.
// Use a new inode even when the previous script has hard links.
func replaceScript(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".qwork-launcher-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Chmod(mode); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Caller holds the installation lock. Validate both targets and save private
// copies before replacing either. Commit the executable last.
func installScripts(dir, tag string, files scripts, commit func() error) (err error) {
	root := filepath.Dir(filepath.Dir(dir))
	changes := []launcherChange{
		{path: filepath.Join(root, "run.sh"), data: files.shell, mode: 0755},
		{path: filepath.Join(root, "run.bat"), data: files.batch, mode: 0644},
	}
	var pending []launcherChange
	for _, c := range changes {
		info, statErr := os.Lstat(c.path)
		if statErr == nil {
			if !info.Mode().IsRegular() || info.Size() > maxLauncher {
				return fmt.Errorf("refusing to replace non-regular or oversized launcher %s", c.path)
			}
			c.existed = true
			c.oldMode = info.Mode().Perm()
			c.previous, err = os.ReadFile(c.path)
			if err != nil {
				return err
			}
			needsExec := runtime.GOOS != "windows" && c.mode&0100 != 0 && c.oldMode&0100 == 0
			if bytes.Equal(c.previous, c.data) && !needsExec {
				continue
			}
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return statErr
		}
		pending = append(pending, c)
	}
	for _, c := range pending {
		if !c.existed || bytes.Equal(c.previous, c.data) {
			continue
		}
		backup, err := os.CreateTemp(dir, filepath.Base(c.path)+".before-"+tag+"-*")
		if err != nil {
			return err
		}
		_, writeErr := backup.Write(c.previous)
		if err := errors.Join(writeErr, backup.Sync(), backup.Close()); err != nil {
			return err
		}
	}
	for _, c := range pending {
		if err := replaceScript(c.path, c.data, c.mode); err != nil {
			return err
		}
		defer func() {
			if err == nil {
				return
			}
			if c.existed {
				err = errors.Join(err, replaceScript(c.path, c.previous, c.oldMode))
			} else {
				err = errors.Join(err, os.Remove(c.path))
			}
		}()
	}
	if len(pending) > 0 {
		if err := syncInstallDir(filepath.Dir(dir)); err != nil {
			return err
		}
	}
	marker := filepath.Join(dir, ".launchers-"+tag)
	f, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	// An interrupted install can leave a marker before the executable rename.
	// A retry has just checked and applied both scripts again under the lock.
	if errors.Is(err, os.ErrExist) && commit != nil {
		if info, statErr := os.Lstat(marker); statErr == nil && info.Mode().IsRegular() {
			return commit()
		}
	}
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(marker))
		}
	}()
	if err := f.Close(); err != nil {
		return err
	}
	if commit != nil {
		return commit()
	}
	return nil
}
