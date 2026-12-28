package tools

import (
	"context"
	"encoding/binary"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const shellCommandDescription = "Command string in sh syntax. Use /workspace, /tmp and read-only /tools."

// A private network namespace isolates even loopback. Also refuse socket()
// (including filesystem Unix sockets), io_uring (which can create sockets
// without the socket syscall), and nested user namespaces (unshare, clone with
// CLONE_NEWUSER, and clone3 with ENOSYS so libc falls back to clone).
// Enforcing the userns block in our own seccomp filter provides the same
// protection as bwrap --disable-userns while working on older Bubblewrap releases
// such as 0.6.1. socketpair remains available for local IPC.
func shellFilter() (*os.File, error) {
	arch := map[string]uint32{"amd64": unix.AUDIT_ARCH_X86_64, "arm64": unix.AUDIT_ARCH_AARCH64}[runtime.GOARCH]
	if arch == 0 {
		return nil, fmt.Errorf("unsupported Linux architecture %s", runtime.GOARCH)
	}
	const (
		load  = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
		equal = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
		jset  = unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K
		ret   = unix.BPF_RET | unix.BPF_K
	)
	filter := []unix.SockFilter{
		{Code: load, K: 4},                                                     // seccomp_data.arch
		{Code: equal, K: arch, Jf: 10},                                         // wrong arch -> EPERM
		{Code: load, K: 0},                                                     // seccomp_data.nr
		{Code: unix.BPF_ALU | unix.BPF_AND | unix.BPF_K, K: 0xbfffffff},        // mask x32 bit
		{Code: equal, K: unix.SYS_SOCKET, Jt: 7},                               // socket -> EPERM
		{Code: equal, K: unix.SYS_IO_URING_SETUP, Jt: 6},                       // io_uring_setup -> EPERM
		{Code: equal, K: unix.SYS_UNSHARE, Jt: 5},                              // unshare -> EPERM
		{Code: equal, K: unix.SYS_CLONE3, Jt: 5},                               // clone3 -> ENOSYS (fallback to clone)
		{Code: equal, K: unix.SYS_CLONE, Jf: 2},                                // non-clone -> ALLOW
		{Code: load, K: 16},                                                    // seccomp_data.args[0] low 32 bits (LE)
		{Code: jset, K: unix.CLONE_NEWUSER, Jt: 1},                             // clone(CLONE_NEWUSER) -> EPERM
		{Code: ret, K: unix.SECCOMP_RET_ALLOW},                                 // ALLOW
		{Code: ret, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)},            // EPERM
		{Code: ret, K: unix.SECCOMP_RET_ERRNO | uint32(unix.ENOSYS)},           // ENOSYS
	}
	fd, err := unix.MemfdCreate("qwork-seccomp", unix.MFD_CLOEXEC)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), "qwork-seccomp")
	if err = binary.Write(file, binary.NativeEndian, filter); err == nil {
		_, err = file.Seek(0, 0)
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func checkLinuxTree(dir toolDirectory) error {
	root, err := openCheckedRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		stat := info.Sys().(*syscall.Stat_t)
		if stat.Dev != dir.info.Sys().(*syscall.Stat_t).Dev || (!info.IsDir() && (!info.Mode().IsRegular() || stat.Nlink != 1)) {
			return fmt.Errorf("unsupported link, mount or special file %q", path)
		}
		return nil
	})
}

func (r *Registry) runShell(ctx context.Context, command string, output *shellOutput) error {
	const bwrap = "/usr/bin/bwrap"
	if _, err := os.Stat(bwrap); err != nil {
		return fmt.Errorf("%w: install Bubblewrap at %s", errNoIsolation, bwrap)
	}
	for _, dir := range []toolDirectory{r.workspace, r.tmp, r.tools} {
		if err := checkLinuxTree(dir); err != nil {
			return fmt.Errorf("%w: %v", errNoIsolation, err)
		}
	}
	dist, err := r.runtimePath()
	if err != nil {
		return err
	}
	filter, err := shellFilter()
	if err != nil {
		return fmt.Errorf("%w: seccomp: %v", errNoIsolation, err)
	}
	defer filter.Close()
	args := []string{"--unshare-all", "--unshare-user", "--die-with-parent", "--new-session", "--cap-drop", "ALL", "--seccomp", "3", "--proc", "/proc", "--dev", "/dev"}
	for _, path := range []string{"/bin", "/lib", "/lib64", "/usr/bin", "/usr/lib", "/usr/lib64", "/usr/share/fonts", "/usr/share/fontconfig", "/usr/share/locale", "/usr/share/zoneinfo", "/etc/ld.so.cache", "/etc/fonts", "/etc/localtime"} {
		args = append(args, "--ro-bind-try", path, path)
	}
	const bin = "/qwork/bin"
	if r.binDir != "" {
		args = append(args, "--ro-bind", r.binDir, bin)
	}
	var paths []string
	if dist != "" {
		args = append(args, "--ro-bind", dist, "/runtime")
		paths = append(paths, "/runtime/bin")
	}
	args = append(args, "--bind", r.workspace.path, "/workspace", "--bind", r.tmp.path, "/tmp", "--ro-bind", r.tools.path, "/tools",
		"--remount-ro", "/", "--chdir", "/workspace", "--", "/bin/sh", "-c", command)
	cmd := exec.CommandContext(ctx, bwrap, args...)
	env, err := r.portableEnv(bin, paths, "/usr/bin", "/bin")
	if err != nil {
		return err
	}
	cmd.Env = append(env, "HOME=/tmp", "TMPDIR=/tmp", "TMP=/tmp", "TEMP=/tmp", "QWORK_TOOLS_DIR=/tools", "LANG=C.UTF-8", "PYTHONNOUSERSITE=1", "PYTHONUTF8=1", "PYTHONDONTWRITEBYTECODE=1", "PIP_DISABLE_PIP_VERSION_CHECK=1")
	if output.pip != nil {
		output.pip.dir = r.workspace.path
	} else if dist != "" {
		cmd.Env = append(cmd.Env, "PYTHONPATH=/runtime/qwork-packages")
	}
	cmd.ExtraFiles = []*os.File{filter}
	cmd.Stdout, cmd.Stderr = output, output
	cmd.WaitDelay = time.Second
	err = cmd.Run()
	if err != nil && (cmd.ProcessState == nil || strings.HasPrefix(output.buf.String(), "bwrap:")) {
		return fmt.Errorf("%w: check Bubblewrap, user namespaces and seccomp (%v)", errNoIsolation, err)
	}
	return err
}

func safeStageEntry(info fs.FileInfo) bool {
	return info.IsDir() || info.Mode().IsRegular()
}
func checkStageFile(file *os.File) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return fmt.Errorf("expected regular unlinked file")
	}
	return nil
}
