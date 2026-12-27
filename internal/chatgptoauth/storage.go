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

func readRecord(full string) (reference, []byte, error) {
	data, err := credentialfile.ReadFile(full, maxFileSize)
	if err != nil {
		return reference{}, nil, err
	}
	var ref reference
	if json.Unmarshal(data, &ref) != nil || ref.ID != "" && !secretstore.Valid(ref.ID) {
		return reference{}, nil, errors.New("invalid ChatGPT credential record")
	}
	return ref, data, nil
}

// Load normally only reads a reference. For an old plaintext record, re-read
// under the refresh lock before publishing a verified replacement in its place.
func Load(path string) (Tokens, error) {
	full, err := ResolvePath(path)
	if err != nil {
		return Tokens{}, err
	}
	t, err := loadRecord(full, false)
	if errors.Is(err, os.ErrNotExist) {
		return Tokens{}, fmt.Errorf("sign in with ChatGPT using qwork login chatgpt: %w", os.ErrNotExist)
	}
	return t, err
}

func loadRecord(full string, locked bool) (Tokens, error) {
	ref, data, err := readRecord(full)
	if err != nil {
		return Tokens{}, err
	}
	if ref.ID == "" && !locked {
		var t Tokens
		err = withRefreshFileLock(full, func() error {
			var e error
			t, e = loadRecord(full, true)
			return e
		})
		return t, err
	}
	if ref.ID != "" {
		data, err = secretstore.Read(oauthScope, ref.ID)
		// A concurrent refresh can retire the generation between reading
		// its reference and asking the OS for its contents.
		if !locked && errors.Is(err, os.ErrNotExist) {
			if current, _, readErr := readRecord(full); readErr == nil && current.ID != "" && current.ID != ref.ID {
				data, err = secretstore.Read(oauthScope, current.ID)
			}
		}
		if err != nil {
			return Tokens{}, err
		}
	}
	t, err := decodeTokens(data)
	if err != nil {
		return Tokens{}, err
	}
	if ref.ID == "" {
		// Preserve the original bytes, including fields from older clients.
		if err := publish(full, data, ""); err != nil {
			return Tokens{}, fmt.Errorf("ChatGPT migration failed, original retained: %w", err)
		}
	}
	return t, nil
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
	old, _, err := readRecord(full)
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
	return publish(full, data, old.ID)
}

func publish(full string, data []byte, previous string) error {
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

// Logout also handles an unmigrated login. A locked store leaves the
// reference intact for retry. This removes local access, not the web session.
func Logout(ctx context.Context, path string) error {
	full, err := ResolvePath(path)
	if err != nil {
		return err
	}
	return withRefreshFileLockContext(ctx, full, func() error {
		ref, _, err := readRecord(full)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if ref.ID != "" {
			if err := secretstore.Delete(oauthScope, ref.ID); err != nil {
				return err
			}
		}
		return os.Remove(full)
	})
}
