package main

import (
	"context"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Run main in a fresh process because it may exit before opening any data.
func TestMainHelper(t *testing.T) {
	if os.Getenv("QWORK_TEST_MAIN") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			os.Args = append([]string{"qwork"}, os.Args[i+1:]...)
			flag.CommandLine = flag.NewFlagSet("qwork", flag.ExitOnError)
			main()
			os.Exit(0)
		}
	}
	t.Fatal("missing child arguments")
}

func TestWorkspaceSchemaAtStartup(t *testing.T) {
	launch := t.TempDir()
	root := filepath.Join(launch, "explicit root")
	run := func(args ...string) (string, error) {
		t.Helper()
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, append([]string{"-test.run=^TestMainHelper$", "--", "-root", root}, args...)...)
		cmd.Dir = launch
		cmd.Env = append(os.Environ(), "QWORK_TEST_MAIN=1", "QWORK_NO_BROWSER=1")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if output, err := run("--version"); err != nil || !strings.Contains(output, "qwork ") {
		t.Fatalf("version: %v\n%s", err, output)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("version command must not open or create a workspace: %v", err)
	}
	if output, err := run("-provider", "echo", "hello"); err != nil || !strings.Contains(output, "echo: hello") {
		t.Fatalf("echo: %v\n%s", err, output)
	}
	state := filepath.Join(root, ".qwork", "workspace.json")
	b, err := os.ReadFile(state)
	if err != nil || string(b) != "{\"schema_version\":1}\n" {
		t.Fatalf("schema = %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(launch, ".qwork")); !os.IsNotExist(err) {
		t.Fatalf("explicit root must not stamp launch directory: %v", err)
	}
	if err := os.WriteFile(state, []byte("{\"schema_version\":99}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"-provider", "echo", "hello"}, {"-listen", "127.0.0.1:0", "serve"}} {
		output, err := run(args...)
		if err == nil || !strings.Contains(output, "schema v99 is newer") {
			t.Fatalf("%v: %v\n%s", args, err, output)
		}
	}
}

func TestMigrateKeysCLI(t *testing.T) {
	dir := t.TempDir()
	const config = "[provider]\nname = 'openai'\napi_key = 'synthetic-cli-secret'\n"
	if err := os.WriteFile(filepath.Join(dir, "custom.toml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, error) {
		t.Helper()
		cmd := exec.Command(exe, append([]string{"-test.run=^TestMainHelper$", "--"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "QWORK_TEST_MAIN=1", "QWORK_NO_BROWSER=1")
		out, err := cmd.CombinedOutput()
		if strings.Contains(string(out), "synthetic-cli-secret") {
			t.Fatal("CLI output exposed a key")
		}
		return string(out), err
	}
	args := []string{"-config", "custom.toml", "-provider", "echo", "hello"}
	if out, err := run(args...); err == nil || !strings.Contains(out, "migrate-keys") {
		t.Fatal("legacy config should require migration")
	}
	if out, err := run("migrate-keys", "custom.toml"); err != nil || !strings.Contains(out, "Created 1") {
		t.Fatalf("migration failed: %v, %s", err, out)
	}
	if out, err := run(args...); err != nil || !strings.Contains(out, "echo: hello") {
		t.Fatalf("startup after migration: %v, %s", err, out)
	}
}
