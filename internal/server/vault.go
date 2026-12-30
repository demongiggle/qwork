package server

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/DemonGiggle/qwork/internal/agent"
	"github.com/DemonGiggle/qwork/internal/llm"
	"github.com/DemonGiggle/qwork/internal/sessions"
	"github.com/DemonGiggle/qwork/internal/tools"
	"github.com/DemonGiggle/qwork/internal/vault"
)

func (s *Server) branchRoot(id string) string {
	return filepath.Join(filepath.Dir(s.store.Dir()), "branches", id)
}

func (s *Server) mainDir(id string) string { return filepath.Join(s.tools.WorkspaceDir(), id) }

func (s *Server) migrateVault() error {
	if _, e := s.syncTools(nil); e != nil {
		return e
	}
	rows, e := s.store.List()
	if e != nil {
		return e
	}
	for _, row := range rows {
		if e = s.migrateSession(row.ID); e != nil {
			return e
		}
	}
	return nil
}

func (s *Server) migrateSession(id string) error {
	l, e := s.vault.Lease("session/"+id, false)
	if e != nil {
		return nil
	}
	defer l.Close()
	reg, e := s.tools.ForSession(id)
	if e != nil {
		return e
	}
	if _, e = s.vault.Capture(id, reg.WorkspaceDir(), "scan"); e != nil {
		return e
	}
	return s.scanBranches(id, "scan")

}

// Legacy transcripts stay byte-for-byte unchanged during migration.
func baseline(c vault.Catalog, id string) string {
	key := c.Heads[id]
	for range len(c.Snapshots) {
		snap := c.Snapshots[key]
		if snap.Parent == "" {
			return key
		}
		key = snap.Parent
	}
	return ""
}

func (s *Server) bindLegacy(sess *sessions.Session) error {
	var base string
	for i, m := range sess.Messages {
		if m.Snapshot == "" && (m.Role == "assistant" || len(m.Attachments) > 0) {
			if base == "" {
				c, e := s.vault.Read()
				if e != nil {
					return e
				}
				base = baseline(c, sess.ID)
			}
			sess.Messages[i].Snapshot = base
		}
	}
	return nil
}

func (s *Server) branchTools(sess *sessions.Session, b sessions.Branch, all []sessions.Branch) (*tools.Registry, error) {
	if sessions.ValidateID(b.ID) != nil {
		return nil, errors.New("invalid branch")
	}
	scope := sess.ID + "/" + b.ID
	c, e := s.vault.Read()
	if e != nil {
		return nil, e
	}
	if c.Heads[scope] == "" {
		var base string
		if b.Kind == sessions.BranchKindEdit {
			sourceScope := sess.ID
			sourceDir := s.mainDir(sess.ID)
			if b.ParentID != "" {
				sourceScope = sess.ID + "/" + b.ParentID
				sourceDir = filepath.Join(s.branchRoot(sess.ID), "workspace", b.ParentID)
			} else if reg, err := s.tools.ForSession(sess.ID); err == nil {
				sourceDir = reg.WorkspaceDir()
			}
			// Keep workspace files as-is: snapshot the source thread's current
			// working directory when idle, or reuse its latest committed head if active.
			if runLease, err := s.vault.Lease("run/"+sourceScope, false); err == nil {
				snap, capErr := s.vault.Capture(sourceScope, sourceDir, "scan")
				runLease.Close()
				if capErr == nil {
					base = snap.ID
				}
			}
			if base == "" {
				base = c.Heads[sourceScope]
			}
		} else if b.ParentID == "" {
			base = sess.Messages[b.Index].Snapshot
		} else {
			for _, parent := range all {
				if parent.ID == b.ParentID {
					base = parent.Turns[b.Index].Snapshot
				}
			}
		}
		if base == "" {
			base = baseline(c, sess.ID)
			if base == "" {
				reg, e := s.tools.ForSession(sess.ID)
				if e != nil {
					return nil, e
				}
				snap, e := s.vault.Capture(sess.ID, reg.WorkspaceDir(), "scan")
				if e != nil {
					return nil, e
				}
				base = snap.ID
			}
		}
		if e = s.vault.Fork(scope, base, filepath.Join(s.branchRoot(sess.ID), "workspace", b.ID)); e != nil {
			return nil, e
		}
	}
	return s.tools.Branch(s.branchRoot(sess.ID), b.ID)
}

func (s *Server) removeTrees(id string) error {
	reg, e := s.tools.ForSession(id)
	if e != nil {
		return e
	}
	if _, e = s.vault.Capture(id, reg.WorkspaceDir(), "delete"); e != nil {
		return e
	}
	if e = s.scanBranches(id, "delete"); e != nil {
		return e
	}
	if _, e = s.syncTools(nil); e != nil {
		return e
	}
	if e = os.RemoveAll(s.branchRoot(id)); e != nil {
		return e
	}
	return s.tools.RemoveSession(id)
}

func (s *Server) finishMain(sess *sessions.Session, ag *agent.Agent, runErr error) ([]llm.Message, error) {
	kind := "reply"
	if runErr != nil {
		kind = "interrupted"
	}
	snap, e := s.vault.Capture(sess.ID, s.mainDir(sess.ID), kind)
	if e != nil {
		return nil, e
	}
	msgs := withoutLeadingSystem(ag.Messages())
	for i := len(sess.Messages); i < len(msgs); i++ {
		if msgs[i].Snapshot == "" {
			msgs[i].Snapshot = snap.ID
		}
	}
	return msgs, nil
}

func (s *Server) prepareTurn(scope string, r *tools.Registry) (func(), error) {
	cleanup, e := r.PinTools(s.vault)
	if e != nil {
		return nil, e
	}
	r.EnableArtifacts(s.vault, scope)
	r.OnMutation = func(kind string) (string, error) {
		snap, e := s.vault.Capture(scope, r.WorkspaceDir(), kind)
		if e == nil && kind == "shell" {
			_, e = s.syncTools(nil)
		}
		return snap.ID, e
	}
	return cleanup, nil
}

func (s *Server) syncTools(fn func() error) (vault.Snapshot, error) {
	return tools.SyncTools(s.vault, s.tools.ToolsDir(), fn)
}

func (s *Server) scanBranches(id, kind string) error {
	parent := filepath.Join(s.branchRoot(id), "workspace")
	entries, e := os.ReadDir(parent)
	if e != nil && !os.IsNotExist(e) {
		return e
	}
	for _, entry := range entries {
		if kind == "scan" && strings.HasPrefix(entry.Name(), ".fork-") {
			continue
		}
		if !entry.IsDir() {
			return errors.New("unexpected branch entry")
		}
		if _, e = s.vault.Capture(id+"/"+entry.Name(), filepath.Join(parent, entry.Name()), kind); e != nil {
			return e
		}
	}
	return nil
}
