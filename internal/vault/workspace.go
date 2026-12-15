package vault

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var ErrConflict = errors.New("destination changed; refresh before replacing")

func (v *Store) copyFile(dir, path string, r Revision) error {
	if !Valid(path) {
		return errors.New("invalid path")
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		return e
	}
	defer root.Close()
	rel := filepath.FromSlash(path)
	parent := filepath.Dir(rel)
	if e = root.MkdirAll(parent, 0700); e != nil {
		return e
	}
	f, e := v.Open(r)
	if e != nil {
		return e
	}
	defer f.Close()
	tmp := filepath.Join(parent, ".restore-"+id())
	mode := os.FileMode(0600)
	if r.Executable {
		mode = 0700
	}
	dst, e := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if e != nil {
		return e
	}
	defer root.Remove(tmp)
	h := sha256.New()
	_, e = io.Copy(io.MultiWriter(dst, h), f)
	if e == nil && hex.EncodeToString(h.Sum(nil)) != r.Hash {
		e = errors.New("vault object checksum mismatch")
	}
	if e == nil {
		e = dst.Sync()
	}
	if ce := dst.Close(); e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	if e = root.Rename(tmp, rel); e != nil {
		return e
	}
	return flushDir(filepath.Join(dir, parent))
}

func (v *Store) Materialize(c Catalog, snapshot, dir string) error {
	s, ok := c.Snapshots[snapshot]
	if !ok {
		return os.ErrNotExist
	}
	for path, r := range s.Files {
		if e := v.copyFile(dir, path, c.Revisions[r]); e != nil {
			return e
		}
	}
	return nil
}

// Fork publishes a fully populated directory before advancing its head.
// A retry after a crash can adopt the already published copy.
func (v *Store) Fork(scope, snapshot, dir string) error {
	c, e := v.Read()
	if e != nil {
		return e
	}
	if c.Heads[scope] != "" {
		return nil
	}
	if _, ok := c.Snapshots[snapshot]; !ok {
		return os.ErrNotExist
	}
	if _, e = os.Stat(dir); os.IsNotExist(e) {
		parent := filepath.Dir(dir)
		if e = os.MkdirAll(parent, 0700); e != nil {
			return e
		}
		stage, e := os.MkdirTemp(parent, ".fork-")
		if e != nil {
			return e
		}
		defer os.RemoveAll(stage)
		if e = v.Materialize(c, snapshot, stage); e != nil {
			return e
		}
		if e = os.Rename(stage, dir); e != nil {
			return e
		}
		if e = flushDir(parent); e != nil {
			return e
		}
	} else if e != nil {
		return e
	}
	_, e = v.transact(func(c *Catalog) error {
		if c.Heads[scope] != "" {
			return ErrConflict
		}
		c.Heads[scope] = snapshot
		return nil
	})
	return e
}

func (v *Store) Restore(scope, dir, revision, path, expected string) (Snapshot, error) {
	head, e := v.Capture(scope, dir, "scan")
	if e != nil {
		return Snapshot{}, e
	}
	c, e := v.Read()
	if e != nil {
		return Snapshot{}, e
	}
	r, ok := c.Revisions[revision]
	if !ok || r.Scope == "tools" {
		return Snapshot{}, os.ErrNotExist
	}
	if path == "" {
		path = r.Path
	}
	if !Valid(path) || head.Files[path] != expected {
		return Snapshot{}, ErrConflict
	}
	for name := range head.Files {
		a, b := strings.Split(path, "/"), strings.Split(name, "/")
		for i := 0; i < min(len(a), len(b)); i++ {
			if !strings.EqualFold(a[i], b[i]) {
				break
			}
			if a[i] != b[i] {
				return Snapshot{}, ErrConflict
			}
		}
	}
	if e = v.copyFile(dir, path, r); e != nil {
		return Snapshot{}, e
	}
	return v.capture(scope, dir, "restore", r)
}

func (v *Store) Delete(artifact string) error {
	return v.deleteHistory(artifact, "")
}

func (v *Store) DeleteArtifact(artifact, expected string) error {
	if expected == "" {
		return ErrConflict
	}
	return v.deleteHistory(artifact, expected)
}

func (v *Store) deleteHistory(artifact, expected string) error {
	hashes := map[string]bool{}
	_, e := v.transact(func(c *Catalog) error {
		if a, ok := c.Artifacts[artifact]; ok {
			if expected != a.Token {
				return ErrConflict
			}
			delete(c.Artifacts, artifact)
		} else if expected != "" {
			return os.ErrNotExist
		}
		removed := map[string]bool{}
		for k, r := range c.Revisions {
			if r.Artifact == artifact && r.Scope != "tools" {
				removed[k] = true
				hashes[r.Hash] = true
				delete(c.Revisions, k)
			}
		}
		if len(removed) == 0 {
			return os.ErrNotExist
		}
		for _, s := range c.Snapshots {
			for p, k := range s.Files {
				if removed[k] {
					delete(s.Files, p)
				}
			}
		}
		return nil
	})
	if e != nil {
		return e
	}
	// Recheck references under the writer lock, including concurrent captures.
	_, e = v.transact(func(c *Catalog) error {
		for _, r := range c.Revisions {
			delete(hashes, r.Hash)
		}
		for h := range hashes {
			if len(h) != 64 || strings.ContainsAny(h, "/\\") {
				return fmt.Errorf("bad hash")
			}
			if err := os.Remove(v.object(h)); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		return nil
	})
	return e
}
