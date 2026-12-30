// Package sessions — portable multi-chat storage.
//
// Constitution (docs/constitution.md Art 1-3,5):
//   - everything lives under <workdir>/.qwork/sessions/, one JSON per chat.
//   - no home-dir, no global paths, no migration.
//   - workdir = cwd (or explicit -root); sessions dir is derived from it.
//
// File layout:
//
//	<workdir>/.qwork/sessions/<id>.json
//
// Each file is a Session (id/title/timestamps + full llm.Message list).
// IDs are filesystem-safe ([a-z0-9-]) so they map 1:1 to filenames.
package sessions

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/DemonGiggle/qwork/internal/llm"
)

// Session is one chat thread, like one ChatGPT conversation.
type Session struct {
	ID        string        `json:"id"`
	Title     string        `json:"title"`
	CreatedAt time.Time     `json:"created_at"`
	UpdatedAt time.Time     `json:"updated_at"`
	Messages  []llm.Message `json:"messages"`
	// CacheSessionID is the agent-owned base identity for prompt-cache
	// namespacing (see llm/cachekey.go). Persisted across turns; only the
	// base is stored. Empty in legacy files -> server generates lazily.
	CacheSessionID string `json:"cache_session_id,omitempty"`
	// Compaction records the latest non-destructive context compaction
	// checkpoint for model requests. Full Messages stay intact for the UI
	// and follow-up branch anchors.
	Compaction *llm.Compaction `json:"compaction,omitempty"`
}

// PublicView returns the wire representation of a session. It omits
// CacheSessionID: the base cache identity is a server-internal routing
// identity (same class as x-opencode-session) and must never reach API
// responses. The transmitted prompt_cache_key is a namespaced digest
// derived from it; the base itself is only persisted to disk.
func (s *Session) PublicView() Session {
	if s == nil {
		return Session{}
	}
	v := *s
	v.CacheSessionID = ""
	v.Compaction = nil
	if v.Messages != nil {
		v.Messages = append([]llm.Message{}, s.Messages...)
		for i := range v.Messages {
			v.Messages[i].ResponseItems = nil
		}
	}
	return v
}

// Summary is the sidebar row: no message bodies.
type Summary struct {
	Pinned       bool      `json:"pinned"`
	ID           string    `json:"id"`
	Title        string    `json:"title"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	MessageCount int       `json:"message_count"`
}

var validID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// ValidateID rejects path traversal and weird filenames.
func ValidateID(id string) error {
	if id == "" || len(id) > 64 || !validID.MatchString(id) {
		return fmt.Errorf("bad session id %q", id)
	}
	if strings.Contains(id, "..") {
		return fmt.Errorf("bad session id %q", id)
	}
	return nil
}

// Store is a file-backed session registry rooted at <workdir>/.qwork/sessions.
type Store struct {
	dir string
	mu  sync.RWMutex
}

// NewStore builds a store under workRoot/.qwork/sessions, creating it on demand.
// workRoot "" means "." (cwd). Missing dir is not an error until first write;
// List/Get on a missing dir behave as empty / not-found.
func NewStore(workRoot string) (*Store, error) {
	if strings.TrimSpace(workRoot) == "" {
		workRoot = "."
	}
	abs, err := filepath.Abs(workRoot)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(abs, ".qwork", "sessions")
	return &Store{dir: dir}, nil
}

// Dir returns the sessions directory (absolute).
func (s *Store) Dir() string { return s.dir }

// ensureDir creates .qwork/sessions on first write, per constitution.
func (s *Store) ensureDir() error {
	return os.MkdirAll(s.dir, 0o755)
}

func (s *Store) path(id string) (string, error) {
	if err := ValidateID(id); err != nil {
		return "", err
	}
	return filepath.Join(s.dir, id+".json"), nil
}

func newID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s-%d", time.Now().Format("20060102-150405"), time.Now().UnixNano()%100000)
	}
	return fmt.Sprintf("%s-%s", time.Now().Format("20060102-150405"), hex.EncodeToString(b[:]))
}

// DefaultTitle derives a sidebar title from the first prompt (max 24 runes).
func DefaultTitle(prompt string) string {
	p := strings.TrimSpace(prompt)
	if p == "" {
		return "New chat"
	}
	// Single line.
	p = strings.ReplaceAll(p, "\n", " ")
	p = strings.Join(strings.Fields(p), " ")
	r := []rune(p)
	if len(r) > 24 {
		return string(r[:24]) + "…"
	}
	return p
}

// Create makes a new empty session.
func (s *Store) Create(title string) (*Session, error) {
	if strings.TrimSpace(title) == "" {
		title = "New chat"
	}
	now := time.Now()
	cacheID, _ := llm.NewCacheSessionID()
	sess := &Session{
		ID:             newID(),
		Title:          title,
		CreatedAt:      now,
		UpdatedAt:      now,
		Messages:       []llm.Message{},
		CacheSessionID: cacheID,
	}
	if err := s.Save(sess); err != nil {
		return nil, err
	}
	return sess, nil
}

// Save persists a session (creates dir on demand).
func (s *Store) Save(sess *Session) error {
	if sess == nil {
		return fmt.Errorf("nil session")
	}
	if err := ValidateID(sess.ID); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureDir(); err != nil {
		return err
	}
	p, err := s.path(sess.ID)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(sess, "", "  ")
	if err != nil {
		return err
	}
	return s.writeAtomic(p, data)
}

func (s *Store) writeAtomic(p string, data []byte) error {
	tmp, err := os.CreateTemp(s.dir, filepath.Base(p)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	// Same-dir rename: atomic on POSIX/Windows, no temp elsewhere (constitution Art 5).
	return os.Rename(tmpName, p)
}

// Get loads one session. Missing file => not-found error.
func (s *Store) Get(id string) (*Session, error) {
	p, err := s.path(id)
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	data, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("session %q not found", id)
		}
		return nil, err
	}
	var sess Session
	if err := json.Unmarshal(data, &sess); err != nil {
		return nil, fmt.Errorf("decode session %q: %w", id, err)
	}
	if sess.Messages == nil {
		sess.Messages = []llm.Message{}
	}
	markLegacyToolImages(sess.Messages)
	return &sess, nil
}

// Older transcripts lack the internal flag and omit image bytes. Only infer
// the marker directly after tool results, never from prompt text alone.
func markLegacyToolImages(messages []llm.Message) {
	for i, m := range messages {
		if i > 0 && messages[i-1].Role == "tool" && m.Role == "user" &&
			m.Content == llm.ToolImagePrompt && len(m.Attachments) == 0 {
			messages[i].Internal = true
		}
	}
}

// A marker beside the transcript keeps in-flight chat saves from undoing a pin.
func (s *Store) SetPinned(id string, pinned bool) error {
	p, err := s.path(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := os.Stat(p); err != nil {
		return err
	}
	if pinned {
		return s.writeAtomic(p+".pinned", nil)
	}
	if err := os.Remove(p + ".pinned"); !os.IsNotExist(err) {
		return err
	}
	return nil
}

var ErrPinned = errors.New("unpin this chat before deleting it")

func checkPin(p string) error {
	_, err := os.Lstat(p + ".pinned")
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return ErrPinned
}

// CheckUnpinned guards workspace cleanup before deletion.
func (s *Store) CheckUnpinned(id string) error {
	p, err := s.path(id)
	if err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return checkPin(p)
}

// List returns pinned sessions first, newest first within each group. Missing dir => empty list, no error.
func (s *Store) List() ([]Summary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []Summary{}, nil
		}
		return nil, err
	}
	out := []Summary{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".json")
		if err := ValidateID(id); err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.dir, e.Name()))
		if err != nil {
			continue
		}
		var sess Session
		if err := json.Unmarshal(data, &sess); err != nil {
			continue
		}
		pinErr := checkPin(filepath.Join(s.dir, e.Name()))
		if pinErr != nil && pinErr != ErrPinned {
			return nil, pinErr
		}
		out = append(out, Summary{
			Pinned:       pinErr == ErrPinned,
			ID:           sess.ID,
			Title:        sess.Title,
			CreatedAt:    sess.CreatedAt,
			UpdatedAt:    sess.UpdatedAt,
			MessageCount: len(sess.Messages),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Pinned != out[j].Pinned {
			return out[i].Pinned
		}
		if out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].ID > out[j].ID
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}

// Delete removes one session. Missing file is not an error (idempotent).
func (s *Store) Delete(id string) error {
	p, err := s.path(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := checkPin(p); err != nil {
		return err
	}
	if err := os.Remove(p + ".branches"); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Rename changes the sidebar title.
func (s *Store) Rename(id, title string) (*Session, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, fmt.Errorf("title is required")
	}
	if len([]rune(title)) > 80 {
		title = string([]rune(title)[:80])
	}
	sess, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	sess.Title = title
	sess.UpdatedAt = time.Now()
	if err := s.Save(sess); err != nil {
		return nil, err
	}
	return sess, nil
}

// Touch updates UpdatedAt without changing content (used after chat turns).
func Touch(sess *Session) {
	sess.UpdatedAt = time.Now()
}
