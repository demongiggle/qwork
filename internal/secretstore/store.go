// Package secretstore publishes immutable, verified credentials. Callers commit
// the returned reference atomically before retiring the previous credential.
package secretstore

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

var (
	ErrUnavailable = errors.New("OS credential store unavailable or locked. Unlock Windows Credential Manager or Linux Secret Service and retry")
	ErrVerify      = errors.New("could not verify the OS credential. No new reference was saved")
	ErrInvalid     = errors.New("invalid OS credential reference")
)

// Backend implementations return os.ErrNotExist only for missing items.
// Keep native error strings (which can contain secrets) out of diagnostics.
type Backend interface {
	Put(name string, data []byte) error
	Get(name string) ([]byte, error)
	Delete(name string) error
}

// System is replaced with an in-memory backend in tests only.
var System Backend = native{}

// Windows limits generic credentials to 2560 bytes. A new generation gets
// independent names, so an interrupted multi-part write cannot mix tokens.
const maxBytes = 64 << 10

func Valid(ref string) bool {
	id, n, ok := strings.Cut(ref, "-")
	if !ok || len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	count, e := strconv.Atoi(n)
	return err == nil && e == nil && count >= 1 && count <= (maxBytes+2559)/2560 && strconv.Itoa(count) == n
}

func name(scope, ref string, i int) string {
	// Bind keys to a purpose (including provider ID, backend and endpoint).
	// Never include the endpoint or a secret in the service's visible metadata.
	return fmt.Sprintf("QWork/%x/%s/%d", sha256.Sum256([]byte(scope)), ref, i)
}

func parts(ref string) int {
	_, s, _ := strings.Cut(ref, "-")
	count, _ := strconv.Atoi(s)
	return count
}

func Create(scope string, data []byte) (string, error) {
	if len(data) == 0 || len(data) > maxBytes {
		return "", errors.New("credential size out of range")
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	ref := hex.EncodeToString(id[:]) + "-" + strconv.Itoa((len(data)+partSize-1)/partSize)
	for i := 0; i < parts(ref); i++ {
		if err := System.Put(name(scope, ref, i), data[i*partSize:min(len(data), (i+1)*partSize)]); err != nil {
			_ = Delete(scope, ref)
			return "", ErrUnavailable
		}
	}
	got, err := Read(scope, ref)
	if err != nil || !bytes.Equal(got, data) {
		_ = Delete(scope, ref)
		return "", ErrVerify
	}
	return ref, nil
}

func Read(scope, ref string) ([]byte, error) {
	if !Valid(ref) {
		return nil, ErrInvalid
	}
	var data []byte
	for i := 0; i < parts(ref); i++ {
		b, err := System.Get(name(scope, ref, i))
		if errors.Is(err, os.ErrNotExist) {
			return nil, os.ErrNotExist
		}
		if err != nil {
			return nil, ErrUnavailable
		}
		if len(b) == 0 || len(b) > partSize || len(data)+len(b) > maxBytes {
			return nil, ErrVerify
		}
		data = append(data, b...)
	}
	return data, nil
}

func Delete(scope, ref string) error {
	if !Valid(ref) {
		return ErrInvalid
	}
	var result error
	for i := 0; i < parts(ref); i++ {
		if err := System.Delete(name(scope, ref, i)); err != nil && !errors.Is(err, os.ErrNotExist) {
			result = ErrUnavailable
		}
	}
	return result
}

// Only fixed, package-defined hints are safe to show during sign-in.
type availabilityHint string

func (h availabilityHint) Error() string { return string(h) }
func (h availabilityHint) Unwrap() error { return ErrUnavailable }

// Available checks access before starting an interactive OAuth flow.
func Available() error {
	_, err := System.Get("QWork/availability")
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if hint, ok := err.(availabilityHint); ok {
		return hint
	}
	return ErrUnavailable
}
