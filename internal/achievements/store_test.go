package achievements

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestConcurrentUpdatesAndRestart(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	if v, err := store.Update(nil); err != nil || v.Level != 1 {
		t.Fatal(v.Level, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "achievements")); !os.IsNotExist(err) {
		t.Fatal("read created storage")
	}
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			if _, err := store.Update([]Event{{"save_tool", fmt.Sprintf("%032x", i/2)}}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	v, err := New(dir).Update(nil)
	if err != nil || v.Tools != 10 || v.Features != 1 {
		t.Fatal(v.Tools, err)
	}
	if other, err := New(t.TempDir()).Update(nil); err != nil || other.XP != 0 {
		t.Fatal("progress crossed workspaces", err)
	}
}

func TestRejectInvalidBatchAndPreserveBadState(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	good := Event{"pdf", "0123456789abcdef0123456789abcdef"}
	for _, bad := range []Event{{"approve", good.Key}, {"pdf", "secret.pdf"}} {
		if _, err := s.Update([]Event{good, bad}); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	if v, err := s.Update(nil); err != nil || v.XP != 0 {
		t.Fatal("partial batch committed")
	}
	if _, err := s.Update([]Event{good}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "achievements", filename)
	for _, data := range []string{"broken", `{"version":2,"counts":{},"unlocked":{}}`, `{"version":1}`} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Update([]Event{good}); err == nil {
			t.Fatal("accepted bad progress")
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != data {
			t.Fatal("overwrote unreadable progress")
		}
	}
}
