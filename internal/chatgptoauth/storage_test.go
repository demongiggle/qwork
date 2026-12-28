package chatgptoauth

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/DemonGiggle/qwork/internal/secretstore"
	"github.com/DemonGiggle/qwork/internal/testutil"
)

func TestMain(m *testing.M) {
	secretstore.System = &testutil.MemoryStore{}
	os.Exit(m.Run())
}

func TestLoginRequiresStoreReference(t *testing.T) {
	store := testutil.FakeStore(t)
	path := filepath.Join(t.TempDir(), "oauth.json")
	testutil.WriteKey(t, path, `{"access_token":"dummy-a","refresh_token":"dummy-b"}`)
	if _, err := Load(path); !errors.Is(err, os.ErrNotExist) || store.Count() != 0 {
		t.Fatal("expected sign-in without importing tokens", err)
	}
	writeTokens(t, path, Tokens{AccessToken: "new-access"})
	if got, err := Load(path); err != nil || got.AccessToken != "new-access" {
		t.Fatal("could not sign in", err)
	}
}

func TestSaveMoveLogout(t *testing.T) {
	store := testutil.FakeStore(t)
	root := t.TempDir()
	dir := filepath.Join(root, "original")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "oauth.json")
	writeTokens(t, path, Tokens{AccessToken: "dummy-a", RefreshToken: "dummy-b", IDToken: "dummy-c"})
	data, err := os.ReadFile(path)
	if err != nil || bytes.Contains(data, []byte("dummy")) || !bytes.Contains(data, []byte("credential_ref")) {
		t.Fatal("expected only a reference")
	}
	moved := filepath.Join(root, "moved")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(moved, "oauth.json")
	if got, err := Load(path); err != nil || got.AccessToken != "dummy-a" || got.RefreshToken != "dummy-b" || got.IDToken != "dummy-c" {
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

func TestRotationAndMissingStoreEntry(t *testing.T) {
	store := testutil.FakeStore(t)
	path := filepath.Join(t.TempDir(), "account.json")
	writeTokens(t, path, Tokens{AccessToken: "old-access", RefreshToken: "old-refresh"})
	first, err := readReference(path)
	if err != nil {
		t.Fatal(err)
	}
	store.Corrupt = true
	if err := Save(path, Tokens{AccessToken: "rejected"}); !errors.Is(err, secretstore.ErrVerify) {
		t.Fatal(err)
	}
	store.Corrupt = false
	if got, err := Load(path); err != nil || got.AccessToken != "old-access" {
		t.Fatal("lost prior login on failed write", err)
	}
	writeTokens(t, path, Tokens{AccessToken: "rotated-access", RefreshToken: "rotated-refresh"})
	if _, err := secretstore.Read(oauthScope, first); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("old generation still available")
	}
	if got, err := Load(path); err != nil || got.RefreshToken != "rotated-refresh" {
		t.Fatal("rotation not persisted", err)
	}
	// A different machine has the reference but no matching OS credential.
	testutil.FakeStore(t)
	if _, err := Load(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected sign-in prompt", err)
	}
	writeTokens(t, path, Tokens{AccessToken: "new-machine"})
	if got, err := Load(path); err != nil || got.AccessToken != "new-machine" {
		t.Fatal("could not sign in again", err)
	}
}
