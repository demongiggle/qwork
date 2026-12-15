package vault

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestLibraryIndependentOfChatHistory(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	store, e := New(root)
	check(t, e)
	file := filepath.Join(dir, "out.csv")
	capture := func(content string) string {
		check(t, os.WriteFile(file, []byte(content), 0600))
		snap, e := store.Capture("chat", dir, "reply")
		check(t, e)
		return snap.Files["out.csv"]
	}
	first := capture("one")
	second := capture("two")
	c, e := store.Read()
	check(t, e)
	if len(c.Artifacts) != 0 {
		t.Fatal("automatic checkpoints leaked into Vault")
	}
	// Simulate the original catalog. Its revision IDs and reply links must survive.
	c.Version = 1
	c.Artifacts = nil
	b, e := json.Marshal(c)
	check(t, e)
	check(t, os.WriteFile(filepath.Join(store.dir, "artifacts", "catalog.json"), b, 0600))
	store, e = New(root)
	check(t, e)
	for _, bad := range [][2]string{{" ", "description"}, {"title", "\n"}} {
		if _, err := store.CreateArtifact(first, "", bad[0], bad[1]); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	a, e := store.CreateArtifact(first, "", " Sales ", " Quarterly totals ")
	check(t, e)
	if a.Title != "Sales" || a.Description != "Quarterly totals" || a.Current == first {
		t.Fatal(a)
	}
	v1 := a.Current
	token := a.Token
	if _, e := store.AddVersion(a.ID, token, second, " "); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
	a, e = store.AddVersion(a.ID, token, second, "Added June")
	check(t, e)
	v2 := a.Current
	if _, e := store.RestoreVersion(a.ID, token, v1); !errors.Is(e, ErrConflict) {
		t.Fatal("stale edit succeeded", e)
	}
	if _, e := store.RestoreVersion(a.ID, a.Token, first); !os.IsNotExist(e) {
		t.Fatal("accepted a chat revision", e)
	}
	other, e := store.CreateArtifact(second, "", "Another", "Another deliverable")
	check(t, e)
	if _, e := store.RestoreVersion(a.ID, a.Token, other.Current); !os.IsNotExist(e) {
		t.Fatal("accepted another item's version", e)
	}
	a, e = store.RestoreVersion(a.ID, a.Token, v1)
	check(t, e)
	data, e := os.ReadFile(file)
	check(t, e)
	if string(data) != "two" || a.Current != v1 || len(a.Versions) != 2 || a.Versions[1].Revision != v2 {
		t.Fatal(a, string(data))
	}
	a, e = store.EditDetails(a.ID, a.Token, "Revenue", "Monthly revenue")
	check(t, e)
	check(t, store.Delete(c.Revisions[first].Artifact))
	store, e = New(root)
	check(t, e)
	c, e = store.Read()
	check(t, e)
	if c.Version != 2 || c.Artifacts[a.ID].Title != "Revenue" || c.Artifacts[a.ID].Current != v1 {
		t.Fatal(c.Artifacts)
	}
	for id, want := range map[string]string{v1: "one", v2: "two"} {
		f, e := store.Open(c.Revisions[id])
		check(t, e)
		got, e := io.ReadAll(f)
		f.Close()
		check(t, e)
		if string(got) != want {
			t.Fatal(string(got))
		}
	}
	if e := store.DeleteArtifact(a.ID, token); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	check(t, store.DeleteArtifact(a.ID, a.Token))
	c, e = store.Read()
	check(t, e)
	if len(c.Artifacts) != 1 || c.Revisions[v1].ID != "" || c.Revisions[other.Current].ID == "" {
		t.Fatal(c.Artifacts)
	}
}

func TestInheritedArtifactSource(t *testing.T) {
	v, err := New(t.TempDir())
	check(t, err)
	dir := t.TempDir()
	check(t, os.WriteFile(filepath.Join(dir, "summary.txt"), []byte("summary"), 0600))
	parent, err := v.Capture("chat", dir, "reply")
	check(t, err)
	branch := "chat/followup"
	check(t, v.Fork(branch, parent.ID, filepath.Join(t.TempDir(), "branch")))
	rev := parent.Files["summary.txt"]
	a, err := v.CreateArtifact(rev, branch, "Report", "Final summary")
	check(t, err)
	if a.Versions[0].Source != branch {
		t.Fatal(a)
	}
	if _, err := v.CreateArtifact(rev, "other", "Report", "Final summary"); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
}
