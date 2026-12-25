package tools

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/sys/windows"
)

const shellCommandDescription = "Windows Command Prompt (cmd.exe) syntax. Use relative workspace paths, %TMPDIR% and %QWORK_TOOLS_DIR%."

// Share the read-only runtime within a pinned turn, never across sessions.
// Use a random profile so existing network exemptions cannot apply.
type shellTurn struct {
	sync.Mutex
	dir, owner, profile string
	sid                 *windows.SID
	remove              func() error
	packages            os.FileInfo
}

func (t *shellTurn) close() {
	t.Lock()
	defer t.Unlock()
	if t.remove != nil {
		t.remove()
		os.RemoveAll(t.dir)
		t.remove = nil
	}
}

func safeStageEntry(info fs.FileInfo) bool {
	return (info.IsDir() || info.Mode().IsRegular()) && info.Sys().(*syscall.Win32FileAttributeData).FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0
}
func checkStageFile(file *os.File) error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &info); err != nil {
		return err
	}
	if info.NumberOfLinks != 1 || info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
		return errors.New("unsupported hard link or reparse point")
	}
	return nil
}

func (t *shellTurn) mkdir(name string, writable bool) (string, error) {
	path := filepath.Join(t.dir, name)
	if err := os.Mkdir(path, 0700); err != nil {
		return "", err
	}
	rights := "0x1200a9" // read and execute
	if writable {
		rights = "0x1301bf" // modify
	}
	return path, restrictStage(path, t.owner, "(A;OICI;"+rights+";;;"+t.sid.String()+")", writable)
}

func (t *shellTurn) setup(ctx context.Context, r *Registry) (err error) {
	var current os.FileInfo
	if r.runtimeDir != "" {
		current, _ = os.Stat(filepath.Join(r.runtimeDir, "qwork-packages"))
	}
	if t.remove != nil {
		if current == nil && t.packages == nil || current != nil && t.packages != nil && os.SameFile(current, t.packages) {
			return nil
		}
		t.remove()
		t.remove = nil
		os.RemoveAll(t.dir)
	}
	t.packages = current
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	t.owner = user.User.Sid.String()
	t.dir, err = os.MkdirTemp("", "qwork-shell-")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			if t.remove != nil {
				t.remove()
				t.remove = nil
			}
			os.RemoveAll(t.dir)
		}
	}()
	volume, err := windows.UTF16PtrFromString(filepath.VolumeName(t.dir) + `\`)
	if err != nil {
		return err
	}
	var flags uint32
	if windows.GetDriveType(volume) != windows.DRIVE_FIXED || windows.GetVolumeInformation(volume, nil, 0, nil, nil, &flags, nil, 0) != nil || flags&windows.FILE_PERSISTENT_ACLS == 0 {
		return errors.New("AppContainer requires a local temporary drive with persistent ACLs")
	}
	t.profile = "QWork.Shell." + rand.Text()
	t.sid, t.remove, err = createShellProfile(t.profile)
	if err != nil {
		return err
	}
	if err := restrictStage(t.dir, t.owner, "(A;;0x20;;;"+t.sid.String()+")", false); err != nil {
		return err
	}
	dist, err := r.runtimePath()
	if err != nil || dist == "" {
		return err
	}
	if rel, e := filepath.Rel(dist, t.dir); e == nil && filepath.IsLocal(rel) {
		return errors.New("temporary directory nested in Python runtime")
	}
	target, err := t.mkdir("runtime", false)
	if err != nil {
		return err
	}
	from, err := os.OpenRoot(dist)
	if err != nil {
		return err
	}
	defer from.Close()
	to, err := os.OpenRoot(target)
	if err != nil {
		return err
	}
	defer to.Close()
	_, err = scanShellTree(ctx, from, to)
	return err
}

func (r *Registry) runShell(ctx context.Context, command string, output *shellOutput) (err error) {
	t := r.shellTurn
	if t == nil {
		t = &shellTurn{}
		defer t.close()
	}
	t.Lock()
	defer t.Unlock()
	if err := t.setup(ctx, r); err != nil {
		return fmt.Errorf("%w: Windows AppContainer setup: %v", errNoIsolation, err)
	}
	// Only staging directories get package ACEs. Validate all session roots
	// before copying. Never grant access to the launcher, config or host PATH.
	var publish []func() error
	for _, entry := range []struct {
		name     string
		dir      toolDirectory
		writable bool
	}{
		{"workspace", r.workspace, true}, {"tmp", r.tmp, true}, {"tools", r.tools, false},
	} {
		host, e := openCheckedRoot(entry.dir)
		if e != nil {
			return fmt.Errorf("%w: %v", errNoIsolation, e)
		}
		defer host.Close()
		if rel, e := filepath.Rel(entry.dir.path, t.dir); e == nil && filepath.IsLocal(rel) {
			return fmt.Errorf("%w: nested temporary directory", errNoIsolation)
		}
		path, e := t.mkdir(entry.name, entry.writable)
		if e != nil {
			return fmt.Errorf("%w: %v", errNoIsolation, e)
		}
		defer func() { err = errors.Join(err, os.RemoveAll(path)) }()
		stage, e := os.OpenRoot(path)
		if e != nil {
			return e
		}
		defer stage.Close()
		before, e := scanShellTree(ctx, host, stage)
		if e != nil {
			return fmt.Errorf("%w: staging %s: %v", errNoIsolation, entry.name, e)
		}
		if entry.writable {
			publish = append(publish, func() error { return before.publish(ctx, host, stage) })
		}
	}
	// Windows redirects TMP and TEMP below LOCALAPPDATA for AppContainers.
	// Keep this per-command profile separate from persistent TMPDIR scratch.
	profile, err := t.mkdir("profile", true)
	if err != nil {
		return fmt.Errorf("%w: %v", errNoIsolation, err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(profile)) }()
	if err := os.MkdirAll(filepath.Join(profile, "Packages", t.profile, "AC", "Temp"), 0700); err != nil {
		return fmt.Errorf("%w: %v", errNoIsolation, err)
	}
	win, err := windows.GetWindowsDirectory()
	if err != nil {
		return err
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	shell := filepath.Join(system, "cmd.exe")
	temp := filepath.Join(t.dir, "tmp")
	dist := filepath.Join(t.dir, "runtime")
	path := strings.Join([]string{dist, filepath.Join(dist, "Scripts"), system, win}, ";")
	env := []string{
		"APPDATA=" + temp, "COMSPEC=" + shell, "HOME=" + temp, "LOCALAPPDATA=" + profile, "MPLCONFIGDIR=" + temp,
		"PATH=" + path, "PATHEXT=.COM;.EXE;.BAT;.CMD", "PIP_DISABLE_PIP_VERSION_CHECK=1", "PYTHONDONTWRITEBYTECODE=1", "PYTHONIOENCODING=utf-8",
		"PYTHONNOUSERSITE=1", "PYTHONUTF8=1", "QWORK_TOOLS_DIR=" + filepath.Join(t.dir, "tools"),
		"SystemRoot=" + win, "TEMP=" + temp, "TMP=" + temp, "TMPDIR=" + temp, "USERPROFILE=" + temp, "WINDIR=" + win,
	}
	if output.pip != nil {
		output.pip.dir = filepath.Join(t.dir, "workspace")
	} else {
		env = append(env, "PYTHONPATH="+filepath.Join(dist, "qwork-packages"))
	}
	code, err := runAppContainer(ctx, filepath.Join(t.dir, "workspace"), shell, command, env, t.sid, output)
	if err != nil {
		return fmt.Errorf("%w: Windows AppContainer: %v", errNoIsolation, err)
	}
	for _, commit := range publish {
		if err := commit(); err != nil {
			return fmt.Errorf("publishing shell changes: %w", err)
		}
	}
	if code != 0 {
		return fmt.Errorf("exit status %d", code)
	}
	return nil
}
