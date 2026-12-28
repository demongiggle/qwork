//go:build windows || linux

package tools

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

// Windows uses disposable trees to avoid granting a package SID access to
// existing host directories. Keep the reconciler portable for regression tests.
// Each path maps to its digest, or the empty string for a directory.
type shellTree map[string]string

func walkShellTree(ctx context.Context, root *os.Root, visit func(string, bool) error) error {
	return fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !safeStageEntry(info) {
			return fmt.Errorf("unsupported link or special file %q", path)
		}
		if path == "." {
			return nil
		}
		name, err := filepath.Localize(path)
		if err != nil {
			return err
		}
		return visit(name, info.IsDir())
	})
}

func scanShellTree(ctx context.Context, root, copyTo *os.Root) (shellTree, error) {
	tree := shellTree{}
	err := walkShellTree(ctx, root, func(name string, dir bool) error {
		if dir {
			tree[name] = ""
			if copyTo != nil {
				return copyTo.Mkdir(name, 0700)
			}
			return nil
		}
		file, err := root.Open(name)
		if err != nil {
			return err
		}
		defer file.Close()
		if err := checkStageFile(file); err != nil {
			return err
		}
		h := sha256.New()
		if copyTo != nil {
			dst, err := copyTo.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return err
			}
			_, err = io.Copy(io.MultiWriter(dst, h), file)
			if err = errors.Join(err, dst.Close()); err != nil {
				return err
			}
		} else if _, err = io.Copy(h, file); err != nil {
			return err
		}
		tree[name] = string(h.Sum(nil))
		return nil
	})
	return tree, err
}

// Reject concurrent edits before publishing. Remove individual missing entries
// child-first, and install changed files by same-directory rename. Never follow
// a link back to host data or recursively delete an unobserved file.
func (before shellTree) publish(ctx context.Context, host, stage *os.Root) error {
	after, err := scanShellTree(ctx, stage, nil)
	if err != nil {
		return err
	}
	if maps.Equal(before, after) {
		return nil
	}
	current, err := scanShellTree(ctx, host, nil)
	if err != nil {
		return err
	}
	if !maps.Equal(current, before) {
		return errors.New("workspace changed while shell was running")
	}
	paths := slices.Sorted(maps.Keys(before))
	for _, name := range slices.Backward(paths) {
		if next, ok := after[name]; !ok || (next == "") != (before[name] == "") {
			if err := host.Remove(name); err != nil {
				return err
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(after)) {
		if old, ok := before[name]; ok && old == after[name] {
			continue
		}
		if after[name] == "" {
			if err := host.Mkdir(name, 0700); err != nil {
				return err
			}
		} else if err := publishShellFile(host, stage, name, after[name]); err != nil {
			return err
		}
	}
	return nil
}

func publishShellFile(host, stage *os.Root, name, digest string) error {
	src, err := stage.Open(name)
	if err != nil {
		return err
	}
	defer src.Close()
	if err := checkStageFile(src); err != nil {
		return err
	}
	temp := filepath.Join(filepath.Dir(name), ".qwork-"+rand.Text()+".tmp")
	dst, err := host.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer host.Remove(temp)
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(dst, h), src)
	if err = errors.Join(err, dst.Close()); err != nil {
		return err
	}
	if string(h.Sum(nil)) != digest {
		return errors.New("staged shell output changed")
	}
	return host.Rename(temp, name)
}

// A separate, validated copy keeps the shared installation unchanged on
// failure. Both renames stay on the runtime's filesystem.
func publishPackages(ctx context.Context, dist, source string) error {
	root, err := os.OpenRoot(dist)
	if err != nil {
		return err
	}
	defer root.Close()
	stage := ".install-" + rand.Text()
	if err = root.Mkdir(stage, 0700); err != nil {
		return err
	}
	defer root.RemoveAll(stage)
	from, err := os.OpenRoot(source)
	if err != nil {
		return err
	}
	defer from.Close()
	to, err := root.OpenRoot(stage)
	if err != nil {
		return err
	}
	_, err = scanShellTree(ctx, from, to)
	to.Close()
	if err != nil {
		return err
	}
	const name = "qwork-packages"
	backup := ".previous-" + rand.Text()
	exists := true
	if err = root.Rename(name, backup); os.IsNotExist(err) {
		exists = false
	} else if err != nil {
		return err
	}
	if err = root.Rename(stage, name); err != nil {
		if exists {
			return errors.Join(err, root.Rename(backup, name))
		}
		return err
	}
	if exists {
		root.RemoveAll(backup)
	}
	return nil
}
