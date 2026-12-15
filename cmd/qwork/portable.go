package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/DemonGiggle/qwork/internal/update"
)

func portableStartup() error {
	if os.Getenv("QWORK_PORTABLE") != "1" {
		return nil
	}
	os.Unsetenv("QWORK_PORTABLE")
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	bin, ok := update.PortableBin(exe)
	if !ok {
		return fmt.Errorf("unexpected portable executable location %s", exe)
	}
	for k, v := range map[string]string{
		"PYTHONNOUSERSITE":              "1",
		"PIP_DISABLE_PIP_VERSION_CHECK": "1",
		"PYTHONUTF8":                    "1",
		"PYTHONIOENCODING":              "utf-8",
	} {
		if err := os.Setenv(k, v); err != nil {
			return err
		}
	}
	dist := filepath.Join(bin, "python-dist")
	python := filepath.Join("bin", "python3")
	paths := []string{filepath.Join(dist, "bin"), bin}
	legacy := []string{"python", "python3"}
	if runtime.GOOS == "windows" {
		python = "python.exe"
		paths = []string{bin, dist, filepath.Join(dist, "Scripts")}
		legacy = []string{"python.exe"}
	}
	ready := executable(filepath.Join(dist, python))
	for _, name := range legacy {
		ready = ready || executable(filepath.Join(bin, name))
	}
	if !ready && os.Getenv("QWORK_NO_PYTHON") != "1" {
		if err := bootstrap(bin, dist, python); err != nil {
			return fmt.Errorf("portable Python: %w (preinstall Python in bin, set QWORK_PYTHON_URL or use QWORK_NO_PYTHON=1)", err)
		}
	}
	return os.Setenv("PATH", strings.Join(append(paths, os.Getenv("PATH")), string(os.PathListSeparator)))
}

func executable(path string) bool {
	f, err := os.Stat(path)
	return err == nil && f.Mode().IsRegular() && (runtime.GOOS == "windows" || f.Mode()&0111 != 0)
}

func pythonURL(ver, release string) (string, error) {
	if url := os.Getenv("QWORK_PYTHON_URL"); url != "" {
		return url, nil
	}
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	platform := map[string]string{"darwin": "apple-darwin", "windows": "pc-windows-msvc", "linux": "unknown-linux-gnu"}[runtime.GOOS]
	if arch == "" || platform == "" {
		return "", fmt.Errorf("unsupported platform %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	if runtime.GOOS == "linux" {
		out, _ := exec.Command("ldd", "--version").CombinedOutput()
		if _, err := os.Stat("/etc/alpine-release"); err == nil || strings.Contains(strings.ToLower(string(out)), "musl") {
			platform = "unknown-linux-musl"
		}
	}
	return fmt.Sprintf("https://github.com/astral-sh/python-build-standalone/releases/download/%s/cpython-%s+%s-%s-%s-install_only.tar.gz", release, ver, release, arch, platform), nil
}

func bootstrap(bin, dist, python string) error {
	if _, err := os.Lstat(dist); err == nil {
		return fmt.Errorf("incomplete installation at %s, inspect it before retrying", dist)
	} else if !os.IsNotExist(err) {
		return err
	}
	ver, release := os.Getenv("QWORK_PYTHON_VERSION"), os.Getenv("QWORK_PYTHON_RELEASE")
	if ver == "" {
		ver = "3.12.16"
	}
	if release == "" {
		release = "20261208"
	}
	url, err := pythonURL(ver, release)
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "[qwork] Downloading portable Python into", dist)
	temp, err := os.MkdirTemp(bin, ".python-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	archive := filepath.Join(temp, "python.tar.gz")
	client := http.Client{Timeout: 10 * time.Minute}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("download: %s", resp.Status)
	}
	file, err := os.Create(archive)
	if err != nil {
		return err
	}
	_, err = io.Copy(file, resp.Body)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	stage := filepath.Join(temp, "dist")
	if err := os.Mkdir(stage, 0755); err != nil {
		return err
	}
	cmd := exec.Command("tar", "-xzf", archive, "-C", stage, "--strip-components=1")
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("extract using tar: %w", err)
	}
	exe := filepath.Join(stage, python)
	if !executable(exe) {
		return fmt.Errorf("missing executable %s", python)
	}
	if out, err := exec.Command(exe, "-m", "pip", "--version").CombinedOutput(); err != nil {
		return fmt.Errorf("pip check: %w %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(stage, ".qwork-python-version"), []byte(ver+"+"+release+"\n"), 0644); err != nil {
		return err
	}
	return os.Rename(stage, dist)
}
