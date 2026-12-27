package secretstore

import (
	"errors"
	"os"

	"github.com/danieljoos/wincred"
)

type native struct{}

const partSize = 2560

func (native) Put(name string, data []byte) error {
	c := wincred.NewGenericCredential(name)
	c.CredentialBlob = data
	c.Persist = wincred.PersistLocalMachine
	return c.Write()
}

func (native) Get(name string) ([]byte, error) {
	c, err := wincred.GetGenericCredential(name)
	if errors.Is(err, wincred.ErrElementNotFound) {
		return nil, os.ErrNotExist
	}
	if err != nil {
		return nil, ErrUnavailable
	}
	return c.CredentialBlob, nil
}

func (native) Delete(name string) error {
	err := wincred.NewGenericCredential(name).Delete()
	if errors.Is(err, wincred.ErrElementNotFound) {
		return nil
	}
	return err
}
