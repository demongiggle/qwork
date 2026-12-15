package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// Exercise the real script with a disposable origin and a minimal Go module,
// excluding this test so the script's own go test cannot recurse.
func TestDryRun(t *testing.T) {
	if runtime.GOOS != "linux" || testing.Short() {
		t.Skip("Linux maintainer script")
	}
	dir := t.TempDir()
	origin := filepath.Join(t.TempDir(), "origin.git")
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.org", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.org")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return string(out)
	}
	for _, file := range []string{"go.mod", "cmd/release/main.go", "internal/version/version.go", "scripts/release.sh"} {
		data, err := os.ReadFile(filepath.Join("..", "..", file))
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0755); err != nil {
			t.Fatal(err)
		}
	}
	run("git", "init", "-b", "main")
	run("git", "add", ".")
	run("git", "commit", "-m", "fixture")
	run("git", "clone", "--bare", ".", origin)
	run("git", "remote", "add", "origin", origin)
	run("./scripts/release.sh", "v0.4.0-rc.1", "--dry-run")
	if run("git", "tag") != "" || run("git", "ls-remote", "--tags", "origin") != "" || run("git", "status", "--porcelain") != "" {
		t.Fatal("dry run modified repository")
	}
}
