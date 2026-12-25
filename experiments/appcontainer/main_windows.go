// Standalone Windows-only experiment. No QWork settings or agent input.
package main

import (
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/DemonGiggle/qwork/experiments/appcontainer/internal/check"
	"golang.org/x/sys/windows"
)

//go:embed probe.py
var probe []byte

func main() {
	dist := flag.String("python", "bin/python-dist", "trusted portable Python directory containing python.exe")
	classic := flag.Bool("classic", false, "compare standard AppContainer with the default LPAC")
	office := flag.Bool("office", false, "require NumPy, pandas, openpyxl and Matplotlib")
	direct := flag.Bool("direct", false, "launch isolated Python directly to diagnose shell compatibility")
	network := flag.Bool("network-comparison", false, "run fixed HTTPS, resolver and loopback controls on Windows")
	flag.Parse()
	if *network && (*classic || *direct || *office) {
		fmt.Fprintln(os.Stderr, "use -network-comparison separately from the office and LPAC tests")
		os.Exit(2)
	}
	if err := experiment(*dist, !*classic && !*network, *office, *direct, *network); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
	if *network {
		fmt.Println("Network measurements complete. Inspect outcomes individually, including timeouts.")
	} else {
		fmt.Println("PASS for selected checks only")
	}
}

func experiment(dist string, lpac, office, direct, network bool) (err error) {
	fmt.Printf("LPAC=%t office=%t direct=%t\n", lpac, office, direct)
	if !lpac && !network {
		fmt.Println("Classic control expects read access to ALL APPLICATION PACKAGES data, beyond the session allowlist.")
	}
	dist, err = filepath.EvalSymlinks(dist)
	if err != nil {
		return err
	}
	dist, err = filepath.Abs(dist)
	if err != nil {
		return err
	}
	if info, err := os.Stat(filepath.Join(dist, "python.exe")); err != nil || !info.Mode().IsRegular() {
		return errors.New("expected python.exe in -python directory")
	}
	root, err := os.MkdirTemp("", "qwork-test-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(root)) }()
	if rel, e := filepath.Rel(dist, root); e == nil && filepath.IsLocal(rel) {
		return errors.New("temporary directory must be outside the Python runtime")
	}
	name := "QWork.Test." + rand.Text()
	sid, cleanup, err := profile(name)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, cleanup()) }()
	if err := stage(root, dist, sid.String()); err != nil {
		return fmt.Errorf("stage: %w", err)
	}

	work := filepath.Join(root, "workspace")
	temp := filepath.Join(root, "tmp")
	win, err := windows.GetWindowsDirectory()
	if err != nil {
		return err
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	// Explicit, sorted allowlist. Do not inherit the caller's environment.
	env := []string{
		"APPDATA=" + temp,
		"COMSPEC=" + filepath.Join(system, "cmd.exe"),
		"HOME=" + temp,
		"LOCALAPPDATA=" + temp,
		"MPLCONFIGDIR=" + temp,
		"OPENBLAS_NUM_THREADS=1",
		"PATH=" + filepath.Join(root, "runtime") + ";" + system + ";" + win,
		"SystemRoot=" + win,
		"TEMP=" + temp,
		"TMP=" + temp,
		"TMPDIR=" + temp,
		"USERPROFILE=" + temp,
		"WINDIR=" + win,
	}
	if network {
		return compareNetwork(root, filepath.Join(system, "cmd.exe"), env, sid)
	}
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return err
	}
	defer listener.Close()
	if err := control(listener); err != nil {
		return err
	}
	fmt.Printf("Probe port %d\n", listener.Addr().(*net.TCPAddr).Port)
	mode := "basic"
	if office {
		mode = "office"
	}
	python := filepath.Join(root, "runtime", "python.exe")
	app := python
	args := fmt.Sprintf(`-I -B ..\tools\probe.py %d %s`, listener.Addr().(*net.TCPAddr).Port, mode)
	if !direct {
		app = filepath.Join(system, "cmd.exe")
		args = `/d /c (echo Runtime read: & type ..\runtime\marker.txt & echo. & echo Public read: & type ..\shared\public.txt & echo. & echo Nested cmd: & cmd.exe /d /c echo OK & echo Interpreter: & ..\runtime\python.exe -V & ..\runtime\python.exe ` + args + `) >probe.log 2>&1`
	}
	err = launch(work, app, args, env, sid, lpac, false)
	if log, readErr := os.ReadFile(filepath.Join(work, "probe.log")); readErr == nil && len(log) > 0 {
		fmt.Fprintf(os.Stderr, "Python diagnostics: %s\n", log)
	}
	if details, e := os.ReadFile(filepath.Join(work, "python.log")); e == nil && len(details) > 0 {
		fmt.Println(string(details))
	}
	if err != nil {
		return err
	}
	if err := control(listener); err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(work, "results.json"))
	if err != nil {
		return err
	}
	fmt.Println(string(data))
	var result check.Report
	if err := json.Unmarshal(data, &result); err != nil {
		return err
	}
	return result.Verify(sid.String(), lpac, office)
}

// Exercise both sides of the loopback connection from the host.
func control(l *net.TCPListener) error {
	deadline := time.Now().Add(3 * time.Second)
	if err := l.SetDeadline(deadline); err != nil {
		return err
	}
	c, err := net.DialTimeout("tcp4", l.Addr().String(), 3*time.Second)
	if err != nil {
		return fmt.Errorf("host loopback: %w", err)
	}
	defer c.Close()
	peer, err := l.Accept()
	if err != nil {
		return err
	}
	defer peer.Close()
	if peer.RemoteAddr().String() != c.LocalAddr().String() {
		return errors.New("unexpected loopback connection")
	}
	return nil
}

func stage(root, dist, sid string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	owner := user.User.Sid.String()
	if err := restrict(root, owner, "(A;;0x20;;;"+sid+")", false); err != nil {
		return err
	}
	read := "(A;OICI;0x1200a9;;;" + sid + ")"
	modify := "(A;OICI;0x1301bf;;;" + sid + ")"
	for dir, grant := range map[string]string{
		"workspace": modify, "tmp": modify, "runtime": read, "tools": read,
		"private": "", "other": "", "shared": "(A;OICI;0x1200a9;;;S-1-15-2-1)",
	} {
		path := filepath.Join(root, dir)
		if err := os.Mkdir(path, 0700); err != nil {
			return err
		}
		if err := restrict(path, owner, grant, grant == modify); err != nil {
			return fmt.Errorf("ACL %s: %w", dir, err)
		}
	}
	// Copy into empty directories so only the copy inherits the new ACL.
	source := os.DirFS(dist)
	if err := fs.WalkDir(source, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Sys().(*syscall.Win32FileAttributeData).FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return fmt.Errorf("unexpected runtime link %s", path)
		}
		return nil
	}); err != nil {
		return err
	}
	if err := os.CopyFS(filepath.Join(root, "runtime"), source); err != nil {
		return err
	}
	for _, file := range []string{"private/qwork.toml", "private/key.txt", "other/session.txt", "shared/public.txt", "runtime/marker.txt"} {
		path := filepath.Join(root, file)
		if err := os.WriteFile(path, []byte("synthetic fixture"), 0600); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(root, "tools", "probe.py"), probe, 0600)
}
