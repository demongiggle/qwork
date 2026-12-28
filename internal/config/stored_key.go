package config

import (
	"errors"
	"os"
	"strings"

	"github.com/DemonGiggle/qwork/internal/secretstore"
)

// A copied reference cannot redirect a credential to another endpoint.
func (p Provider) keyScope() string {
	return strings.Join([]string{"chat-key", p.ID(), p.Backend(), p.BaseURL}, "\x00")
}

func (p Provider) StoreKey(key string) (string, error) {
	return secretstore.Create(p.keyScope(), []byte(key))
}

func (p Provider) DeleteKey() error {
	if p.APIKeyRef == "" {
		return nil
	}
	return secretstore.Delete(p.keyScope(), p.APIKeyRef)
}

func (p *Provider) resolveStoredKey() error {
	if p.APIKeyPath != "" || p.APIKey != "" || p.NoAuth || !secretstore.Valid(p.APIKeyRef) {
		return errors.New("invalid or conflicting API key sources")
	}
	switch p.Backend() {
	case "openai", "opencode-go", "ollama":
	default:
		return errors.New("this provider does not accept stored API keys")
	}
	b, err := secretstore.Read(p.keyScope(), p.APIKeyRef)
	if errors.Is(err, os.ErrNotExist) {
		err = errors.New("stored API key missing for this endpoint. Edit the provider and enter the key again")
	}
	// Keep the provider editable after a move or while the keyring is locked.
	// Neither CLI nor Web may construct a usable client until the key resolves.
	p.KeyError = err
	if err == nil {
		p.APIKey = string(b)
	}
	return nil
}
