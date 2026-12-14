package vault

import (
	"os"
	"path/filepath"
	"sort"
)

// SelectTools stages a complete collection so scripts and their manifest
// always roll back together. The caller holds the tools lease.
func (v *Store) SelectTools(dir, snapshot, expected string, activate bool) error {
	_, e := v.transact(func(c *Catalog) error {
		if c.Heads["tools"] != expected || c.Snapshots[snapshot].Scope != "tools" {
			return ErrConflict
		}
		c.Draft = snapshot
		if activate {
			c.PendingTools = snapshot
		}
		return nil
	})
	if e != nil || !activate {
		return e
	}
	return v.RecoverTools(dir)
}

func (v *Store) RecoverTools(dir string) error {
	c, e := v.Read()
	if e != nil || c.PendingTools == "" {
		return e
	}
	target := c.Snapshots[c.PendingTools]
	if target.Scope != "tools" {
		return ErrConflict
	}
	active := c.Snapshots[c.Heads["tools"]]
	for path, rev := range target.Files {
		if active.Files[path] != rev {
			if e = v.copyFile(dir, path, c.Revisions[rev]); e != nil {
				return e
			}
		}
	}
	var obsolete []string
	for path := range c.Snapshots[c.Heads["tools"]].Files {
		if target.Files[path] == "" {
			obsolete = append(obsolete, path)
		}
	}
	sort.Strings(obsolete)
	root, e := os.OpenRoot(dir)
	if e != nil {
		return e
	}
	defer root.Close()
	for _, path := range obsolete {
		if !Valid(path) {
			return ErrConflict
		}
		if e = root.Remove(filepath.FromSlash(path)); e != nil && !os.IsNotExist(e) {
			return e
		}
	}
	_, e = v.transact(func(c *Catalog) error {
		c.Heads["tools"] = target.ID
		c.PendingTools = ""
		c.Draft = ""
		return nil
	})
	return e
}
