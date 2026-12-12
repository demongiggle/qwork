package migration

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func put(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func wantFile(t *testing.T, root, name, want string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, name))
	if err != nil || string(b) != want {
		t.Fatalf("%s = %q, %v; want %q", name, b, err, want)
	}
}

func wantMissing(t *testing.T, root, name string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(root, name)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s exists or is unreadable: %v", name, err)
	}
}

func TestV0LabelsWithoutRewriting(t *testing.T) {
	root := filepath.Join(t.TempDir(), "old work root")
	original := map[string]string{
		".qwork/sessions/chat-1.json":         "{\n \"id\": \"chat-1\", \"title\": \"Hello\", \"messages\": [{\"role\":\"user\",\"attachments\":[\"uploads/1/note.txt\"]}]\n}\n",
		".qwork/selection.json":               "{\"provider\":\"echo\", \"model\":\"echo\", \"thinking_level\":\"\", \"recents\":[]}\n",
		"qwork.toml":                          "[provider]\nname = \"echo\"\n",
		"tools/manifest.json":                 "{\"version\":1,\"tools\":[{\"file\":\"hello.py\",\"description\":\"demo\",\"usage\":\"hello\"}]}\n",
		"tools/hello.py":                      "print('hi')\n",
		"workspace/chat-1/uploads/1/note.txt": "att\x00achment",
		"tmp/user-scratch.txt":                "scratch",
	}
	for path, value := range original {
		put(t, root, path, value)
	}
	for i := 0; i < 2; i++ {
		l, err := Open(root)
		if err != nil {
			t.Fatal(err)
		}
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
		for path, value := range original {
			wantFile(t, root, path, value)
		}
		wantFile(t, root, ".qwork/workspace.json", "{\"schema_version\":1}\n")
		wantMissing(t, root, ".qwork/migration.json")
	}
}

func TestRefusesInvalidState(t *testing.T) {
	cases := []struct{ file, value, diagnostic string }{
		{".qwork/workspace.json", "{", "workspace.json"},
		{".qwork/workspace.json", "null", "JSON object"},
		{".qwork/workspace.json", "{\"schema_version\":0}", "invalid schema_version"},
		{".qwork/workspace.json", "{\"schema_version\":2}", "newer than"},
		{".qwork/workspace.json", "{\"schema_version\":1}\nnull", "trailing data"},
		{".qwork/migration.json", "{\"to\":1}", "does not match"},
		{".qwork/migration.json", "{\"from\":0,\"to\":2}", "does not match"},
		{".qwork/selection.json", "[]", "JSON object"},
		{".qwork/sessions/chat-1.json", "{\"id\":\"other\"}", "mismatched id"},
		{".qwork/other-layout.json", "{}", "unrecognized"},
		{"tools/manifest.json", "{\"version\":3}", "manifest version"},
	}
	for _, c := range cases {
		t.Run(c.file+"/"+c.diagnostic, func(t *testing.T) {
			root := t.TempDir()
			put(t, root, c.file, c.value)
			l, err := Open(root)
			if l != nil {
				l.Close()
			}
			if err == nil || !strings.Contains(err.Error(), c.diagnostic) {
				t.Fatalf("Open: %v; want %q", err, c.diagnostic)
			}
			wantFile(t, root, c.file, c.value)
			if c.file != ".qwork/workspace.json" {
				wantMissing(t, root, ".qwork/workspace.json")
			}
		})
	}
}

func TestUpgradesOneVersionAtATimeAndResumesLayoutMove(t *testing.T) {
	root := t.TempDir()
	put(t, root, "workspace/chat-1/attachment.txt", "preserved")
	steps := append([]step(nil), migrations[:]...)
	preflights, attempts, last := 0, 0, 0
	interrupted := errors.New("simulated interruption after moving data")
	steps = append(steps, step{
		preflight: func(r *os.Root) error {
			preflights++
			if _, err := r.Lstat("files-v2"); !errors.Is(err, fs.ErrNotExist) {
				return errors.New("files-v2 conflicts with existing data")
			}
			return nil
		},
		apply: func(r *os.Root) error {
			attempts++
			if attempts == 1 {
				if err := r.Rename("workspace", "files-v2"); err != nil {
					return err
				}
				return interrupted
			}
			if _, err := r.Lstat("workspace"); !errors.Is(err, fs.ErrNotExist) {
				return errors.New("unexpected source after move")
			}
			// New location is verified below, rather than overwritten.
			return nil
		},
		verify: func(r *os.Root) error {
			b, err := r.ReadFile("files-v2/chat-1/attachment.txt")
			if err == nil && string(b) != "preserved" {
				return errors.New("attachment changed")
			}
			return err
		},
	}, step{
		verify: func(r *os.Root) error {
			last++
			b, err := r.ReadFile(".qwork/workspace.json")
			if err != nil || string(b) != "{\"schema_version\":2}\n" {
				t.Fatalf("version in v2 → v3 = %q, %v", b, err)
			}
			return nil
		},
	})
	l, err := open(root, steps)
	if l != nil {
		l.Close()
	}
	if !errors.Is(err, interrupted) {
		t.Fatalf("expected interruption, got %v", err)
	}
	wantFile(t, root, ".qwork/workspace.json", "{\"schema_version\":1}\n")
	wantFile(t, root, ".qwork/migration.json", "{\"from\":1,\"to\":2}\n")
	l, err = open(root, steps)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if preflights != 1 || attempts != 2 || last != 1 {
		t.Fatalf("got preflight=%d, apply=%d, next=%d", preflights, attempts, last)
	}
	wantFile(t, root, ".qwork/workspace.json", "{\"schema_version\":3}\n")
	wantFile(t, root, "files-v2/chat-1/attachment.txt", "preserved")
	wantMissing(t, root, ".qwork/migration.json")
}

func TestCommittedJournalIsClearedWithoutReplaying(t *testing.T) {
	root := t.TempDir()
	put(t, root, ".qwork/workspace.json", "{\"schema_version\":1}")
	put(t, root, ".qwork/migration.json", "{\"from\":0,\"to\":1}")
	steps := []step{{verify: func(*os.Root) error {
		t.Fatal("must not replay committed migration")
		return nil
	}}}
	l, err := open(root, steps)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	wantMissing(t, root, ".qwork/migration.json")
}

func TestMigrationIsBlockedByRuntimeLease(t *testing.T) {
	root := t.TempDir()
	l, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	second, err := Open(root)
	if err != nil {
		t.Fatalf("concurrent same-version runtime: %v", err)
	}
	defer second.Close()
	var applied bool
	steps := append(append([]step(nil), migrations[:]...), step{
		apply:  func(*os.Root) error { applied = true; return nil },
		verify: func(*os.Root) error { return nil },
	})
	if got, err := open(root, steps); got != nil || !errors.Is(err, errLocked) || applied {
		if got != nil {
			got.Close()
		}
		t.Fatalf("wanted locked before mutation; lease=%v err=%v applied=%t", got, err, applied)
	}
	wantFile(t, root, ".qwork/workspace.json", "{\"schema_version\":1}\n")
	wantMissing(t, root, ".qwork/migration.json")
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := open(root, steps)
	if err != nil || !applied {
		t.Fatalf("wanted successful upgrade after release: %v", err)
	}
	got.Close()
}

func TestPreflightConflictNeverStartsMigration(t *testing.T) {
	root := t.TempDir()
	put(t, root, ".qwork/workspace.json", "{\"schema_version\":1}\n")
	put(t, root, "future-layout/data.txt", "owned by user")
	conflict := errors.New("destination already exists")
	steps := append(append([]step(nil), migrations[:]...), step{
		preflight: func(r *os.Root) error {
			if _, err := r.Lstat("future-layout"); err == nil {
				return conflict
			}
			return errors.New("fixture directory missing")
		},
		apply: func(*os.Root) error {
			t.Fatal("apply must not run when preflight failed")
			return nil
		},
		verify: func(*os.Root) error { return nil },
	})
	l, err := open(root, steps)
	if l != nil {
		l.Close()
	}
	if !errors.Is(err, conflict) {
		t.Fatalf("wanted conflict, got %v", err)
	}
	wantFile(t, root, "future-layout/data.txt", "owned by user")
	wantFile(t, root, ".qwork/workspace.json", "{\"schema_version\":1}\n")
	wantMissing(t, root, ".qwork/migration.json")
}

func TestCleanV1ToV3RunsBothStepsInOneOpen(t *testing.T) {
	workRoot := t.TempDir()
	const oldFile = "workspace/chat-1/uploads/note.txt"
	const v2File = "files-v2/chat-1/uploads/note.txt"
	const v3File = "sessions/chat-1/files/uploads/note.txt"
	const payload = "legacy attachment\x00"
	const marker = ".qwork/workspace.json"
	const pending = ".qwork/migration.json"
	put(t, workRoot, marker, "{\"schema_version\":1}\n")
	put(t, workRoot, oldFile, payload)
	put(t, workRoot, "qwork.toml", "# untouched\n")
	wantMissing(t, workRoot, pending)

	var sequence []string
	move := func(from, to int, source, destination string) step {
		name := fmt.Sprintf("v%d→v%d", from, to)
		return step{
			preflight: func(r *os.Root) error {
				sequence = append(sequence, name+" preflight")
				wantFile(t, workRoot, marker, fmt.Sprintf("{\"schema_version\":%d}\n", from))
				wantMissing(t, workRoot, pending)
				wantFile(t, workRoot, source, payload)
				wantMissing(t, workRoot, destination)
				return nil
			},
			apply: func(r *os.Root) error {
				sequence = append(sequence, name+" apply")
				wantFile(t, workRoot, pending, fmt.Sprintf("{\"from\":%d,\"to\":%d}\n", from, to))
				if err := r.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
					return err
				}
				return r.Rename(source, destination)
			},
			verify: func(r *os.Root) error {
				sequence = append(sequence, name+" verify")
				wantFile(t, workRoot, marker, fmt.Sprintf("{\"schema_version\":%d}\n", from))
				wantFile(t, workRoot, destination, payload)
				wantMissing(t, workRoot, source)
				return nil
			},
		}
	}
	steps := append(append([]step(nil), migrations[:]...), move(1, 2, oldFile, v2File), move(2, 3, v2File, v3File))
	l, err := open(workRoot, steps)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	want := []string{
		"v1→v2 preflight", "v1→v2 apply", "v1→v2 verify",
		"v2→v3 preflight", "v2→v3 apply", "v2→v3 verify",
	}
	if !slices.Equal(sequence, want) {
		t.Fatalf("migration order = %v; want %v", sequence, want)
	}
	wantFile(t, workRoot, marker, "{\"schema_version\":3}\n")
	wantFile(t, workRoot, v3File, payload)
	wantFile(t, workRoot, "qwork.toml", "# untouched\n")
	wantMissing(t, workRoot, pending)
}
