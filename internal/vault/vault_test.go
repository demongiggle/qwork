package vault

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func check(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}

func TestCaptureRestoreDeleteAndRecovery(t *testing.T) {
	root := t.TempDir()
	v, e := New(root)
	check(t, e)
	dir := t.TempDir()
	name := "資料 1.txt"
	write := func(name, text string) { check(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0600)) }
	write(name, "one")
	write("copy", "one")
	a, e := v.Capture("main", dir, "reply")
	check(t, e)
	objects, e := os.ReadDir(v.object(""))
	check(t, e)
	if len(objects) != 1 {
		t.Fatal(objects)
	}
	write(name, "two")
	b, e := v.Capture("main", dir, "interrupted")
	check(t, e)
	c, e := v.Read()
	check(t, e)
	r1, r2 := c.Revisions[a.Files[name]], c.Revisions[b.Files[name]]
	if r1.Artifact != r2.Artifact || r2.Parent != r1.ID || a.ID == b.ID {
		t.Fatal(r1, r2)
	}
	_, e = v.Restore("main", dir, r1.ID, name, r1.ID)
	if !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	restored, e := v.Restore("main", dir, r1.ID, name, r2.ID)
	check(t, e)
	if restored.Files[name] == r1.ID {
		t.Fatal("restore must record a new revision")
	}
	c, e = v.Read()
	check(t, e)
	c.Heads["replayed"] = a.ID
	data, e := json.Marshal(c)
	check(t, e)
	journal := filepath.Join(v.dir, "transactions", "pending.json")
	check(t, os.WriteFile(journal, data, 0600))
	v, e = New(root)
	check(t, e)
	c, e = v.Read()
	check(t, e)
	if c.Heads["replayed"] != a.ID {
		t.Fatal("lost pending commit")
	}
	check(t, v.Delete(r1.Artifact))
	c, e = v.Read()
	check(t, e)
	if c.Snapshots[a.ID].Files[name] != "" || c.Revisions[r2.ID].ID != "" {
		t.Fatal("retained deleted history")
	}
	if _, e = os.Stat(v.object(r1.Hash)); e != nil {
		t.Fatal("shared content lost", e)
	}
	if _, e = os.Stat(v.object(r2.Hash)); !os.IsNotExist(e) {
		t.Fatal("unreferenced object retained", e)
	}
}

func TestPortableNamesAndLocks(t *testing.T) {
	for _, p := range []string{"../x", "/abs", "a//x", "CON.txt", "dir/nul", "x.", "a ", "foo:bar", "COM1.exe", "LPT²", "a\\b"} {
		if Valid(p) {
			t.Error(p)
		}
	}
	if !Valid("résumé/文件 2.csv") {
		t.Fatal("Unicode")
	}
	v, e := New(t.TempDir())
	check(t, e)
	a, e := v.Lease("session", false, true)
	check(t, e)
	defer a.Close()
	b, e := v.Lease("session", false, true)
	check(t, e)
	defer b.Close()
	if l, e := v.Lease("session", false); e == nil {
		l.Close()
		t.Fatal("exclusive lease during shared use")
	}
}
