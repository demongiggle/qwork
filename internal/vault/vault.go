// Package vault stores immutable file contents and atomic workspace checkpoints.
package vault

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

type Revision struct {
	ID, Artifact, Parent, Hash, Path, Scope string
	Created                                 time.Time
	Size                                    int64
	Executable                              bool
}
type Snapshot struct {
	ID, Scope, Kind, Parent string
	Created                 time.Time
	Files                   map[string]string
}
type Catalog struct {
	Artifacts    map[string]Artifact
	Version      int
	Revisions    map[string]Revision
	Snapshots    map[string]Snapshot
	Heads        map[string]string
	PendingTools string
}
type Store struct{ dir string }

func id() string { return rand.Text() }

func New(root string) (*Store, error) {
	v := &Store{filepath.Join(root, ".qwork", "vault")}
	for _, d := range []string{"objects", "artifacts", "snapshots", "tools", "transactions"} {
		if e := os.MkdirAll(filepath.Join(v.dir, d), 0700); e != nil {
			return nil, e
		}
	}
	_, e := v.Read()
	return v, e
}

// Closing the returned descriptor releases the process-independent lease.
func (v *Store) Lease(key string, wait bool, shared ...bool) (*os.File, error) {
	path := filepath.Join(v.dir, "transactions", fmt.Sprintf("%x.lock", sha256.Sum256([]byte(key))))
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	if e = lock(f, wait, len(shared) > 0 && shared[0]); e != nil {
		f.Close()
		return nil, e
	}
	return f, nil
}

var unchanged = errors.New("no catalog changes")

func decodeCatalog(b []byte, c *Catalog) bool {
	if json.Unmarshal(b, c) != nil || c.Revisions == nil || c.Snapshots == nil || c.Heads == nil {
		return false
	}
	// Legacy checkpoints stay in Files. Only explicitly saved items enter Vault.
	if c.Version == 1 {
		c.Artifacts = map[string]Artifact{}
		c.Version = 2
	}
	return c.Version == 2 && c.Artifacts != nil
}

func (v *Store) transact(change func(*Catalog) error) (Catalog, error) {
	var c Catalog
	l, e := v.Lease("catalog", true)
	if e != nil {
		return c, e
	}
	defer l.Close()
	journal := filepath.Join(v.dir, "transactions", "pending.json")
	path := filepath.Join(v.dir, "artifacts", "catalog.json")
	if pending, err := os.ReadFile(journal); err == nil {
		if !decodeCatalog(pending, &c) {
			return c, errors.New("invalid vault journal")
		}
		c = Catalog{}
		if e = replace(journal, path); e != nil {
			return c, e
		}
		if e = flushDir(filepath.Dir(path)); e != nil {
			return c, e
		}
	} else if !os.IsNotExist(err) {
		return c, err
	}
	b, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		c = Catalog{Version: 2, Artifacts: map[string]Artifact{}, Revisions: map[string]Revision{}, Snapshots: map[string]Snapshot{}, Heads: map[string]string{}}
	} else if e != nil {
		return c, e
	} else if !decodeCatalog(b, &c) {
		return c, errors.New("invalid vault catalog")
	}
	if change == nil {
		return c, nil
	}
	if e = change(&c); e != nil {
		if e == unchanged {
			return c, nil
		}
		return c, e
	}
	b, e = json.Marshal(c)
	if e != nil {
		return c, e
	}
	if e = atomicWrite(journal, bytes.NewReader(b), 0600); e != nil {
		return c, e
	}
	if e = replace(journal, path); e != nil {
		return c, e
	}
	return c, flushDir(filepath.Dir(path))
}

func (v *Store) Read() (Catalog, error) { return v.transact(nil) }

func atomicWrite(path string, r io.Reader, mode os.FileMode) error {
	dir := filepath.Dir(path)
	f, e := os.CreateTemp(dir, ".qwork-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = io.Copy(f, r)
	if e == nil {
		e = f.Chmod(mode)
	}
	if e == nil {
		e = f.Sync()
	}
	if ce := f.Close(); e == nil {
		e = ce
	}
	if e == nil {
		e = replace(f.Name(), path)
	}
	if e == nil {
		e = flushDir(dir)
	}
	return e
}

func Valid(path string) bool {
	if !fs.ValidPath(path) || path == "." || !utf8.ValidString(path) || len(utf16.Encode([]rune(path))) > 30000 {
		return false
	}
	for _, p := range strings.Split(path, "/") {
		if strings.ContainsAny(p, "\\:*?\"<>|") || strings.TrimRight(p, ". ") != p || len(utf16.Encode([]rune(p))) > 255 {
			return false
		}
		for _, r := range p {
			if r < 32 {
				return false
			}
		}
		base, _, _ := strings.Cut(strings.ToUpper(p), ".")
		base = strings.TrimRight(base, " ")
		switch base {
		case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
			return false
		}
		if (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && utf8.RuneCountInString(base) == 4 && strings.ContainsAny(base[3:], "123456789¹²³") {
			return false
		}
	}
	return true
}

func (v *Store) object(hash string) string { return filepath.Join(v.dir, "objects", hash) }

func (v *Store) Open(r Revision) (*os.File, error) {
	if b, e := hex.DecodeString(r.Hash); e != nil || len(b) != 32 {
		return nil, os.ErrNotExist
	}
	return os.Open(v.object(r.Hash))
}

// Check the stored bytes even for unchanged files. A matching size or
// timestamp alone cannot establish that either copy is intact.
func (v *Store) verifyObject(hash string) (bool, error) {
	obj, err := v.Open(Revision{Hash: hash})
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer obj.Close()
	h := sha256.New()
	if _, err = io.Copy(h, obj); err != nil {
		return false, err
	}
	return hex.EncodeToString(h.Sum(nil)) == hash, nil
}

func (v *Store) ingest(f *os.File, size int64, old Revision) (string, int64, error) {
	// Large files usually survive many snapshots unchanged. Overlap verification
	// of the previous object with hashing the workspace file. Join before leaving
	// the catalog transaction, including when the source read fails.
	var valid bool
	var verifyErr error
	var wg sync.WaitGroup
	checking := size >= 1<<20 && old.Size == size && old.Hash != ""
	if checking {
		wg.Go(func() { valid, verifyErr = v.verifyObject(old.Hash) })
	}
	h := sha256.New()
	n, e := io.Copy(h, f)
	wg.Wait()
	if e != nil {
		return "", 0, e
	}
	digest := hex.EncodeToString(h.Sum(nil))
	if !checking || digest != old.Hash {
		valid, verifyErr = v.verifyObject(digest)
	}
	if verifyErr != nil {
		return "", 0, verifyErr
	}
	if valid {
		return digest, n, nil
	}
	dest := v.object(digest)
	if _, e = f.Seek(0, io.SeekStart); e != nil {
		return "", 0, e
	}
	tmp, e := os.CreateTemp(filepath.Join(v.dir, "objects"), ".incoming-")
	if e != nil {
		return "", 0, e
	}
	defer os.Remove(tmp.Name())
	h.Reset()
	_, e = io.Copy(io.MultiWriter(tmp, h), f)
	if e == nil && hex.EncodeToString(h.Sum(nil)) != digest {
		e = errors.New("source changed during capture")
	}
	if e == nil {
		e = tmp.Sync()
	}
	if ce := tmp.Close(); e == nil {
		e = ce
	}
	if e == nil {
		e = replace(tmp.Name(), dest)
	}
	if e == nil {
		e = flushDir(filepath.Dir(dest))
	}
	return digest, n, e
}

func (v *Store) Capture(scope, dir, kind string) (Snapshot, error) {
	return v.capture(scope, dir, kind, Revision{})
}

func (v *Store) capture(scope, dir, kind string, source Revision) (Snapshot, error) {
	var snap Snapshot
	_, e := v.transact(func(c *Catalog) error {
		info, e := os.Lstat(dir)
		if e != nil {
			return e
		}
		if !info.IsDir() {
			return errors.New("workspace root changed")
		}
		root, e := os.OpenRoot(dir)
		if e != nil {
			return e
		}
		defer root.Close()
		prev := c.Snapshots[c.Heads[scope]]
		snap = Snapshot{id(), scope, kind, prev.ID, time.Now().UTC(), map[string]string{}}
		seen := map[string]bool{}
		e = fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
			if err != nil || path == "." {
				return err
			}
			key := strings.ToUpper(path)
			if !Valid(path) || seen[key] {
				return fmt.Errorf("nonportable or conflicting path %q", path)
			}
			seen[key] = true
			if d.IsDir() {
				return nil
			}
			if !d.Type().IsRegular() {
				return fmt.Errorf("unsupported workspace entry %q", path)
			}
			f, e := root.Open(filepath.FromSlash(path))
			if e != nil {
				return e
			}
			defer f.Close()
			info, e := f.Stat()
			if e != nil {
				return e
			}
			old := c.Revisions[prev.Files[path]]
			hash, n, e := v.ingest(f, info.Size(), old)
			if e != nil {
				return e
			}
			after, e := f.Stat()
			if e != nil {
				return e
			}
			if n != info.Size() || after.Size() != n || !after.ModTime().Equal(info.ModTime()) {
				return fmt.Errorf("file changed during capture: %s", path)
			}
			exec := info.Mode()&0111 != 0
			if old.Hash == hash && old.Executable == exec {
				snap.Files[path] = old.ID
				return nil
			}
			if old.ID == "" && source.Path == path && source.Scope == scope && c.Revisions[source.ID].ID != "" {
				old = source
			}
			artifact := old.Artifact
			if artifact == "" {
				artifact = id()
			}
			rev := Revision{id(), artifact, old.ID, hash, path, scope, snap.Created, n, exec}
			c.Revisions[rev.ID] = rev
			snap.Files[path] = rev.ID
			return nil
		})
		if e != nil {
			return e
		}
		if prev.ID != "" && maps.Equal(prev.Files, snap.Files) && (kind == "scan" || kind == "tools") {
			snap = prev
			return unchanged
		}
		if kind == "reply" {
			if err := c.saveTurnVersions(snap); err != nil {
				return err
			}
		}
		c.Snapshots[snap.ID] = snap
		if scope == "tools" && kind == "publish" {
			c.PendingTools = snap.ID
		} else {
			c.Heads[scope] = snap.ID
		}
		return nil
	})
	return snap, e
}
