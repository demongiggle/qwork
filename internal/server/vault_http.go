package server

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/DemonGiggle/qwork/internal/sessions"
	"github.com/DemonGiggle/qwork/internal/tools"
	"github.com/DemonGiggle/qwork/internal/vault"
)

func (s *Server) vaultRoutes() {
	s.mux.HandleFunc("/vault.js", s.serveFile("web/vault.js", "text/javascript; charset=utf-8"))
	for _, route := range []string{
		"GET /api/vault",
		"GET /api/vault/tools",
		"GET /api/vault/snapshots/{snapshot}",
		"GET /api/vault/snapshots/{snapshot}/{mode}/{path...}",
		"GET /api/vault/revisions/{revision}/{mode}",
		"POST /api/vault/scan",
		"POST /api/vault/restore",
		"POST /api/vault/artifacts",
		"POST /api/vault/artifacts/{artifact}/details",
		"POST /api/vault/artifacts/{artifact}/versions",
		"POST /api/vault/artifacts/{artifact}/restore",
		"DELETE /api/vault/history/{history}",
		"POST /api/vault/tools",
		"DELETE /api/vault/artifacts/{artifact}",
	} {
		s.mux.HandleFunc(route, s.handleVault)
	}
}

func (s *Server) handleVault(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == "DELETE" || r.Method == "POST" {
		if r.Header.Get("Origin") != "" && !localUIRequest(r) {
			writeErr(w, 403, errors.New("local requests only"))
			return
		}
		if r.Method == "POST" && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			writeErr(w, 415, errors.New("expected JSON"))
			return
		}
		var e error
		if r.Method == "DELETE" {
			if key := r.PathValue("history"); key != "" {
				e = s.vault.Delete(key)
			} else {
				e = s.vault.DeleteArtifact(r.PathValue("artifact"), r.URL.Query().Get("expected"))
			}
		} else {
			var in struct {
				Scope, Revision, Path, Expected, Snapshot string
				Title, Description, Change                string
			}
			if e = json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&in); e != nil {
				writeErr(w, 400, e)
				return
			}
			key := r.PathValue("artifact")
			var item vault.Artifact
			switch r.Pattern {
			case "POST /api/vault/artifacts":
				item, e = s.vault.CreateArtifact(in.Revision, in.Scope, in.Title, in.Description)
			case "POST /api/vault/artifacts/{artifact}/details":
				item, e = s.vault.EditDetails(key, in.Expected, in.Title, in.Description)
			case "POST /api/vault/artifacts/{artifact}/versions":
				item, e = s.vault.AddVersion(key, in.Expected, in.Revision, in.Change)
			case "POST /api/vault/artifacts/{artifact}/restore":
				item, e = s.vault.RestoreVersion(key, in.Expected, in.Revision)
			case "POST /api/vault/tools":
				e = s.tools.RestoreTool(s.vault, in.Path, in.Snapshot, in.Expected)
			case "POST /api/vault/scan", "POST /api/vault/restore":
				var snap vault.Snapshot
				snap, e = s.withChatFiles(in.Scope, func(dir string) (vault.Snapshot, error) {
					if r.URL.Path == "/api/vault/scan" {
						return s.vault.Capture(in.Scope, dir, "scan")
					}
					return s.vault.Restore(in.Scope, dir, in.Revision, in.Path, in.Expected)
				})
				if e == nil {
					writeJSON(w, 200, snap)
					return
				}
			}
			if e == nil && item.ID != "" {
				writeJSON(w, 200, item)
				return
			}
		}
		if e != nil {
			code := 500
			if errors.Is(e, vault.ErrConflict) {
				code = 409
			} else if errors.Is(e, vault.ErrInvalid) {
				code = 400
			} else if os.IsNotExist(e) {
				code = 404
			}
			writeErr(w, code, e)
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	if r.Pattern == "GET /api/vault/tools" {
		if _, err := s.syncTools(nil); err != nil {
			writeErr(w, 500, err)
			return
		}
	}
	c, e := s.vault.Read()
	if e != nil {
		writeErr(w, 500, e)
		return
	}
	if r.Pattern == "GET /api/vault/tools" {
		histories, err := tools.ToolHistories(s.vault, c)
		if err != nil {
			writeErr(w, 500, err)
			return
		}
		writeJSON(w, 200, struct {
			Head  string
			Tools map[string]*tools.ToolHistory
		}{c.Heads["tools"], histories})
		return
	}
	if r.URL.Path == "/api/vault" {
		writeJSON(w, 200, struct {
			vault.Catalog
			PendingVersions map[string]string
		}{c, c.PendingVersions()})
		return
	}
	rev := r.PathValue("revision")
	if key := r.PathValue("snapshot"); key != "" {
		snap, ok := c.Snapshots[key]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if r.PathValue("mode") == "" {
			writeJSON(w, 200, snap)
			return
		}
		rev = snap.Files[r.PathValue("path")]
	}
	item, ok := c.Revisions[rev]
	if !ok {
		http.NotFound(w, r)
		return
	}
	f, e := s.vault.Open(item)
	if e != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	name := path.Base(item.Path)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	switch r.PathValue("mode") {
	case "media":
		typ := mediaTypes[strings.ToLower(path.Ext(name))]
		if typ == "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", typ)
	case "files":
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	default:
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, name, item.Created, f)
}

func (s *Server) withChatFiles(scope string, fn func(string) (vault.Snapshot, error)) (vault.Snapshot, error) {
	var empty vault.Snapshot
	id, branch, fork := strings.Cut(scope, "/")
	if sessions.ValidateID(id) != nil || fork && sessions.ValidateID(branch) != nil {
		return empty, os.ErrNotExist
	}
	lease, e := s.vault.Lease("session/"+id, false, true)
	if e != nil {
		return empty, vault.ErrConflict
	}
	defer lease.Close()
	run, e := s.vault.Lease("run/"+scope, false)
	if e != nil {
		return empty, vault.ErrConflict
	}
	defer run.Close()
	if _, e = s.store.Get(id); e != nil {
		return empty, os.ErrNotExist
	}
	dir := s.mainDir(id)
	if fork {
		rows, e := s.store.Branches(id)
		if e != nil {
			return empty, e
		}
		found := false
		for _, b := range rows {
			if b.ID == branch {
				found = true
			}
		}
		if !found {
			return empty, os.ErrNotExist
		}
		dir = filepath.Join(s.branchRoot(id), "workspace", branch)
	}
	info, e := os.Lstat(dir)
	if e != nil || !info.IsDir() {
		return empty, os.ErrNotExist
	}
	return fn(dir)
}
