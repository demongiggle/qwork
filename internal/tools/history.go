package tools

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/DemonGiggle/qwork/internal/vault"
)

type ToolVersion struct {
	Snapshot string
	Created  time.Time
	Revision vault.Revision
	Metadata SavedTool
}

type ToolHistory struct {
	Current  int // One-based, or zero for a removed script.
	Versions []ToolVersion
}

func toolPath(path string) bool {
	return vault.Valid(path) && !strings.Contains(path, "/") && !shouldSkipToolEntry(path)
}

func readToolMetadata(v *vault.Store, c vault.Catalog, key string) (map[string]SavedTool, error) {
	if key == "" {
		return nil, nil
	}
	f, err := v.Open(c.Revisions[key])
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	var m savedToolManifest
	// Match ListSavedTools for old checkpoints with malformed metadata.
	// One broken manifest must not make the entire history inaccessible.
	if json.Unmarshal(data, &m) != nil {
		return nil, nil
	}
	entries := make(map[string]SavedTool, len(m.Tools))
	for _, entry := range m.Tools {
		entries[entry.File] = entry
	}
	return entries, nil
}

// Derive versions from existing checkpoints, including those made before
// per-tool history. Changes to other scripts never bump this tool's version.
func ToolHistories(v *vault.Store, c vault.Catalog) (map[string]*ToolHistory, error) {
	var snapshots []vault.Snapshot
	for _, snap := range c.Snapshots {
		if snap.Scope == "tools" {
			snapshots = append(snapshots, snap)
		}
	}
	slices.SortFunc(snapshots, func(a, b vault.Snapshot) int {
		if n := a.Created.Compare(b.Created); n != 0 {
			return n
		}
		return strings.Compare(a.ID, b.ID)
	})
	histories := map[string]*ToolHistory{}
	type signature struct {
		path, hash, metadata string
		executable           bool
	}
	numbers := map[signature]int{}
	var lastKey string
	var entries map[string]SavedTool
	for _, snap := range snapshots {
		if key := snap.Files[savedToolsManifest]; key != lastKey {
			var err error
			entries, err = readToolMetadata(v, c, key)
			if err != nil {
				return nil, err
			}
			lastKey = key
		}
		for path, id := range snap.Files {
			if !toolPath(path) {
				continue
			}
			h := histories[path]
			if h == nil {
				h = &ToolHistory{}
				histories[path] = h
			}
			rev := c.Revisions[id]
			meta := entries[path]
			meta.UpdatedAt = ""
			b, _ := json.Marshal(meta)
			key := signature{path, rev.Hash, string(b), rev.Executable}
			if numbers[key] == 0 {
				h.Versions = append(h.Versions, ToolVersion{snap.ID, snap.Created, rev, meta})
				numbers[key] = len(h.Versions)
			}
			if snap.ID == c.Heads["tools"] {
				h.Current = numbers[key]
			}
		}
	}
	return histories, nil
}

func (r *Registry) RestoreTool(v *vault.Store, path, snapshot, expected string) error {
	if !toolPath(path) {
		return vault.ErrInvalid
	}
	return r.publishTools(v, r.ToolsDir(), func(target *Registry, c vault.Catalog) error {
		if expected == "" || c.Heads["tools"] != expected {
			return vault.ErrConflict
		}
		snap := c.Snapshots[snapshot]
		rev := c.Revisions[snap.Files[path]]
		if snap.Scope != "tools" || rev.Path != path || rev.Scope != "tools" {
			return vault.ErrInvalid
		}
		for name := range c.Snapshots[expected].Files {
			if name != path && strings.EqualFold(name, path) {
				return vault.ErrConflict
			}
		}
		entries, err := readToolMetadata(v, c, snap.Files[savedToolsManifest])
		if err != nil {
			return err
		}
		if err = v.StageTool(target.ToolsDir(), rev); err != nil {
			return err
		}
		root, err := target.openToolsRoot()
		if err != nil {
			return err
		}
		defer root.Close()
		m, ok := loadManifest(root)
		if !ok && c.Snapshots[expected].Files[savedToolsManifest] != "" {
			return errors.New("cannot update invalid tool manifest")
		}
		m.Tools = slices.DeleteFunc(m.Tools, func(t SavedTool) bool { return t.File == path })
		if entry, ok := entries[path]; ok {
			m.Tools = append(m.Tools, entry)
		}
		if len(m.Tools) > 0 {
			return writeManifest(root, m)
		}
		if err = root.Remove(savedToolsManifest); os.IsNotExist(err) {
			return nil
		}
		return err
	})
}
