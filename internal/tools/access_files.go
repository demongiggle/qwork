package tools

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
)

const transferLimit = 32 << 20

var errDocument = errors.New("document unavailable: choose a regular, unlinked document up to 32 MiB and check the destination")

func openFolder(root *os.Root, name string) (*os.Root, error) {
	info, err := root.Lstat(name)
	if err != nil || !info.IsDir() || !safeStageEntry(info) {
		return nil, errDocument
	}
	dir, err := root.OpenRoot(name)
	if err != nil {
		return nil, errDocument
	}
	actual, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, actual) {
		dir.Close()
		return nil, errDocument
	}
	return dir, nil
}

func readDocument(root *os.Root, name string) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil || !safeStageEntry(info) || !info.Mode().IsRegular() || info.Size() > transferLimit {
		return nil, errDocument
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, errDocument
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) || checkStageFile(f) != nil {
		return nil, errDocument
	}
	data, err := io.ReadAll(io.LimitReader(f, transferLimit+1))
	if err != nil || len(data) > transferLimit {
		return nil, errDocument
	}
	return data, nil
}

// Creation never clobbers a concurrently created file. For replacements,
// stage a new inode, never truncate a link or follow a destination symlink.
func writeDocument(ctx context.Context, root *os.Root, name string, data []byte, replace bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target := name
	var before os.FileInfo
	if replace {
		info, err := root.Lstat(name)
		if err != nil || !info.Mode().IsRegular() || !safeStageEntry(info) {
			return errDocument
		}
		before = info
		target = ".qwork-" + rand.Text() + ".tmp"
	}
	f, err := root.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errDocument
	}
	_, writeErr := f.Write(data)
	if err = errors.Join(writeErr, f.Close(), ctx.Err()); err != nil {
		root.Remove(target)
		return errDocument
	}
	if replace {
		defer root.Remove(target)
		now, e := root.Lstat(name)
		if e != nil || !os.SameFile(before, now) || root.Rename(target, name) != nil {
			return errDocument
		}
	}
	return nil
}

func (r *Registry) transferDocument(ctx context.Context, operation string, a map[string]string) (string, error) {
	ws, err := r.OpenWorkspace()
	if err != nil {
		return "", errDocument
	}
	defer ws.Close()
	name := a["file"]
	var parent *os.Root
	var external string
	folder := a["folder"]
	if operation == "copy_session_document" {
		parent, err = openCheckedRoot(r.chats)
		folder = a["session"]
	} else {
		if r.CheckDocument == nil {
			return "", errDocument
		}
		home, e := os.UserHomeDir()
		if e != nil || !filepath.IsAbs(home) {
			return "", errDocument
		}
		external = filepath.Join(home, folder)
		parent, err = os.OpenRoot(home)
	}
	if err != nil {
		return "", errDocument
	}
	defer parent.Close()
	dir, err := openFolder(parent, folder)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	allowed := func(file string) bool {
		return documentName(file) && (operation == "copy_session_document" || r.CheckDocument(filepath.Join(external, file)) == nil)
	}
	if operation == "list_documents" {
		f, err := dir.Open(".")
		if err != nil {
			return "", errDocument
		}
		defer f.Close()
		entries, err := f.Readdirnames(501)
		if err != nil && err != io.EOF || len(entries) > 500 {
			return "", errors.New("cannot list this folder (limit 500 entries)")
		}
		names := []string{}
		for _, entry := range entries {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if info, e := dir.Lstat(entry); e == nil && info.Mode().IsRegular() && safeStageEntry(info) && allowed(entry) {
				names = append(names, entry)
			}
		}
		sort.Strings(names)
		result, _ := json.Marshal(names)
		return string(result), nil
	}
	if !allowed(name) {
		return "", errDocument
	}
	from, to := dir, ws
	if operation == "export_document" {
		from, to = ws, dir
	}
	data, err := readDocument(from, name)
	if err != nil {
		return "", err
	}
	if err = writeDocument(ctx, to, name, data, a["overwrite"] == "true"); err != nil {
		return "", err
	}
	return "Copied " + name, nil
}
