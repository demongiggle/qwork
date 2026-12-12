package migration

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/DemonGiggle/qwork/internal/sessions"
	"github.com/DemonGiggle/qwork/internal/tools"
)

// readObject distinguishes missing from malformed files. Even a dangling
// symlink is invalid, not missing. Ordinary user workspace files are never read.
func readObject(root *os.Root, name string, dst any) (bool, error) {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%s must be a regular file", name)
	}
	f, err := root.Open(name)
	if err != nil {
		return false, err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	var raw json.RawMessage
	if err := d.Decode(&raw); err != nil {
		return false, fmt.Errorf("read %s: %w", name, err)
	}
	if len(raw) == 0 || raw[0] != '{' {
		return false, fmt.Errorf("%s must contain a JSON object", name)
	}
	if _, err := d.Token(); err != io.EOF {
		return false, fmt.Errorf("%s has trailing data", name)
	}
	if err := strictUnmarshal(raw, dst); err != nil {
		return false, fmt.Errorf("read %s: %w", name, err)
	}
	return true, nil
}

func strictUnmarshal(raw json.RawMessage, dst any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(dst)
}

type legacyModel struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

type legacySelection struct {
	legacyModel
	ThinkingLevel string        `json:"thinking_level"`
	Recents       []legacyModel `json:"recents"`
}

type legacyManifest struct {
	Version int               `json:"version"`
	Tools   []tools.SavedTool `json:"tools"`
}

// checkV0 recognizes a fresh or legacy work root. It only inspects managed
// directories and metadata; config, scripts, and workspace files are untouched.
func checkV0(root *os.Root) error {
	for _, path := range []string{"workspace", "tmp", "tools", filepath.Join(stateDir, "sessions"), filepath.Join(stateDir, "logs")} {
		info, err := root.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("%s must be a directory", path)
		}
	}
	meta, err := root.Open(stateDir)
	if err != nil {
		return err
	}
	items, err := meta.ReadDir(-1)
	meta.Close()
	if err != nil {
		return err
	}
	for _, e := range items {
		name := e.Name()
		switch name {
		case "selection.json", "sessions", "logs", lockFile, journalFile:
			continue
		}
		if e.Type().IsRegular() && strings.HasSuffix(name, ".tmp") &&
			(strings.HasPrefix(name, "selection-") || strings.HasPrefix(name, ".migration-")) {
			continue
		}
		return fmt.Errorf("unrecognized unversioned workdir metadata: %s/%s", stateDir, name)
	}

	var selection legacySelection
	if ok, err := readObject(root, filepath.Join(stateDir, "selection.json"), &selection); err != nil {
		return err
	} else if ok && (selection.Provider == "" || selection.Model == "") {
		return errors.New("legacy model selection is missing provider or model")
	}

	var manifest legacyManifest
	if ok, err := readObject(root, filepath.Join("tools", "manifest.json"), &manifest); err != nil {
		return err
	} else if ok && (manifest.Version < 0 || manifest.Version > 1) {
		return fmt.Errorf("unrecognized legacy saved-tool manifest version %d", manifest.Version)
	}
	f, err := root.Open(filepath.Join(stateDir, "sessions"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		if err := sessions.ValidateID(id); err != nil {
			return err
		}
		name := filepath.Join(stateDir, "sessions", entry.Name())
		var session sessions.Session
		if ok, err := readObject(root, name, &session); err != nil {
			return err
		} else if !ok || session.ID != id {
			return fmt.Errorf("%s: missing session or mismatched id", name)
		}
	}
	return nil
}
