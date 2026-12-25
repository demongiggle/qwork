package tools

import (
	"os"
	"path/filepath"

	"github.com/DemonGiggle/qwork/internal/vault"
)

// SyncTools excludes concurrent publishers across all qwork processes.
func SyncTools(v *vault.Store, dir string, fn func() error) (vault.Snapshot, error) {
	l, e := v.Lease("tools", true)
	if e != nil {
		return vault.Snapshot{}, e
	}
	defer l.Close()

	if e = v.RecoverTools(dir); e != nil {
		return vault.Snapshot{}, e
	}
	snap, e := v.Capture("tools", dir, "tools")
	if e != nil || fn == nil {
		return snap, e
	}
	if e = fn(); e != nil {
		return snap, e
	}
	return v.Capture("tools", dir, "tools")
}

// PinTools isolates both catalog reads and shell execution for this turn.
// Publish from a separate staging copy of the latest shared collection.
func (r *Registry) PinTools(v *vault.Store) (func(), error) {
	shared := r.ToolsDir()
	snap, e := SyncTools(v, shared, nil)
	if e != nil {
		return nil, e
	}
	// A tools snapshot must not also be reachable through writable scratch.
	dir, e := os.MkdirTemp(filepath.Dir(r.TmpDir()), ".tools-")
	if e != nil {
		return nil, e
	}
	turn := &shellTurn{}
	r.shellTurn = turn
	cleanup := func() { turn.close(); os.RemoveAll(dir) }
	c, e := v.Read()
	if e == nil {
		e = v.Materialize(c, snap.ID, dir)
	}
	if e != nil {
		cleanup()
		return nil, e
	}
	info, e := os.Lstat(dir)
	if e != nil {
		cleanup()
		return nil, e
	}
	r.tools = toolDirectory{path: dir, info: info}
	r.publish = func(update func(*Registry) (string, error)) (string, error) {
		var result string
		e := r.publishTools(v, shared, func(target *Registry, _ vault.Catalog) error {
			var err error
			result, err = update(target)
			return err
		})
		return result, e
	}
	return cleanup, nil
}

// Stage changes against the latest shared files under the publisher lease.
func (r *Registry) publishTools(v *vault.Store, shared string, update func(*Registry, vault.Catalog) error) error {
	_, e := SyncTools(v, shared, func() error {
		stage, e := os.MkdirTemp(r.TmpDir(), "publish-")
		if e != nil {
			return e
		}
		defer os.RemoveAll(stage)
		c, e := v.Read()
		if e != nil {
			return e
		}
		if e = v.Materialize(c, c.Heads["tools"], stage); e != nil {
			return e
		}
		info, e := os.Lstat(stage)
		if e != nil {
			return e
		}
		target := &Registry{tools: toolDirectory{path: stage, info: info}, fileMu: r.fileMu}
		e = update(target, c)
		if e != nil {
			return e
		}
		if _, e = v.Capture("tools", stage, "publish"); e != nil {
			return e
		}
		return v.RecoverTools(shared)
	})
	return e
}
