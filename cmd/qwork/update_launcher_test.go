package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Run the public launcher from a cwd other than the portable installation.
// The newer executable is staged by the update package; its HTTPS download
// and verification are covered separately in package update.
func TestPortableUpdateLauncher(t *testing.T) {
	if testing.Short() || (runtime.GOOS != "linux" && runtime.GOOS != "windows") {
		t.Skip("requires a Linux or Windows portable build")
	}
	root := t.TempDir()
	install := filepath.Join(root, "portable package")
	workspace := filepath.Join(root, "work")
	bin := filepath.Join(install, "bin")
	slots := filepath.Join(bin, ".qwork-update")
	for _, p := range []string{slots, workspace} {
		if err := os.MkdirAll(p, 0755); err != nil {
			t.Fatal(err)
		}
	}

	script, ext := "run.sh", ""
	if runtime.GOOS == "windows" {
		script, ext = "run.bat", ".exe"
	}
	data, err := os.ReadFile(filepath.Join("..", "..", script))
	if err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(install, script)
	if err := os.WriteFile(launcher, data, 0755); err != nil {
		t.Fatal(err)
	}

	build := func(tag, name string) {
		t.Helper()
		cmd := exec.Command("go", "build", "-ldflags", "-X main.version="+tag, "-o", name, ".")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", tag, err, b)
		}
	}
	run := func(extraEnv string, args ...string) (string, error) {
		var cmd *exec.Cmd
		if runtime.GOOS == "windows" {
			cmd = exec.Command("cmd.exe", append([]string{"/d", "/c", "call", launcher}, args...)...)
		} else {
			cmd = exec.Command(launcher, args...)
		}
		cmd.Dir = workspace
		cmd.Env = append(os.Environ(), extraEnv, "QWORK_PYTHON_URL=http://127.0.0.1:1/must-not-download")
		b, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(b)), err
	}
	build("v1.9.0", filepath.Join(bin, "qwork"+ext))
	output, err := run("QWORK_NO_PYTHON=1", "--version")
	if err != nil || output != "qwork v1.9.0" {
		t.Fatalf("original: %s (%v)", output, err)
	}

	build("v1.10.0-rc.2", filepath.Join(slots, "qwork-v1.10.0-rc.2"+ext))
	output, err = run("QWORK_NO_PYTHON=1", "--version")
	if err != nil || output != "qwork v1.10.0-rc.2" {
		t.Fatalf("candidate: %s (%v)", output, err)
	}

	// The original updater only put an executable in the slot. Its first
	// launch must also restore the other platform's missing launcher.
	for _, name := range []string{"run.sh", "run.bat"} {
		want, err := os.ReadFile(filepath.Join("..", "..", name))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(install, name))
		if err != nil || string(got) != string(want) {
			t.Fatalf("launcher %s mismatch: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(workspace, name)); !os.IsNotExist(err) {
			t.Fatalf("launcher written to working directory: %s", name)
		}
	}

	build("v1.10.0", filepath.Join(slots, "qwork-v1.10.0"+ext))
	if err := os.WriteFile(filepath.Join(slots, ".download-incomplete"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	output, err = run("QWORK_NO_PYTHON=1", "--version")
	if err != nil || output != "qwork v1.10.0" {
		t.Fatalf("updated: %s (%v)", output, err)
	}

	// Reserved argument exits with a usage error without attempting Python or config.
	output, err = run("QWORK_NO_PYTHON=0", "update", "unexpected")
	e, ok := err.(*exec.ExitError)
	if !ok || e.ExitCode() != 2 || output != "usage: qwork update" {
		t.Fatalf("update entry: %s (%v)", output, err)
	}
	for _, dir := range []string{filepath.Join(bin, "python-dist"), filepath.Join(workspace, ".qwork")} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("unexpected side effects in %s: %v", dir, err)
		}
	}
}
