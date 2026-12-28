//go:build !linux && !windows

package secretstore

type native struct{}

const partSize = maxBytes

func (native) Put(string, []byte) error   { return ErrUnavailable }
func (native) Get(string) ([]byte, error) { return nil, ErrUnavailable }
func (native) Delete(string) error        { return ErrUnavailable }
