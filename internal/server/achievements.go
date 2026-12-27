package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"

	"github.com/DemonGiggle/qwork/internal/achievements"
)

func (s *Server) achievementRoutes() {
	s.mux.HandleFunc("/activity.js", s.serveFile("web/activity.js", "text/javascript; charset=utf-8"))
	s.mux.HandleFunc("/achievements.js", s.serveFile("web/achievements.js", "text/javascript; charset=utf-8"))
	s.mux.HandleFunc("/achievements.css", s.serveFile("web/achievements.css", "text/css; charset=utf-8"))
	store := achievements.New(filepath.Join(s.workRoot, ".qwork"))
	s.mux.HandleFunc("/api/achievements", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		var events []achievements.Event
		switch r.Method {
		case http.MethodGet:
		case http.MethodPost:
			if !localUIRequest(r) {
				http.Error(w, "local UI required", http.StatusForbidden)
				return
			}
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
			dec.DisallowUnknownFields()
			if dec.Decode(&events) != nil || len(events) == 0 || len(events) > 128 || dec.Decode(new(any)) != io.EOF {
				http.Error(w, "invalid events", http.StatusBadRequest)
				return
			}
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		v, err := store.Update(events)
		if errors.Is(err, achievements.ErrInvalid) {
			http.Error(w, "invalid events", http.StatusBadRequest)
			return
		}
		if err != nil {
			http.Error(w, "progress unavailable", http.StatusServiceUnavailable)
			return
		}
		writeJSON(w, http.StatusOK, v)
	})
}
