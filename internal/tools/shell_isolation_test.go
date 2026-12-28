//go:build windows || linux

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/DemonGiggle/qwork/internal/config"
	"github.com/DemonGiggle/qwork/internal/secretstore"
	"github.com/DemonGiggle/qwork/internal/vault"
)

func TestShellFailsClosed(t *testing.T) {
	r, root := newTestRegistry(t)
	if _, err := r.shell(t.Context(), "echo forbidden"); !errors.Is(err, errNoIsolation) {
		t.Fatal("unscoped execution", err)
	}
	s, err := r.ForCLI()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.ForSession(".cli"); err == nil {
		t.Fatal("web session can select CLI directory")
	}
	if err := os.Rename(s.WorkspaceDir(), filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(s.WorkspaceDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.shell(t.Context(), "echo forbidden > escaped.txt"); !errors.Is(err, errNoIsolation) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.WorkspaceDir(), "escaped.txt")); !os.IsNotExist(err) {
		t.Fatal("ran after directory replacement")
	}
}

func TestShellRejectsHostHardlink(t *testing.T) {
	s := shellRegistry(t)
	private := filepath.Join(t.TempDir(), "private.txt")
	if err := os.WriteFile(private, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(private, filepath.Join(s.WorkspaceDir(), "alias")); err != nil {
		t.Skip(err)
	}
	if _, err := s.shell(t.Context(), "echo changed > alias"); !errors.Is(err, errNoIsolation) {
		t.Fatal("shell accepted hard link", err)
	}
	if data, _ := os.ReadFile(private); string(data) != "synthetic" {
		t.Fatal("changed external file")
	}
}

func TestShellOutputAndCancellation(t *testing.T) {
	var out shellOutput
	input := strings.Repeat("z", maxOutput*4)
	if n, _ := out.Write([]byte(input)); n != len(input) || out.buf.Len() != maxOutput || !strings.HasSuffix(out.String(), "…(truncated)") {
		t.Fatal("unbounded output")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := shellRegistry(t).shell(ctx, "echo no"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestShellMirror(t *testing.T) {
	open := func() *os.Root {
		r, err := os.OpenRoot(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { r.Close() })
		return r
	}
	host, stage := open(), open()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(host.WriteFile("in", []byte("old"), 0600))
	must(host.WriteFile("remove", []byte("old"), 0600))
	before, err := scanShellTree(t.Context(), host, stage)
	must(err)
	must(stage.Remove("remove"))
	must(stage.WriteFile("in", []byte("new"), 0600))
	must(stage.Mkdir("reports", 0700))
	must(stage.WriteFile("reports/result", []byte("new"), 0600))
	must(before.publish(t.Context(), host, stage))
	if _, err := host.Stat("remove"); !os.IsNotExist(err) {
		t.Fatal("deletion lost")
	}
	for _, path := range []string{"in", "reports/result"} {
		if got, err := host.ReadFile(path); err != nil || string(got) != "new" {
			t.Fatal("write lost", err)
		}
	}
	before, err = scanShellTree(t.Context(), host, nil)
	must(err)
	must(host.WriteFile("in", []byte("concurrent"), 0600))
	must(stage.Remove("in"))
	if before.publish(t.Context(), host, stage) == nil {
		t.Fatal("concurrent change lost")
	}
	if got, _ := host.ReadFile("in"); string(got) != "concurrent" {
		t.Fatal("overwrote user file")
	}
}

// The very same saved script executes in a follow-up and starts its own child.
// No public endpoints are involved. Check host delivery, including silent UDP drops.
func TestShellIsolation(t *testing.T) {
	r, root := newTestRegistry(t)
	if runtime.GOOS == "windows" {
		r.runtimeDir = os.Getenv("QWORK_TEST_PYTHON_DIST")
		if r.runtimeDir == "" {
			t.Skip("supply a standalone test runtime via QWORK_TEST_PYTHON_DIST")
		}
	}
	for _, key := range []string{"QWORK_SYNTHETIC_SECRET", "OPENAI_API_KEY", "CUSTOM_VENDOR_AUTH", "UNRELATED", "HTTPS_PROXY", "DBUS_SESSION_BUS_ADDRESS", "GNOME_KEYRING_CONTROL"} {
		t.Setenv(key, "never-expose")
	}
	parent, err := r.ForSession("main")
	if err != nil {
		t.Fatal(err)
	}
	follow, err := r.Branch(filepath.Join(root, ".qwork", "branches", "main"), "follow")
	if err != nil {
		t.Fatal(err)
	}
	cli, err := r.ForCLI()
	if err != nil {
		t.Fatal(err)
	}
	blocked := []string{
		filepath.Join(root, "qwork.toml"), filepath.Join(root, ".qwork", "auth", "test.key"),
		filepath.Join(parent.WorkspaceDir(), "other.txt"), filepath.Join(parent.TmpDir(), "other.txt"),
		filepath.Join(cli.WorkspaceDir(), "cli.txt"), filepath.Join(t.TempDir(), "private.txt"),
	}
	for _, path := range blocked {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("synthetic"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	tcp, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	udp, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	// Host controls prove these listeners work before the isolated attempt.
	c, err := net.Dial("tcp4", tcp.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	peer, err := tcp.Accept()
	if err != nil {
		t.Fatal(err)
	}
	peer.Close()
	u, err := net.Dial("udp4", udp.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	if _, err := u.Write([]byte("control")); err != nil {
		t.Fatal(err)
	}
	udp.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, _, err := udp.ReadFrom(make([]byte, 16)); err != nil {
		t.Fatal(err)
	}
	var credentialTarget string
	if runtime.GOOS == "windows" && os.Getenv("QWORK_TEST_CREDENTIAL_STORE") == "1" {
		credentialTarget = "QWork/Test/" + filepath.Base(t.TempDir()) + time.Now().Format("150405.000000000")
		if err := secretstore.System.Put(credentialTarget, []byte("synthetic-store-test")); err != nil {
			t.Fatal(err)
		}
		defer secretstore.System.Delete(credentialTarget)
		if _, err := secretstore.System.Get(credentialTarget); err != nil {
			t.Fatal(err)
		}
	}
	args, _ := json.Marshal(map[string]any{"credentialTarget": credentialTarget, "blocked": blocked, "tcp": tcp.Addr().(*net.TCPAddr).Port, "udp": udp.LocalAddr().(*net.UDPAddr).Port})
	script := `import json, os, socket, subprocess, sys, tempfile
from pathlib import Path
fixture=json.loads(Path("fixture.json").read_text())
for key in ("QWORK_SYNTHETIC_SECRET", "OPENAI_API_KEY", "CUSTOM_VENDOR_AUTH", "UNRELATED", "HTTPS_PROXY", "DBUS_SESSION_BUS_ADDRESS", "GNOME_KEYRING_CONTROL"):
    assert key not in os.environ, key
for key in ("PATH", "HOME", "TEMP", "TMP", "TMPDIR", "QWORK_TOOLS_DIR"):
    assert os.environ[key], key
if fixture["credentialTarget"]:
    import ctypes
    result = ctypes.c_void_p()
    read = ctypes.WinDLL("advapi32", use_last_error=True).CredReadW
    read.argtypes = [ctypes.c_wchar_p, ctypes.c_uint, ctypes.c_uint, ctypes.POINTER(ctypes.c_void_p)]
    assert not read(fixture["credentialTarget"], 1, 0, ctypes.byref(result)), "host credential accessible"
    assert ctypes.get_last_error() in (5, 1168, 1312), ctypes.get_last_error()
for path in fixture["blocked"]:
    for mode in ("rb", "r+b"):
        try:
            open(path, mode).close()
        except (PermissionError, FileNotFoundError):
            continue
        raise AssertionError("host file accessible")
try:
    open(__file__, "r+b").close()
except OSError:
    pass
else:
    raise AssertionError("writable saved tool")
if sys.platform == "linux":
    import ctypes, errno, platform, signal, threading
    for family in (socket.AF_INET, socket.AF_INET6, socket.AF_UNIX):
        try:
            socket.socket(family).close()
        except PermissionError:
            continue
        raise AssertionError("socket creation permitted")
    libc = ctypes.CDLL(None, use_errno=True)
    CLONE_NEWUSER = 0x10000000
    # unshare(CLONE_NEWUSER) must be denied by seccomp.
    assert libc.unshare(CLONE_NEWUSER) == -1 and ctypes.get_errno() == errno.EPERM, ctypes.get_errno()
    # clone(CLONE_NEWUSER) and clone3 must be denied by seccomp.
    nr_clone = {"x86_64": 56, "aarch64": 220}[platform.machine()]
    nr_clone3 = 435
    libc.syscall.restype = ctypes.c_long
    assert libc.syscall(ctypes.c_long(nr_clone), ctypes.c_ulong(CLONE_NEWUSER | signal.SIGCHLD), ctypes.c_void_p(0), ctypes.c_void_p(0), ctypes.c_void_p(0), ctypes.c_ulong(0)) == -1 and ctypes.get_errno() == errno.EPERM, ctypes.get_errno()
    buf = (ctypes.c_byte * 88)()
    assert libc.syscall(ctypes.c_long(nr_clone3), ctypes.byref(buf), ctypes.c_size_t(len(buf))) == -1 and ctypes.get_errno() == errno.ENOSYS, ctypes.get_errno()
    # Normal threads must still work (clone3 -> ENOSYS falls back to clone).
    ran = []
    t = threading.Thread(target=lambda: ran.append("ok"))
    t.start()
    t.join()
    assert ran == ["ok"], ran
for proto, kind in (("tcp",socket.SOCK_STREAM), ("udp",socket.SOCK_DGRAM)):
    try:
        with socket.socket(socket.AF_INET,kind) as sock:
            sock.settimeout(1)
            sock.connect(("127.0.0.1",fixture[proto]))
            if proto=="tcp":
                raise AssertionError("connected to host")
            sock.send(b"private")
    except OSError:
        pass
role="child" if len(sys.argv)>1 else "parent"
scratch=Path(os.environ["TMPDIR"])
assert Path(tempfile.gettempdir())==scratch
(scratch/role).write_text("scratch")
Path(role).write_text("output")
if role=="parent":
    subprocess.run([sys.executable,"-I","-B",__file__,"child"],check=True)
print(role)
`
	if _, err := parent.saveTool("offline.py", "offline test", "python offline.py", nil, script); err != nil {
		t.Fatal(err)
	}
	v, err := vault.New(root)
	if err != nil {
		t.Fatal(err)
	}
	closeTurn, err := follow.PinTools(v)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTurn()
	if err := os.WriteFile(filepath.Join(follow.WorkspaceDir(), "fixture.json"), args, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := `python3 -I -B "$QWORK_TOOLS_DIR/offline.py"`
	if runtime.GOOS == "windows" {
		cmd = `python -I -B "%QWORK_TOOLS_DIR%\offline.py"`
	}
	out, err := follow.shell(t.Context(), cmd)
	if err != nil || !strings.Contains(out, "child") || !strings.Contains(out, "parent") {
		t.Fatalf("offline script: %q %v", out, err)
	}
	for _, role := range []string{"parent", "child"} {
		for dir, want := range map[string]string{follow.WorkspaceDir(): "output", follow.TmpDir(): "scratch"} {
			if data, err := os.ReadFile(filepath.Join(dir, role)); err != nil || string(data) != want {
				t.Fatal("missing output", role, err)
			}
		}
	}
	tcp.(*net.TCPListener).SetDeadline(time.Now().Add(100 * time.Millisecond))
	if conn, err := tcp.Accept(); !errors.Is(err, os.ErrDeadlineExceeded) {
		if err == nil {
			conn.Close()
		}
		t.Fatal("unexpected host TCP delivery", err)
	}
	udp.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	if _, _, err := udp.ReadFrom(make([]byte, 16)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("unexpected host UDP delivery", err)
	}
}

func TestShellPortableBin(t *testing.T) {
	base, root := newTestRegistry(t)
	base.binDir = filepath.Join(root, "installation with spaces", "bin")
	base.runtimeDir = filepath.Join(base.binDir, "python-dist")
	if err := base.CheckPrivatePaths(config.Config{Path: filepath.Join(base.binDir, "secret.toml")}); err == nil {
		t.Fatal("allowed private configuration under bin")
	}
	pkg := filepath.Join(base.binDir, "demo", "bin")
	if err := os.MkdirAll(pkg, 0755); err != nil {
		t.Fatal(err)
	}
	name, script := "portable-probe", "#!/bin/sh\necho found\n"
	cmd := `cat ../qwork/bin/sample.txt && cat "$QWORK_BIN_DIR/sample.txt" && portable-probe`
	write := `echo changed > ../qwork/bin/sample.txt`
	if runtime.GOOS == "windows" {
		name, script = "portable-probe.cmd", "@echo found\r\n"
		cmd = `type ..\qwork\bin\sample.txt && type "%QWORK_BIN_DIR%\sample.txt" && portable-probe`
		write = `echo changed > ..\qwork\bin\sample.txt`
	}
	if err := os.WriteFile(filepath.Join(pkg, name), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(base.binDir, "sample.txt")
	if err := os.WriteFile(file, []byte("shared\n"), 0644); err != nil {
		t.Fatal(err)
	}
	main, err := base.ForSession("main")
	if err != nil {
		t.Fatal(err)
	}
	branch, err := base.Branch(filepath.Join(root, ".qwork", "branches", "main"), "follow")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []*Registry{main, branch} {
		out, err := r.shell(t.Context(), cmd)
		if err != nil || strings.Join(strings.Fields(out), " ") != "shared shared found" {
			t.Fatalf("portable bin: %q %v", out, err)
		}
		if _, err := r.shell(t.Context(), write); err == nil {
			t.Fatal("portable bin writable")
		}
		if got, err := os.ReadFile(file); err != nil || string(got) != "shared\n" {
			t.Fatalf("host file changed: %q %v", got, err)
		}
	}
}
