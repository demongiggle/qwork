//go:build !windows

package testutil

import (
	"os"
	"testing"
)

func MakeKeyPublic(t testing.TB, path string) {
	t.Helper()
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
}
