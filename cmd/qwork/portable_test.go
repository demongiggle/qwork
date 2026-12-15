package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPythonBootstrap(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("uses a shell fixture")
	}
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	dist := filepath.Join(bin, "python-dist")
	for _, dir := range []string{bin, filepath.Join(root, "python", "bin")} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	script := []byte("#!/bin/sh\n[ \"$*\" = '-m pip --version' ]\n")
	if err := os.WriteFile(filepath.Join(root, "python", "bin", "python3"), script, 0755); err != nil {
		t.Fatal(err)
	}
	archive, err := exec.Command("tar", "-czf", "-", "-C", root, "python").Output()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/broken" {
			w.Write(archive[:10])
			return
		}
		w.Write(archive)
	}))
	defer srv.Close()
	t.Setenv("QWORK_PYTHON_URL", srv.URL+"/broken")
	if err := bootstrap(bin, dist, "bin/python3"); err == nil {
		t.Fatal("accepted truncated archive")
	}
	if entries, err := os.ReadDir(bin); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
	t.Setenv("QWORK_PYTHON_URL", srv.URL)
	if err := bootstrap(bin, dist, "bin/python3"); err != nil {
		t.Fatal(err)
	}
	if !executable(filepath.Join(dist, "bin", "python3")) {
		t.Fatal("missing Python")
	}
	if err := bootstrap(bin, dist, "bin/python3"); err == nil {
		t.Fatal("overwrote an existing installation")
	}
}
