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
	const message = "keep the configuration and API key files outside workspace, tmp, tools, follow-up directories and python-dist"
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
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil && !os.IsNotExist(err) {
			return errors.New(message)
		}
		for _, dir := range dirs {
			if dir == "" {
				continue
			}
			base, err := filepath.EvalSymlinks(dir)
			if os.IsNotExist(err) {
				base = dir
			} else if err != nil {
				return errors.New(message)
			}
			for _, target := range []string{path, resolved} {
				if rel, err := filepath.Rel(base, target); err == nil && filepath.IsLocal(rel) {
					return errors.New(message)
				}
			}
		}
	}
	return nil
}
