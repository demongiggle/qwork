package vault

import (
	"os"
	"path/filepath"
	"sort"
)

// StageTool copies a saved script into a private publication directory.
func (v *Store) StageTool(dir string, rev Revision) error {
	if rev.Scope != "tools" {
		return ErrConflict
	}
	return v.copyFile(dir, rev.Path, rev)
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
		return nil
	})
	return e
}
