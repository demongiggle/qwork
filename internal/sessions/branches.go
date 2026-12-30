package sessions

import (
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/DemonGiggle/qwork/internal/llm"
)

const (
	BranchKindFollowUp = ""
	BranchKindEdit     = "edit"
)

// ParentID is empty for a fork of the main conversation. Index is the
// zero-based message in main or the turn in ParentID. Both are append-only.
// Kind is empty for a follow-up after an assistant reply, or "edit" for a
// prompt edit replacing the user prompt/turn at Index.
type Branch struct {
	ID         string          `json:"id"`
	ParentID   string          `json:"parent_id"`
	Kind       string          `json:"kind,omitempty"`
	Index      int             `json:"index"`
	Selection  string          `json:"selection,omitempty"`
	CreatedAt  time.Time       `json:"created_at"`
	Turns      []BranchTurn    `json:"turns"`
	Compaction *llm.Compaction `json:"compaction,omitempty"`
}

type BranchTurn struct {
	Snapshot string        `json:"snapshot,omitempty"`
	Question string        `json:"question"`
	Answer   string        `json:"answer"`
	Messages []llm.Message `json:"messages,omitempty"`
}

var ErrBranchChanged = errors.New("follow-up changed; reload before continuing")

// Sidecars keep branches out of the sidebar and independent of main chat saves.
func (s *Store) readBranches(path string) ([]Branch, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path + ".branches")
	if os.IsNotExist(err) {
		return []Branch{}, nil
	}
	if err != nil {
		return nil, err
	}
	var branches []Branch
	if err := json.Unmarshal(data, &branches); err != nil {
		return nil, err
	}
	for _, branch := range branches {
		for _, turn := range branch.Turns {
			markLegacyToolImages(turn.Messages)
		}
	}
	return branches, nil
}

func (s *Store) Branches(id string) ([]Branch, error) {
	path, err := s.path(id)
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.readBranches(path)
}

// BeginBranchTurn persists the question before streaming. A missing answer
// records an interrupted turn and never triggers an automatic resubmission.
func (s *Store) BeginBranchTurn(id string, b Branch, prompt string) (Branch, error) {
	path, err := s.path(id)
	if err != nil {
		return Branch{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.readBranches(path)
	if err != nil {
		return Branch{}, err
	}
	if b.ID == "" {
		b.ID = newID()
		b.CreatedAt = time.Now().UTC()
		b.Compaction = b.Compaction.Clone()
		all = append(all, b)
	}
	for i := range all {
		if all[i].ID != b.ID {
			continue
		}
		if len(all[i].Turns) != len(b.Turns) {
			return Branch{}, ErrBranchChanged
		}
		all[i].Turns = append(all[i].Turns, BranchTurn{Question: prompt})
		return all[i], s.writeBranches(path, all)
	}
	return Branch{}, ErrBranchChanged
}

func (s *Store) FinishBranchTurn(id, branchID string, index int, answer string, messages []llm.Message, snapshot ...string) error {
	path, err := s.path(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.readBranches(path)
	if err != nil {
		return err
	}
	for i := range all {
		if all[i].ID == branchID && index >= 0 && index < len(all[i].Turns) && all[i].Turns[index].Answer == "" {
			all[i].Turns[index].Answer = answer
			if len(snapshot) > 0 {
				all[i].Turns[index].Snapshot = snapshot[0]
			}
			if len(messages) > 0 {
				all[i].Turns[index].Messages = append([]llm.Message(nil), messages...)
			}
			return s.writeBranches(path, all)
		}
	}
	return ErrBranchChanged
}

func (s *Store) SetBranchCompaction(id, branchID string, compaction *llm.Compaction) error {
	path, err := s.path(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.readBranches(path)
	if err != nil {
		return err
	}
	for i := range all {
		if all[i].ID == branchID {
			all[i].Compaction = compaction.Clone()
			return s.writeBranches(path, all)
		}
	}
	return ErrBranchChanged
}

func (s *Store) writeBranches(path string, all []Branch) error {
	data, err := json.Marshal(all)
	if err != nil {
		return err
	}
	return s.writeAtomic(path+".branches", data)
}
