package server

import (
	"errors"
	"net"
	"net/http"
	"net/url"

	"github.com/DemonGiggle/qwork/internal/update"
)

func localUpdateRequest(r *http.Request) bool {
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(peer).IsLoopback() {
		return false
	}
	host := (&url.URL{Host: r.Host}).Hostname()
	if host != "localhost" && !net.ParseIP(host).IsLoopback() {
		return false
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return false
	}
	scheme := "http://"
	if r.TLS != nil {
		scheme = "https://"
	}
	origin := r.Header.Get("Origin")
	return origin == scheme+r.Host || (origin == "" && r.Method != http.MethodPost)
}

func (s *Server) handleUpdate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !localUpdateRequest(r) {
		writeErr(w, 403, errors.New("updates require a local same-origin request"))
		return
	}
	var status update.Status
	var err error
	if r.Method != http.MethodPost {
		status, err = s.updates.Status()
	} else {
		status, err = s.updates.Execute(r.Context(), r.URL.Path == "/api/update/install")
	}
	if err != nil {
		code := http.StatusBadGateway
		if errors.Is(err, update.ErrBusy) {
			code = http.StatusConflict
		}
		writeErr(w, code, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}
