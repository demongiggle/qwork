package vault

import (
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"time"
	"unicode/utf8"
)

// Artifact owns its revisions independently of the working file's history.
// Token guards all edits, including metadata changes and restoring older versions.
type Artifact struct {
	ID, Title, Description, Current, Token string
	Updated                                time.Time
	Versions                               []ArtifactVersion
}

type ArtifactVersion struct {
	Revision, Change, Source string
	SourceRevision           string `json:",omitempty"`
}

var ErrInvalid = errors.New("invalid artifact")

func metadata(title, description string) (string, string, error) {
	title, description = strings.TrimSpace(title), strings.TrimSpace(description)
	if title == "" || description == "" || utf8.RuneCountInString(title) > 160 || utf8.RuneCountInString(description) > 2000 {
		return "", "", fmt.Errorf("%w: provide a title (up to 160 characters) and description (up to 2000)", ErrInvalid)
	}
	return title, description, nil
}

func (v *Store) editArtifact(key, expected string, fn func(*Catalog, *Artifact) error) (Artifact, error) {
	var a Artifact
	_, err := v.transact(func(c *Catalog) error {
		if key == "" {
			a.ID = id()
		} else {
			var ok bool
			a, ok = c.Artifacts[key]
			if !ok {
				return os.ErrNotExist
			}
			if expected != a.Token {
				return ErrConflict
			}
		}
		a.Updated = time.Now().UTC()
		a.Token = id()
		if err := fn(c, &a); err != nil {
			return err
		}
		c.Artifacts[a.ID] = a
		return nil
	})
	return a, err
}

// CreateArtifact accepts an empty scope for a historical checkpoint. A live
// follow-up may still be using the exact revision inherited from its parent.
func (v *Store) CreateArtifact(source, scope, title, description string) (Artifact, error) {
	title, description, err := metadata(title, description)
	if err != nil {
		return Artifact{}, err
	}
	return v.editArtifact("", "", func(c *Catalog, a *Artifact) error {
		a.Title, a.Description = title, description
		if err := a.appendVersion(c, source, "Initial version"); err != nil {
			return err
		}
		if scope != "" {
			if c.Snapshots[c.Heads[scope]].Files[c.Revisions[source].Path] != source {
				return ErrConflict
			}
			a.Versions[0].Source = scope
		}
		return nil
	})
}

func (a *Artifact) appendVersion(c *Catalog, source, change string) error {
	r, ok := c.Revisions[source]
	if !ok || r.Scope == "tools" || r.Scope == "vault" {
		return os.ErrNotExist
	}
	r.Path = path.Base(r.Path)
	change = strings.TrimSpace(change)
	if change == "" || utf8.RuneCountInString(change) > 500 {
		return fmt.Errorf("%w: describe the change in 1 to 500 characters", ErrInvalid)
	}
	if current, ok := c.Revisions[a.Current]; ok && current.Hash == r.Hash && current.Executable == r.Executable && current.Path == r.Path {
		return fmt.Errorf("%w: this file already matches the current version", ErrInvalid)
	}
	// Share immutable bytes, never the workspace revision or its mutable head.
	r.ID, r.Artifact, r.Parent, r.Created = id(), a.ID, a.Current, a.Updated
	a.Versions = append(a.Versions, ArtifactVersion{Revision: r.ID, Change: change, Source: r.Scope, SourceRevision: source})
	r.Scope = "vault"
	c.Revisions[r.ID] = r
	a.Current = r.ID
	return nil
}

func (v *Store) AddVersion(key, expected, source, change string) (Artifact, error) {
	if key == "" {
		return Artifact{}, os.ErrNotExist
	}
	return v.editArtifact(key, expected, func(c *Catalog, a *Artifact) error {
		return a.appendVersion(c, source, change)
	})
}

func (v *Store) EditDetails(key, expected, title, description string) (Artifact, error) {
	if key == "" {
		return Artifact{}, os.ErrNotExist
	}
	return v.editArtifact(key, expected, func(_ *Catalog, a *Artifact) error {
		var err error
		a.Title, a.Description, err = metadata(title, description)
		return err
	})
}

func (v *Store) RestoreVersion(key, expected, revision string) (Artifact, error) {
	if key == "" {
		return Artifact{}, os.ErrNotExist
	}
	return v.editArtifact(key, expected, func(c *Catalog, a *Artifact) error {
		r, ok := c.Revisions[revision]
		if !ok || r.Artifact != key || r.Scope != "vault" {
			return os.ErrNotExist
		}
		a.Current = revision
		return nil
	})
}
