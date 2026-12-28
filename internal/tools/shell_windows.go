package tools

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const shellTransferTimeout = 5 * time.Minute

const shellCommandDescription = "Windows Command Prompt (cmd.exe) syntax. Use relative workspace paths, %TMPDIR% and %QWORK_TOOLS_DIR%. AppContainer can deny dir. List files with for %F in (*) do @echo %F and folders with for /d %D in (*) do @echo %D."

// Each turn gets its own AppContainer, even when using the shared runtime.
// Use a random profile so existing network exemptions cannot apply.
type shellTurn struct {
	sync.Mutex
	dir, owner, profile string
	sid                 *windows.SID
	remove              func() error
	bin, dist           string
	capability          *windows.SID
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
	if t.remove != nil {
		return nil
	}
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
	if err != nil {
		return err
	}
	t.dist = dist
	shared := r.binDir
	if shared == "" {
		shared = dist // Standalone installer and runtime-only fixtures.
	}
	if shared == "" {
		return nil
	}
	if rel, e := filepath.Rel(shared, t.dir); e == nil && filepath.IsLocal(rel) {
		return errors.New("temporary directory nested in portable runtime")
	}
	t.capability, err = runtimeCapability(ctx, shared)
	if err != nil || r.binDir == "" {
		return err
	}
	parent, err := t.mkdir("qwork", false)
	if err != nil {
		return err
	}
	t.bin = filepath.Join(parent, "bin")
	if err := linkPortableBin(t.bin, shared); err != nil {
		return fmt.Errorf("link portable bin: %w", err)
	}
	if dist != "" {
		t.dist = filepath.Join(t.bin, "python-dist")
	}
	return nil
}

func (r *Registry) runShell(ctx context.Context, command string, output *shellOutput) (err error) {
	t := r.shellTurn
	if t == nil {
		t = &shellTurn{}
		defer t.close()
	}
	t.Lock()
	defer t.Unlock()
	stageCtx, cancelStage := context.WithTimeout(ctx, shellTransferTimeout)
	defer cancelStage()
	if err := t.setup(stageCtx, r); err != nil {
		return fmt.Errorf("%w: Windows AppContainer setup: %w", errNoIsolation, err)
	}
	// Only staging directories get per-turn package ACEs. The shared bin
	// capability never grants access to the application root or session data.
	var publish []func(context.Context) error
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
		before, e := scanShellTree(stageCtx, host, stage)
		if e != nil {
			return fmt.Errorf("%w: staging %s: %w", errNoIsolation, entry.name, e)
		}
		if entry.writable {
			publish = append(publish, func(ctx context.Context) error { return before.publish(ctx, host, stage) })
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
	var paths []string
	if t.dist != "" {
		paths = append(paths, t.dist, filepath.Join(t.dist, "Scripts"))
	}
	env, err := r.portableEnv(t.bin, paths, system, win)
	if err != nil {
		return err
	}
	env = append(env,
		"APPDATA="+temp, "COMSPEC="+shell, "HOME="+temp, "LOCALAPPDATA="+profile, "MPLCONFIGDIR="+temp,
		"PATHEXT=.COM;.EXE;.BAT;.CMD", "PIP_DISABLE_PIP_VERSION_CHECK=1", "PYTHONDONTWRITEBYTECODE=1", "PYTHONIOENCODING=utf-8",
		"PYTHONNOUSERSITE=1", "PYTHONUTF8=1", "QWORK_TOOLS_DIR="+filepath.Join(t.dir, "tools"),
		"SystemRoot="+win, "TEMP="+temp, "TMP="+temp, "TMPDIR="+temp, "USERPROFILE="+temp, "WINDIR="+win,
	)
	if output.pip != nil {
		output.pip.dir = filepath.Join(t.dir, "workspace")
		env = append(env, "QWORK_INSTALL_PYTHON="+filepath.Join(t.dist, "python.exe"))
	} else if t.dist != "" {
		env = append(env, "PYTHONPATH="+filepath.Join(t.dist, "qwork-packages"))
	}
	if err := stageCtx.Err(); err != nil {
		return fmt.Errorf("Windows shell staging: %w", err)
	}
	cancelStage()
	// The package installer already supplies its own end-to-end deadline.
	commandCtx := ctx
	if output.pip == nil {
		var cancel context.CancelFunc
		commandCtx, cancel = context.WithTimeout(ctx, shellTimeout)
		defer cancel()
	}
	code, err := runAppContainer(commandCtx, filepath.Join(t.dir, "workspace"), shell, command, env, t.sid, t.capability, output)
	if commandCtx.Err() != nil {
		return fmt.Errorf("Windows shell command: %w", commandCtx.Err())
	}
	if err != nil {
		return fmt.Errorf("%w: Windows AppContainer: %v", errNoIsolation, err)
	}
	publishCtx, cancelPublish := context.WithTimeout(ctx, shellTransferTimeout)
	defer cancelPublish()
	for _, commit := range publish {
		if err := commit(publishCtx); err != nil {
			return fmt.Errorf("publishing shell changes: %w", err)
		}
	}
	if code != 0 {
		return fmt.Errorf("exit status %d", code)
	}
	return nil
}
