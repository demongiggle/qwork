package testutil

import (
	"bytes"
	"os"
	"sync"
	"testing"

	"github.com/DemonGiggle/qwork/internal/secretstore"
)

// MemoryStore keeps synthetic credentials out of developers' real keyrings.
type MemoryStore struct {
	mu              sync.Mutex
	items           map[string][]byte
	Locked, Corrupt bool
}

func FakeStore(t testing.TB) *MemoryStore {
	t.Helper()
	old := secretstore.System
	m := &MemoryStore{}
	secretstore.System = m
	t.Cleanup(func() { secretstore.System = old })
	return m
}

func (m *MemoryStore) Put(k string, b []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Locked {
		return secretstore.ErrUnavailable
	}
	if m.items == nil {
		m.items = make(map[string][]byte)
	}
	m.items[k] = bytes.Clone(b)
	return nil
}

func (m *MemoryStore) Get(k string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Locked {
		return nil, secretstore.ErrUnavailable
	}
	b, ok := m.items[k]
	if !ok {
		return nil, os.ErrNotExist
	}
	if m.Corrupt {
		return []byte("bad readback"), nil
	}
	return bytes.Clone(b), nil
}

func (m *MemoryStore) Delete(k string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Locked {
		return secretstore.ErrUnavailable
	}
	delete(m.items, k)
	return nil
}

func (m *MemoryStore) Count() int { m.mu.Lock(); defer m.mu.Unlock(); return len(m.items) }
