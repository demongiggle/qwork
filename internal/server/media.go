package server

import (
	"compress/gzip"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"

	"github.com/DemonGiggle/qwork/internal/sessions"
)

// Only browser media types are served from workspace/<session-id>/.
// ServeContent also handles byte ranges for seeking in larger audio and video files.
var mediaTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".gif": "image/gif", ".webp": "image/webp", ".avif": "image/avif", ".svg": "image/svg+xml",
	".mp4": "video/mp4", ".m4v": "video/mp4", ".webm": "video/webm", ".ogv": "video/ogg",
	".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".wav": "audio/wav", ".ogg": "audio/ogg", ".flac": "audio/flac",
}

func (s *Server) handleSessionMedia(w http.ResponseWriter, r *http.Request, id, name string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := sessions.ValidateID(id); err != nil {
		http.NotFound(w, r)
		return
	}
	if _, err := s.store.Get(id); err != nil {
		http.NotFound(w, r)
		return
	}
	typ, ok := mediaTypes[strings.ToLower(path.Ext(name))]
	if !ok {
		http.NotFound(w, r)
		return
	}
	file, err := s.tools.OpenSessionWorkspaceFile(id, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", typ)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, name, info.ModTime(), file)
}

// handleSessionFile serves any regular file in workspace/<session-id>/ as a
// download. Chat links to generated files (reports, archives, documents, ...)
// land here: unlike media, every extension is allowed, but content is always
// forced to download as application/octet-stream with nosniff + sandbox, so a
// generated .html/.svg never executes inline in the chat origin.
func (s *Server) handleSessionFile(w http.ResponseWriter, r *http.Request, id, name string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := sessions.ValidateID(id); err != nil || name == "" {
		http.NotFound(w, r)
		return
	}
	if _, err := s.store.Get(id); err != nil {
		http.NotFound(w, r)
		return
	}
	file, err := s.tools.OpenSessionWorkspaceFile(id, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	base := path.Base(name)
	if cd := mime.FormatMediaType("attachment", map[string]string{"filename": base}); cd != "" {
		w.Header().Set("Content-Disposition", cd)
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, base, info.ModTime(), file)
}

func compressedScript(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		file, err := webFS.Open("web/vendor/" + name + ".gz")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer file.Close()
		if strings.HasSuffix(name, ".wasm") {
			w.Header().Set("Content-Type", "application/wasm")
		} else {
			setScriptPolicy(w, name)
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		}
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		w.Header().Set("Vary", "Accept-Encoding")
		if strings.Contains(", "+r.Header.Get("Accept-Encoding")+",", ", gzip,") {
			w.Header().Set("Content-Encoding", "gzip")
			io.Copy(w, file)
			return
		}
		plain, err := gzip.NewReader(file)
		if err != nil {
			http.Error(w, "Invalid embedded script", http.StatusInternalServerError)
			return
		}
		defer plain.Close()
		io.Copy(w, plain)
	}
}
