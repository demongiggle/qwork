// Package testutil provides fixtures shared by qwork tests.
package testutil

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/DemonGiggle/qwork/internal/credentialfile"
)

// WriteKey creates a private fixture even on Windows, where os.WriteFile's
// mode argument cannot restrict inherited permissions.
func WriteKey(t testing.TB, path, contents string) {
	t.Helper()
	f, err := credentialfile.CreateTemp(filepath.Dir(path), "key-")
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := f.WriteString(contents)
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if writeErr != nil {
		t.Fatal(writeErr)
	}
	if err := os.Rename(f.Name(), path); err != nil {
		t.Fatal(err)
	}
}
