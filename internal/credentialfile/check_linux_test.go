package credentialfile

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestLinuxCredentialMetadata(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "key")
	if err := os.WriteFile(path, []byte("dummy"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []os.FileMode{0400, 0600, 0640, 0644, 0700} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		data, err := ReadFile(path, 5)
		if mode == 0400 || mode == 0600 {
			if err != nil || string(data) != "dummy" {
				t.Fatalf("mode %04o: %v", mode, err)
			}
		} else if err == nil || data != nil {
			t.Fatalf("accepted mode %04o", mode)
		}
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if data, err := ReadFile(path, 4); err == nil || data != nil {
		t.Fatal("read oversized credential")
	}
	// Simulate a different owner without changing filesystem ownership.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	info.Sys().(*syscall.Stat_t).Uid++
	if err := Check(info, 5); err == nil || !strings.Contains(err.Error(), "owned") {
		t.Fatal("accepted another user's credential")
	}
}
