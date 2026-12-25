package vault

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTurnVersions(t *testing.T) {
	for _, tc := range []struct {
		name string
		want int
	}{
		{"write", 2},
		{"edit", 2},
		{"shell", 2},
		{"generate_image", 2},
		{"generate_svg", 2},
		{"generate_docx", 2},
		{"edit_docx", 2},
		{"multiple edits", 2},
		{"explicit", 2},
		{"interrupted", 1},
		{"outside turn", 1},
		{"unchanged", 1},
		{"recreated", 1},
		{"ambiguous", 1},
		{"concurrent edit", 1},
		{"follow-up", 2},
		{"legacy", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := New(t.TempDir())
			check(t, err)
			dir := t.TempDir()
			scope := "chat"
			if tc.name == "follow-up" {
				scope += "/branch"
			}
			const name = "story.txt"
			file := filepath.Join(dir, name)
			capture := func(kind string) Snapshot {
				s, err := store.Capture(scope, dir, kind)
				check(t, err)
				return s
			}
			write := func(text, kind string) string {
				check(t, os.WriteFile(file, []byte(text), 0600))
				return capture(kind).Files[name]
			}
			capture("prompt")
			source := write("first", "write")
			a, err := store.CreateArtifact(source, scope, "Story", "A comedy")
			check(t, err)
			capture("reply")
			if tc.name == "legacy" {
				_, err = store.transact(func(c *Catalog) error {
					c.Artifacts[a.ID].Versions[0].SourceRevision = ""
					return nil
				})
				check(t, err)
			}
			if tc.name == "ambiguous" {
				_, err = store.CreateArtifact(source, scope, "Another", "Same original file")
				check(t, err)
			}
			if tc.name == "outside turn" {
				write("second", "scan")
			}
			capture("prompt")
			if tc.name == "recreated" {
				check(t, os.Remove(file))
				capture("shell")
			}
			if tc.name == "multiple edits" {
				write("draft", "write")
			}
			kind := "write"
			switch tc.name {
			case "edit", "shell", "generate_image", "generate_svg", "generate_docx", "edit_docx":
				kind = tc.name
			}
			rev := write("second", kind)
			if tc.name == "unchanged" {
				write("first", "edit")
			}
			if tc.name == "explicit" {
				_, err = store.AddVersion(a.ID, a.Token, rev, "More jokes")
				check(t, err)
			}
			if tc.name == "concurrent edit" {
				_, err = store.EditDetails(a.ID, a.Token, "New title", "Edited in Vault")
				check(t, err)
			}
			if tc.name == "interrupted" {
				capture("interrupted")
			} else {
				capture("reply")
			}
			capture("prompt")
			capture("reply")
			c, err := store.Read()
			check(t, err)
			got := c.Artifacts[a.ID]
			if len(got.Versions) != tc.want {
				t.Fatalf("got %+v, want %d versions", got, tc.want)
			}
			if tc.want == 2 {
				if got.Versions[1].Change == "" || got.Versions[1].SourceRevision != rev || c.Revisions[got.Current].Hash != c.Revisions[rev].Hash {
					t.Fatal(got)
				}
				if tc.name == "explicit" && got.Versions[1].Change != "More jokes" {
					t.Fatal(got)
				}
			}
		})
	}
}

func TestRecoveryOfOldUnsavedEdit(t *testing.T) {
	v, err := New(t.TempDir())
	check(t, err)
	dir := t.TempDir()
	f := filepath.Join(dir, "story.txt")
	check(t, os.WriteFile(f, []byte("first"), 0600))
	first, err := v.Capture("chat", dir, "write")
	check(t, err)
	a, err := v.CreateArtifact(first.Files["story.txt"], "chat", "Story", "A comedy")
	check(t, err)
	_, err = v.transact(func(c *Catalog) error {
		c.Artifacts[a.ID].Versions[0].SourceRevision = ""
		return nil
	})
	check(t, err)
	check(t, os.WriteFile(f, []byte("funnier"), 0600))
	snap, err := v.Capture("chat", dir, "scan")
	check(t, err)
	c, err := v.Read()
	check(t, err)
	rev := snap.Files["story.txt"]
	if c.PendingVersions()[a.ID] != rev || len(c.Artifacts[a.ID].Versions) != 1 {
		t.Fatal(c.PendingVersions())
	}
	a, err = v.AddVersion(a.ID, a.Token, rev, "More humor")
	check(t, err)
	_, err = v.RestoreVersion(a.ID, a.Token, a.Versions[0].Revision)
	check(t, err)
	c, err = v.Read()
	check(t, err)
	if len(c.PendingVersions()) != 0 {
		t.Fatal("restore resurfaced an already saved edit")
	}
}
