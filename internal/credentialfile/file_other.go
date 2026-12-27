//go:build !unix && !windows

package credentialfile

import "os"

// Preserve the portable file operations where Unix open flags are unavailable.
func openForRead(path string) (*os.File, error) { return os.Open(path) }
func CheckReplacement(path string) error        { return nil }
func CreateTemp(dir, prefix string) (*os.File, error) {
	return os.CreateTemp(dir, prefix+"*")
}
