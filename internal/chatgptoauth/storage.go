package chatgptoauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/DemonGiggle/qwork/internal/credentialfile"
	"github.com/DemonGiggle/qwork/internal/secretstore"
)

const oauthScope = "chatgpt-oauth"

type reference struct {
	ID string `json:"credential_ref"`
}

func readReference(full string) (string, error) {
	data, err := credentialfile.ReadFile(full, maxFileSize)
	if err != nil {
		return "", err
	}
	var ref reference
	if json.Unmarshal(data, &ref) != nil {
		return "", errors.New("invalid ChatGPT credential record")
	}
	if ref.ID == "" {
		return "", os.ErrNotExist
	}
	if !secretstore.Valid(ref.ID) {
		return "", secretstore.ErrInvalid
	}
	return ref.ID, nil
}

// Load resolves the local reference and reads tokens only from the OS store.
func Load(path string) (Tokens, error) {
	full, err := ResolvePath(path)
	if err != nil {
		return Tokens{}, err
	}
	id, err := readReference(full)
	var data []byte
	if err == nil {
		data, err = secretstore.Read(oauthScope, id)
		// A concurrent refresh can retire this credential after we read its reference.
		if errors.Is(err, os.ErrNotExist) {
			if current, readErr := readReference(full); readErr == nil && current != id {
				data, err = secretstore.Read(oauthScope, current)
			}
		}
	}
	if errors.Is(err, os.ErrNotExist) {
		return Tokens{}, fmt.Errorf("sign in with ChatGPT using qwork login chatgpt: %w", os.ErrNotExist)
	}
	if err != nil {
		return Tokens{}, err
	}
	return decodeTokens(data)
}

func Save(path string, t Tokens) error {
	full, err := ResolvePath(path)
	if err != nil {
		return err
	}
	return withRefreshFileLock(full, func() error { return saveLocked(full, t) })
}

func saveLocked(full string, t Tokens) error {
	if t.AccessToken == "" {
		return errors.New("missing ChatGPT access token")
	}
	previous, err := readReference(full)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if t.TokenType == "" {
		t.TokenType = "Bearer"
	}
	data, err := json.Marshal(t)
	if err != nil {
		return err
	}
	ref, err := secretstore.Create(oauthScope, data)
	if err != nil {
		return err
	}
	if err = writeReference(full, ref); err != nil {
		_ = secretstore.Delete(oauthScope, ref)
		return err
	}
	if previous != "" {
		if err := secretstore.Delete(oauthScope, previous); err != nil {
			return fmt.Errorf("new ChatGPT credentials saved but old credential cleanup failed: %w", err)
		}
	}
	return nil
}

func writeReference(full, id string) error {
	if _, err := os.Lstat(full); err == nil {
		if err := credentialfile.CheckReplacement(full); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	tmp, err := credentialfile.CreateTemp(filepath.Dir(full), ".chatgpt-ref-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = json.NewEncoder(tmp).Encode(reference{ID: id})
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), full)
}

// Logout removes the local login. A locked store leaves the reference intact for retry.
func Logout(ctx context.Context, path string) error {
	full, err := ResolvePath(path)
	if err != nil {
		return err
	}
	return withRefreshFileLockContext(ctx, full, func() error {
		id, err := readReference(full)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := secretstore.Delete(oauthScope, id); err != nil {
			return err
		}
		return os.Remove(full)
	})
}
