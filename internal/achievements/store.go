package achievements

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync"
	"time"

	"github.com/DemonGiggle/qwork/internal/filelock"
)

type Store struct {
	dir string
	mu  sync.Mutex
}

// New takes the existing .qwork directory. Opening progress is always lazy.
func New(dir string) *Store { return &Store{dir: dir} }

var ErrInvalid = errors.New("invalid achievement event")

func (s *Store) Update(events []Event) (View, error) {
	for _, e := range events {
		if _, err := hex.DecodeString(e.Key); err != nil || len(e.Key) != 32 || points[e.Action] == 0 {
			return View{}, ErrInvalid
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	parent, err := os.OpenRoot(s.dir)
	if err != nil {
		return View{}, err
	}
	defer parent.Close()
	if len(events) > 0 {
		if err := parent.Mkdir("achievements", 0700); err != nil && !os.IsExist(err) {
			return View{}, err
		}
	}
	dir, err := parent.OpenRoot("achievements")
	if len(events) == 0 && os.IsNotExist(err) {
		return newProgress().view(), nil
	}
	if err != nil {
		return View{}, err
	}
	defer dir.Close()
	// Serialize read-modify-write across processes sharing this workspace.
	if len(events) > 0 {
		lock, err := dir.OpenFile("progress.lock", os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return View{}, err
		}
		defer lock.Close()
		if err := filelock.Try(lock, true); err != nil {
			return View{}, err
		}
	}
	p, err := load(dir)
	if err != nil {
		return View{}, err
	}
	// Only the request that crosses the threshold announces the unlock.
	// Compare under the workspace lock so two open tabs cannot both announce it.
	wasAvailable := p.donateAvailable()
	if len(events) > 0 && p.apply(events, time.Now()) {
		if err := save(dir, p); err != nil {
			return View{}, err
		}
	}
	v := p.view()
	v.DonateUnlocked = v.DonateAvailable && !wasAvailable
	return v, nil
}

const filename = "progress.json"

func load(dir *os.Root) (progress, error) {
	f, err := dir.Open(filename)
	if os.IsNotExist(err) {
		return newProgress(), nil
	}
	if err != nil {
		return progress{}, err
	}
	defer f.Close()
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return progress{}, err
	}
	var p progress
	if len(data) > limit || json.Unmarshal(data, &p) != nil || p.Version != 1 || p.Counts == nil || p.Unlocked == nil || p.XP < 0 || p.ChatXP < 0 || p.ChatXP > 50 {
		return progress{}, errors.New("invalid or unsupported achievement progress")
	}
	return p, nil
}

func save(dir *os.Root, p progress) error {
	tmp := "progress-" + rand.Text() + ".tmp"
	f, err := dir.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer dir.Remove(tmp)
	err = json.NewEncoder(f).Encode(p)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return dir.Rename(tmp, filename)
}
