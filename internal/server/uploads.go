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
	"github.com/DemonGiggle/qwork/internal/vault"
)

const (
	maxFiles       = 16
	maxPromptBytes = 4 << 20
)

// statusError lets a parser callback supply the HTTP status for a failure.
type statusError struct {
	code int
	err  error
}

func (e *statusError) Error() string { return e.err.Error() }
func (e *statusError) Unwrap() error { return e.err }

func (s *Server) readChatMessage(w http.ResponseWriter, r *http.Request, sessionTools *tools.Registry) (llm.Message, func(bool), error) {
	return s.readUserMessage(w, r, func() (*tools.Registry, error) { return sessionTools, nil }, nil)
}

// readUserMessage parses one user message from JSON or multipart form data.
// The returned cleanup releases the workspace handle and removes the new
// batch unless its message was saved. File bodies stream directly into the
// target workspace; openTools runs on the first file, after every text
// field, so callers can finish resolving their destination (for example a
// follow-up branch) before any file is written. Text fields must precede
// the file parts. A nil onField rejects unknown text fields.
func (s *Server) readUserMessage(w http.ResponseWriter, r *http.Request, openTools func() (*tools.Registry, error), onField func(name, value string) error) (llm.Message, func(bool), error) {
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

	reader, err := r.MultipartReader()
	if err != nil {
		return msg, nil, err
	}
	var root *os.Root
	batch := path.Join("uploads", rand.Text())
	created := false
	seenFiles := false
	cleanup := func(saved bool) {
		if created && !saved {
			if err := root.RemoveAll(batch); err != nil {
				s.log.Storef("remove incomplete upload %s: %v", batch, err)
			}
		}
		if root != nil {
			root.Close()
		}
	}
	ready := false
	defer func() {
		if !ready {
			cleanup(false)
		}
	}()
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
			if seenFiles {
				return msg, nil, fmt.Errorf("prompt must precede files")
			}
			data, err := io.ReadAll(io.LimitReader(part, maxPromptBytes+1))
			if err != nil {
				return msg, nil, err
			}
			if len(data) > maxPromptBytes {
				return msg, nil, &http.MaxBytesError{Limit: maxPromptBytes}
			}
			msg.Content = string(data)
			if onField != nil {
				if err := onField("prompt", msg.Content); err != nil {
					return msg, nil, err
				}
			}
		case "files":
			name := part.FileName()
			if !vault.Valid(name) || !filepath.IsLocal(name) || strings.Contains(name, "/") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
				return msg, nil, fmt.Errorf("unsupported attachment filename %q", name)
			}
			if len(msg.Attachments) >= maxFiles {
				return msg, nil, fmt.Errorf("attach at most %d files", maxFiles)
			}
			seenFiles = true
			if root == nil {
				reg, err := openTools()
				if err != nil {
					return msg, nil, err
				}
				root, err = reg.OpenWorkspace()
				if err != nil {
					return msg, nil, err
				}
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
			_, copyErr := io.Copy(file, part)
			closeErr := file.Close()
			if copyErr != nil {
				return msg, nil, copyErr
			}
			if closeErr != nil {
				return msg, nil, closeErr
			}
			msg.Attachments = append(msg.Attachments, stored)
		default:
			name := part.FormName()
			if onField == nil {
				return msg, nil, fmt.Errorf("unknown multipart field %q", name)
			}
			if seenFiles {
				return msg, nil, fmt.Errorf("field %q must precede files", name)
			}
			data, err := io.ReadAll(io.LimitReader(part, maxPromptBytes+1))
			if err != nil {
				return msg, nil, err
			}
			if len(data) > maxPromptBytes {
				return msg, nil, &http.MaxBytesError{Limit: maxPromptBytes}
			}
			if err := onField(name, string(data)); err != nil {
				return msg, nil, err
			}
		}
	}
	if strings.TrimSpace(msg.Content) == "" && len(msg.Attachments) == 0 {
		return msg, nil, fmt.Errorf("add a prompt or attach a file")
	}
	ready = true
	return msg, cleanup, nil
}
