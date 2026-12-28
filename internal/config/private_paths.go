package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// CheckPrivatePaths keeps a custom config or key file from becoming agent
// input, including via a relative path or a symlink into an exposed directory.
// Do not include credential paths or expanded environment values in errors.
func (c Config) CheckPrivatePaths(dirs ...string) error {
	paths := []string{c.Path}
	for _, p := range append([]Provider{c.Provider}, c.Providers...) {
		paths = append(paths, p.APIKeyPath)
	}
	for _, p := range c.ImageGen.Providers {
		paths = append(paths, p.APIKeyPath)
	}
	const message = "keep the configuration and API key files outside workspace, tmp, tools, follow-up directories and the portable bin directory"
	for i, path := range paths {
		if strings.TrimSpace(path) == "" {
			continue
		}
		var err error
		if i != 0 {
			path, err = expandAPIKeyPath(path, filepath.Dir(c.Path))
			if err != nil {
				return errors.New(message)
			}
		}
		path, err = filepath.Abs(path)
		if err != nil {
			return errors.New(message)
		}
		resolved, err := resolvePrivatePath(path)
		if err != nil {
			return errors.New(message)
		}
		for _, dir := range dirs {
			if dir == "" {
				continue
			}
			base, err := resolvePrivatePath(dir)
			if err != nil {
				return errors.New(message)
			}
			if withinDirectory(dir, path) || withinDirectory(base, resolved) {
				return errors.New(message)
			}
		}
	}
	return nil
}

func withinDirectory(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}

// Resolve the existing prefix even for a file that has yet to be written.
// On Windows this also normalizes short directory names (e.g. RUNNER~1).
func resolvePrivatePath(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	var suffix string
	for {
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			return filepath.Join(resolved, suffix), nil
		}
		parent := filepath.Dir(path)
		if !os.IsNotExist(err) || parent == path {
			return "", err
		}
		suffix = filepath.Join(filepath.Base(path), suffix)
		path = parent
	}
}
