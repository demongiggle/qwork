package vault

import (
	"fmt"
	"path"
)

// sourceFile locates the working file behind a saved version. Older catalogs
// only stored the scope and basename. Require an unambiguous matching history.
func (c *Catalog) sourceFile(v ArtifactVersion) Revision {
	if v.SourceRevision != "" {
		return c.Revisions[v.SourceRevision]
	}
	saved := c.Revisions[v.Revision]
	var match Revision
	for _, r := range c.Revisions {
		if r.Scope != v.Source || r.Hash != saved.Hash || path.Base(r.Path) != saved.Path || r.Created.After(saved.Created) {
			continue
		}
		if match.ID != "" && match.Artifact != r.Artifact {
			return Revision{}
		}
		if match.ID == "" || r.Created.After(match.Created) {
			match = r
		}
	}
	return match
}

// PendingVersions reports newer working copies without changing the library.
// Match file identity as well as path so a deleted and recreated file is separate.
func (c *Catalog) PendingVersions() map[string]string {
	pending := map[string]string{}
	for key, a := range c.Artifacts {
		if len(a.Versions) == 0 {
			continue
		}
		last := a.Versions[len(a.Versions)-1]
		if last.Revision != a.Current {
			continue
		}
		source := c.sourceFile(last)
		head := c.Snapshots[c.Heads[last.Source]]
		r := c.Revisions[head.Files[source.Path]]
		saved := c.Revisions[a.Current]
		if source.ID == "" || r.Artifact != source.Artifact || !r.Created.After(saved.Created) || r.Hash == saved.Hash && r.Executable == saved.Executable {
			continue
		}
		pending[key] = r.ID
	}
	return pending
}

// Save only a completed turn's final edit. The prompt bounds the search, so
// prior edits, cancelled turns, and files changed outside the turn stay private.
func (c *Catalog) saveTurnVersions(reply Snapshot) error {
	var start Snapshot
	mutations := map[string]bool{}
	key := reply.Parent
	for range len(c.Snapshots) {
		s, ok := c.Snapshots[key]
		if !ok || s.Scope != reply.Scope {
			return nil
		}
		if s.Kind == "prompt" {
			start = s
			break
		}
		switch s.Kind {
		case "write", "edit", "shell", "generate_image", "generate_svg", "generate_docx", "edit_docx":
			prior := c.Snapshots[s.Parent]
			for name, rev := range s.Files {
				if prior.Files[name] != rev {
					mutations[rev] = true
				}
			}
		case "reply", "interrupted":
			return nil
		}
		key = s.Parent
	}
	if start.ID == "" || len(mutations) == 0 {
		return nil
	}
	pending := c.PendingVersions()
	counts := map[string]int{}
	for _, id := range pending {
		counts[id]++
	}
	for key, revision := range pending {
		a := c.Artifacts[key]
		r := c.Revisions[revision]
		if counts[revision] != 1 || !mutations[revision] || a.Updated.After(start.Created) || reply.Files[r.Path] != revision || r.Scope != reply.Scope {
			continue
		}
		before := c.Revisions[start.Files[r.Path]]
		if before.ID == "" || before.Hash == r.Hash && before.Executable == r.Executable {
			continue
		}
		a.Token, a.Updated = id(), reply.Created
		change := fmt.Sprintf("Updated %s in chat", path.Base(r.Path))
		if before.Size != r.Size {
			change += fmt.Sprintf(" (%d → %d bytes)", before.Size, r.Size)
		}
		if err := a.appendVersion(c, revision, change); err != nil {
			return err
		}
		c.Artifacts[key] = a
	}
	return nil
}
