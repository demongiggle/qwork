// Package migration manages the on-disk data schema of a qwork work root.
package migration

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/DemonGiggle/qwork/internal/filelock"
)

const (
	// CurrentVersion is a workdir data schema, independent of the executable version.
	CurrentVersion = 1
	stateDir       = ".qwork"
	versionFile    = "workspace.json"
	journalFile    = "migration.json"
	lockFile       = "workspace.lock"
)

type state struct {
	Version int `json:"schema_version"`
}

type journal struct {
	From int `json:"from"`
	To   int `json:"to"`
}

// step N transitions schema N to N+1. preflight must not write data; it runs
// before a journal is created. apply and verify may be repeated after a crash.
// For layout changes, apply must stage changes, refuse destination conflicts,
// and leave enough source data or durable checkpoints to resume. verify is
// read-only; the engine publishes the schema marker only after it succeeds.
type step struct {
	preflight func(*os.Root) error
	apply     func(*os.Root) error
	verify    func(*os.Root) error
}

var migrations = [CurrentVersion]step{
	// v0 → v1 only labels the work root. Recheck when resuming as well.
	0: {preflight: checkV0, verify: checkV0},
}

var (
	errLocked = errors.New("work root is in use; close other qwork processes and retry")
)

// Open checks and upgrades the work root before callers open session or tool
// data. The returned shared lease must remain open for the process lifetime.
// File locks belong to open handles, so a crashed process does not leave a
// stale lock. The on-disk lock file itself is never removed.
func Open(workRoot string) (io.Closer, error) {
	return open(workRoot, migrations[:])
}

func open(workRoot string, steps []step) (io.Closer, error) {
	if strings.TrimSpace(workRoot) == "" {
		workRoot = "."
	}
	if err := os.MkdirAll(workRoot, 0o755); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(workRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	// Require an actual metadata directory, rather than letting a link change
	// which directory owns the work root's version and lock.
	if err := root.Mkdir(stateDir, 0o700); err == nil {
		if err := syncDir(root); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	info, err := root.Lstat(stateDir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s must be a directory", stateDir)
	}
	meta, err := root.OpenRoot(stateDir)
	if err != nil {
		return nil, err
	}
	defer meta.Close()

	f, err := lease(meta, false)
	if err != nil {
		return nil, err
	}
	v, j, err := readStatus(meta, len(steps))
	if err == nil && v == len(steps) && j == nil {
		return f, nil
	}
	f.Close()
	if err != nil {
		return nil, err
	}
	f, err = lease(meta, true)
	if err != nil {
		return nil, err
	}
	err = upgrade(root, meta, steps)
	f.Close()
	if err != nil {
		return nil, err
	}
	// Verify under the new shared lease: another binary can take an
	// exclusive lease in the handoff between the two lock modes.
	f, err = lease(meta, false)
	if err != nil {
		return nil, err
	}
	v, j, err = readStatus(meta, len(steps))
	if err == nil && v == len(steps) && j == nil {
		return f, nil
	}
	f.Close()
	if err != nil {
		return nil, err
	}
	return nil, errors.New("workdir changed before acquiring the runtime lock; retry")
}

func lease(meta *os.Root, exclusive bool) (*os.File, error) {
	if info, err := meta.Lstat(lockFile); err == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s must be a regular file", lockFile)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	f, err := meta.OpenFile(lockFile, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := filelock.Try(f, exclusive); err != nil {
		if errors.Is(err, filelock.ErrBusy) {
			err = errLocked
		}
		f.Close()
		return nil, fmt.Errorf("workspace lock: %w", err)
	}
	return f, nil
}

func readStatus(meta *os.Root, current int) (int, *journal, error) {
	var s state
	ok, err := readObject(meta, versionFile, &s)
	if err != nil {
		return 0, nil, err
	}
	if ok && s.Version < 1 {
		return 0, nil, fmt.Errorf("%s: invalid schema_version %d", versionFile, s.Version)
	}
	if s.Version > current {
		return 0, nil, fmt.Errorf("workdir schema v%d is newer than this qwork supports (v%d); use a newer qwork", s.Version, current)
	}
	j := journal{From: -1}
	ok, err = readObject(meta, journalFile, &j)
	if err != nil {
		return 0, nil, err
	}
	if !ok {
		return s.Version, nil, nil
	}
	if j.From < 0 || j.From >= current || j.To != j.From+1 || (s.Version != j.From && s.Version != j.To) {
		return 0, nil, fmt.Errorf("%s does not match workdir schema v%d", journalFile, s.Version)
	}
	return s.Version, &j, nil
}

// upgrade is called only under an exclusive lease. One journal per version
// ensures that an interrupted run can resume that version, not skip ahead.
func upgrade(root, meta *os.Root, steps []step) error {
	v, pending, err := readStatus(meta, len(steps))
	if err != nil {
		return err
	}
	if pending != nil && v == pending.To {
		// The version write succeeded; only journal cleanup was interrupted.
		if err := clearJournal(meta); err != nil {
			return err
		}
		pending = nil
	}
	for ; v < len(steps); v++ {
		s := steps[v]
		if s.verify == nil {
			return fmt.Errorf("missing migration v%d → v%d", v, v+1)
		}
		if err := runStep(root, meta, v, s, pending != nil); err != nil {
			return fmt.Errorf("migrate workdir v%d → v%d: %w", v, v+1, err)
		}
		pending = nil
	}
	return nil
}

func runStep(root, meta *os.Root, from int, s step, resume bool) error {
	if !resume {
		if s.preflight != nil {
			if err := s.preflight(root); err != nil {
				return err
			}
		}
		j := journal{From: from, To: from + 1}
		if err := writeMetadata(meta, journalFile, fmt.Sprintf("{\"from\":%d,\"to\":%d}\n", j.From, j.To)); err != nil {
			return err
		}
	}
	if s.apply != nil {
		if err := s.apply(root); err != nil {
			return err
		}
	}
	if err := s.verify(root); err != nil {
		return err
	}
	if err := writeMetadata(meta, versionFile, fmt.Sprintf("{\"schema_version\":%d}\n", from+1)); err != nil {
		return err
	}
	return clearJournal(meta)
}

func clearJournal(meta *os.Root) error {
	if err := meta.Remove(journalFile); err != nil {
		return err
	}
	return syncDir(meta)
}

func writeMetadata(meta *os.Root, name, contents string) error {
	tmp := ".migration-" + rand.Text() + ".tmp"
	f, err := meta.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer meta.Remove(tmp)
	_, err = io.WriteString(f, contents)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err := errors.Join(err, closeErr); err != nil {
		return err
	}
	if err := meta.Rename(tmp, name); err != nil {
		return err
	}
	return syncDir(meta)
}
