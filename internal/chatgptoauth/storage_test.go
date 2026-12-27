package chatgptoauth

import (
	"bytes"
	"errors"
	"github.com/DemonGiggle/qwork/internal/secretstore"
	"github.com/DemonGiggle/qwork/internal/testutil"
	"os"
	"path/filepath"
	"testing"
)

func TestMain(m *testing.M) {
	secretstore.System = &testutil.MemoryStore{}
	os.Exit(m.Run())
}

func TestMigrateRetryMoveLogout(t *testing.T) {
	store := testutil.FakeStore(t)
	root := t.TempDir()
	dir := filepath.Join(root, "original")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "oauth.json")
	const legacy = `{"access_token":"dummy-a","refresh_token":"dummy-b","id_token":"dummy-c","client_id":"client"}`
	testutil.WriteKey(t, path, legacy)
	for _, failure := range []string{"locked", "verify"} {
		store.Locked, store.Corrupt = failure == "locked", failure == "verify"
		if got, err := Load(path); err == nil || got.AccessToken != "" {
			t.Fatal("used plaintext despite", failure)
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != legacy || store.Count() != 0 {
			t.Fatal("failed migration changed state", failure)
		}
	}
	store.Corrupt = false
	got, err := Load(path)
	if err != nil || got.RefreshToken != "dummy-b" || got.IDToken != "dummy-c" {
		t.Fatal("retry failed", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || bytes.Contains(data, []byte("dummy")) || !bytes.Contains(data, []byte("credential_ref")) {
		t.Fatal("expected only a reference")
	}
	moved := filepath.Join(root, "moved")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(moved, "oauth.json")
	if got, err = Load(path); err != nil || got.AccessToken != "dummy-a" {
		t.Fatal("move", err)
	}
	store.Locked = true
	if err := Logout(t.Context(), path); !errors.Is(err, secretstore.ErrUnavailable) {
		t.Fatal("locked sign out", err)
	}
	store.Locked = false
	if err := Logout(t.Context(), path); err != nil || store.Count() != 0 {
		t.Fatal("retry sign out", err)
	}
	if _, err := Load(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}
