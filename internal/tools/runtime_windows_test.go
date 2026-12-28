package tools

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShellSharedRuntime(t *testing.T) {
	base, _ := newTestRegistry(t)
	base.runtimeDir = filepath.Join(t.TempDir(), "shared runtime")
	if err := os.Mkdir(base.runtimeDir, 0700); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(base.runtimeDir, "probe.cmd")
	if err := os.WriteFile(probe, []byte("@echo %~f0\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, session := range []string{"first", "second"} {
		r, err := base.ForSession(session)
		if err != nil {
			t.Fatal(err)
		}
		r.shellTurn = &shellTurn{}
		t.Cleanup(r.shellTurn.close)
		out, err := r.shell(t.Context(), "probe.cmd")
		if err != nil || !strings.EqualFold(strings.TrimSpace(out), probe) {
			t.Fatalf("expected original runtime path %q, got %q: %v", probe, out, err)
		}
		if _, err := os.Stat(filepath.Join(r.shellTurn.dir, "runtime")); !os.IsNotExist(err) {
			t.Fatal("unexpected staged runtime", err)
		}
		if session == "first" {
			source := t.TempDir()
			if err := os.WriteFile(filepath.Join(source, "sample.txt"), []byte("installed"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := publishPackages(t.Context(), base.runtimeDir, source); err != nil {
				t.Fatal(err)
			}
		}
		out, err = r.shell(t.Context(), `type "%PYTHONPATH%\sample.txt"`)
		if err != nil || strings.TrimSpace(out) != "installed" {
			t.Fatalf("shared package missing: %q %v", out, err)
		}
		if _, err := r.shell(t.Context(), `echo forbidden > "%PYTHONPATH%\attempt.txt"`); err == nil {
			t.Fatal("writable shared packages")
		}
	}
}

func TestShellRejectsLinkedRuntime(t *testing.T) {
	r := shellRegistry(t)
	r.runtimeDir = t.TempDir()
	private := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(private, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(private, filepath.Join(r.runtimeDir, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.shell(t.Context(), "echo forbidden"); !errors.Is(err, errNoIsolation) {
		t.Fatal("accepted a hard-linked runtime", err)
	}
}
