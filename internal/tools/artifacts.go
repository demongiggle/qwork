package tools

import (
	"errors"
	"fmt"

	"github.com/DemonGiggle/qwork/internal/llm"
	"github.com/DemonGiggle/qwork/internal/vault"
)

// Only a web turn has a private chat or follow-up scope.
func (r *Registry) EnableArtifacts(store *vault.Store, scope string) {
	r.artifacts = &artifactPublisher{store, scope}
}

type artifactPublisher struct {
	store *vault.Store
	scope string
}

func artifactSchemas() []llm.Tool {
	return []llm.Tool{
		{Name: "create_artifact", Description: "Save a finished deliverable from this chat in the user's Vault. Give it a specific human-readable title and explain its purpose and contents. Use for requested outputs, never for scratch files, credentials, or unrequested copies of uploads. To revise a saved deliverable use save_artifact_version.", Parameters: map[string]any{
			"type": "object", "properties": map[string]any{
				"path":        strParam("Existing file relative to this chat's working directory."),
				"title":       strParam("Short descriptive title, up to 160 characters."),
				"description": strParam("What this deliverable contains and how to use it, up to 2000 characters."),
			}, "required": []string{"path", "title", "description"},
		}},
		{Name: "save_artifact_version", Description: "Save a revised deliverable for an artifact created in this chat. Use the artifact_id and token returned by the last save. Preserve the user's title and description.", Parameters: map[string]any{
			"type": "object", "properties": map[string]any{
				"path":        strParam("Existing revised file relative to this chat's working directory."),
				"artifact_id": strParam("Artifact ID from the previous save."),
				"token":       strParam("Token from the previous save."),
				"change":      strParam("Describe what changed in this version, up to 500 characters."),
			}, "required": []string{"path", "artifact_id", "token", "change"},
		}},
	}
}

func (r *Registry) saveArtifact(name string, arg func(string) string) (string, error) {
	p := r.artifacts
	path := arg("path")
	if p == nil || !vault.Valid(path) {
		return "", errors.New("choose a relative file path in this chat")
	}
	snap, err := p.store.Capture(p.scope, r.WorkspaceDir(), "scan")
	if err != nil {
		return "", err
	}
	source := snap.Files[path]
	if source == "" {
		return "", errors.New("file not found in this chat")
	}
	var item vault.Artifact
	if name == "create_artifact" {
		item, err = p.store.CreateArtifact(source, p.scope, arg("title"), arg("description"))
	} else {
		c, e := p.store.Read()
		if e != nil {
			return "", e
		}
		previous := c.Artifacts[arg("artifact_id")]
		if len(previous.Versions) == 0 || previous.Versions[0].Source != p.scope {
			return "", errors.New("choose an artifact created in this chat")
		}
		item, err = p.store.AddVersion(previous.ID, arg("token"), source, arg("change"))
	}
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Saved to Vault as version %d. artifact_id=%s token=%s", len(item.Versions), item.ID, item.Token), nil
}
