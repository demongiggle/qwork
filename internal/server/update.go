package server

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/DemonGiggle/qwork/internal/update"
)

func (s *Server) RunAutomaticUpdates(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	s.updates.RunAutomatic(ctx, ticker.C, s.log.Serverf)
}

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
	} else if r.URL.Path == "/api/update/automatic" {
		var body struct {
			Automatic *bool `json:"automatic"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&body) != nil || body.Automatic == nil {
			writeErr(w, 400, errors.New("expected automatic update preference"))
			return
		}
		if err = s.updates.SetAutomatic(*body.Automatic); err == nil {
			status, err = s.updates.Status()
		}
	} else if r.URL.Path == "/api/update/channel" {
		var body struct {
			Channel string `json:"channel"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&body) != nil || (body.Channel != "stable" && body.Channel != "beta") {
			writeErr(w, 400, errors.New("expected update channel (stable or beta)"))
			return
		}
		if err = s.updates.SetBeta(body.Channel == "beta"); err == nil {
			status, err = s.updates.Status()
		}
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
