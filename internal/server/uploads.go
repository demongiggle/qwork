package server

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/DemonGiggle/qwork/internal/llm"
	"github.com/DemonGiggle/qwork/internal/tools"
)

const (
	maxUploadBytes = 32 << 20
	maxFiles       = 16
	maxPromptBytes = 4 << 20
)

// cleanup releases the workspace handle and removes the new batch unless its
// session message was saved. File bodies stream directly into the session workspace.
func (s *Server) readChatMessage(w http.ResponseWriter, r *http.Request, sessionTools *tools.Registry) (llm.Message, func(bool), error) {
	msg := llm.Message{Role: "user"}
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
		var body chatRequest
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPromptBytes))
		if err == nil {
			err = json.Unmarshal(data, &body)
		}
		if err != nil {
			return msg, nil, fmt.Errorf("bad JSON: %w", err)
		}
		if strings.TrimSpace(body.Prompt) == "" {
			return msg, nil, fmt.Errorf("prompt is required")
		}
		msg.Content = body.Prompt
		return msg, func(bool) {}, nil
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes+maxPromptBytes+(128<<10))
	reader, err := r.MultipartReader()
	if err != nil {
		return msg, nil, err
	}
	root, err := sessionTools.OpenWorkspace()
	if err != nil {
		return msg, nil, err
	}
	batch := path.Join("uploads", rand.Text())
	created := false
	cleanup := func(saved bool) {
		if created && !saved {
			if err := root.RemoveAll(batch); err != nil {
				s.log.Storef("remove incomplete upload %s: %v", batch, err)
			}
		}
		root.Close()
	}
	ready := false
	defer func() {
		if !ready {
			cleanup(false)
		}
	}()
	remaining := int64(maxUploadBytes)
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return msg, nil, err
		}
		switch part.FormName() {
		case "prompt":
			data, err := io.ReadAll(io.LimitReader(part, maxPromptBytes+1))
			if err != nil {
				return msg, nil, err
			}
			if len(data) > maxPromptBytes {
				return msg, nil, &http.MaxBytesError{Limit: maxPromptBytes}
			}
			msg.Content = string(data)
		case "files":
			name := part.FileName()
			if !filepath.IsLocal(name) || name == "." || strings.ContainsAny(name, `/\:<>"|?*`) || strings.IndexFunc(name, unicode.IsControl) >= 0 || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
				return msg, nil, fmt.Errorf("unsupported attachment filename %q", name)
			}
			if len(msg.Attachments) >= maxFiles {
				return msg, nil, fmt.Errorf("attach at most %d files", maxFiles)
			}
			if !created {
				if err := root.MkdirAll("uploads", 0o700); err != nil {
					return msg, nil, err
				}
				if err := root.Mkdir(batch, 0o700); err != nil {
					return msg, nil, err
				}
				created = true
			}
			dir := path.Join(batch, fmt.Sprint(len(msg.Attachments)+1))
			if err := root.Mkdir(dir, 0o700); err != nil {
				return msg, nil, err
			}
			stored := path.Join(dir, name)
			file, err := root.OpenFile(stored, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return msg, nil, err
			}
			n, copyErr := io.Copy(file, io.LimitReader(part, remaining+1))
			closeErr := file.Close()
			if copyErr != nil {
				return msg, nil, copyErr
			}
			if closeErr != nil {
				return msg, nil, closeErr
			}
			remaining -= n
			if remaining < 0 {
				return msg, nil, fmt.Errorf("attachments exceed 32 MiB: %w", &http.MaxBytesError{Limit: maxUploadBytes})
			}
			msg.Attachments = append(msg.Attachments, stored)
		default:
			return msg, nil, fmt.Errorf("unknown multipart field %q", part.FormName())
		}
	}
	if strings.TrimSpace(msg.Content) == "" && len(msg.Attachments) == 0 {
		return msg, nil, fmt.Errorf("add a prompt or attach a file")
	}
	ready = true
	return msg, cleanup, nil
}
