//go:build !windows

package previewenv

// Distribution launchers use system utilities. Desktop, proxy, loader and
// XDG overrides are deliberately absent. XDG defaults resolve under HOME.
func platformEnv(_ string) ([]string, error) {
	return []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}, nil
}
