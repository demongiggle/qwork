package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/DemonGiggle/qwork/internal/previewenv"
)

const docxMIME = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
const maxPreviewDOCX = 64 << 20

// LibreOffice is optional. Never use a converter from an upload or the cwd.
func libreOfficePath() string {
	names := []string{"soffice", "libreoffice"}
	switch runtime.GOOS {
	case "darwin":
		names = append(names, "/Applications/LibreOffice.app/Contents/MacOS/soffice")
	case "windows":
		for _, key := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
			if dir := os.Getenv(key); dir != "" {
				names = append(names, filepath.Join(dir, "LibreOffice", "program", "soffice.com"), filepath.Join(dir, "LibreOffice", "program", "soffice.exe"))
			}
		}
	}
	if override := os.Getenv("QWORK_LIBREOFFICE"); override != "" {
		if !filepath.IsAbs(override) {
			return ""
		}
		names = []string{override}
	}
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil && filepath.IsAbs(path) {
			return path
		}
	}
	return ""
}

// Allow passive hyperlinks, but not external data sources, attached templates
// or linked images. LibreOffice also gets a fresh, locked-down profile.
func passiveRelationships(f *zip.File) bool {
	r, err := f.Open()
	if err != nil {
		return false
	}
	defer r.Close()
	dec := xml.NewDecoder(r)
	for {
		token, err := dec.Token()
		if err == io.EOF {
			return true
		}
		if err != nil {
			return false
		}
		e, ok := token.(xml.StartElement)
		if !ok || e.Name.Local != "Relationship" {
			continue
		}
		var kind, target, mode string
		for _, a := range e.Attr {
			switch a.Name.Local {
			case "Type":
				kind = a.Value
			case "Target":
				target = a.Value
			case "TargetMode":
				mode = a.Value
			}
		}
		u, err := url.Parse(target)
		if err != nil || strings.Contains(target, "\\") {
			return false
		}
		if mode == "External" {
			if !strings.HasSuffix(kind, "/hyperlink") || (u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "mailto") {
				return false
			}
		} else if u.IsAbs() || u.Host != "" || strings.HasPrefix(target, "//") {
			return false
		}
	}
}

func previewableDOCX(data []byte) bool {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) > 5000 || !bytes.HasPrefix(data, []byte("PK\x03\x04")) {
		return false
	}
	seen := map[string]bool{}
	remaining := uint64(192 << 20)
	for _, f := range z.File {
		name := strings.ToLower(f.Name)
		if seen[name] || f.Flags&1 != 0 || f.UncompressedSize64 > remaining || !filepath.IsLocal(name) || strings.ContainsAny(name, "\\:") ||
			strings.HasSuffix(name, ".bin") || strings.HasPrefix(name, "word/activex/") || strings.HasPrefix(name, "word/embeddings/") {
			return false
		}
		remaining -= f.UncompressedSize64
		seen[name] = true
		if strings.HasSuffix(name, ".rels") && (f.UncompressedSize64 > 2<<20 || !passiveRelationships(f)) {
			return false
		}
	}
	return seen["word/document.xml"] && seen["[content_types].xml"] && seen["_rels/.rels"]
}

const previewProfile = `<?xml version="1.0" encoding="UTF-8"?>
<oor:items xmlns:oor="http://openoffice.org/2001/registry">
<item oor:path="/org.openoffice.Office.Common/Security/Scripting">
<prop oor:name="DisableMacrosExecution" oor:op="fuse"><value>true</value></prop>
<prop oor:name="DisableActiveContent" oor:op="fuse"><value>true</value></prop>
<prop oor:name="BlockUntrustedRefererLinks" oor:op="fuse"><value>true</value></prop>
</item></oor:items>`

func (s *Server) handleDOCXPreview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// This endpoint processes bytes, never a request-supplied path or URL.
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if !net.ParseIP(host).IsLoopback() {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if s.officePath == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Header.Get("Content-Type") != docxMIME {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	if !s.officeBusy.TryLock() {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	defer s.officeBusy.Unlock()
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPreviewDOCX))
	if err != nil {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	if !previewableDOCX(data) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		return
	}
	dir, err := os.MkdirTemp(s.tools.TmpDir(), "docx-preview-")
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := convertDOCX(ctx, s.officePath, dir, data); err != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
		return
	}
	file, err := os.Open(filepath.Join(dir, "preview.pdf"))
	if err != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
		return
	}
	defer file.Close()
	var magic [5]byte
	if _, err = file.ReadAt(magic[:], 0); err != nil || string(magic[:]) != "%PDF-" {
		w.WriteHeader(http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", "attachment; filename=preview.pdf")
	io.Copy(w, file)
}

func convertDOCX(ctx context.Context, office, dir string, data []byte) error {
	profile := filepath.Join(dir, "profile")
	if err := os.MkdirAll(filepath.Join(profile, "user"), 0700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(profile, "user", "registrymodifications.xcu"), []byte(previewProfile), 0600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "preview.docx"), data, 0600); err != nil {
		return err
	}
	path := filepath.ToSlash(profile)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	uri := url.URL{Scheme: "file", Path: path}
	cmd, err := previewenv.Command(ctx, dir, office, "-env:UserInstallation="+uri.String(), "--headless", "--norestore", "--nodefault", "--nofirststartwizard", "--convert-to", "pdf:writer_pdf_Export", "--outdir", dir, "preview.docx")
	if err != nil {
		return err
	}
	return cmd.Run()
}
