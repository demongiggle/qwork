package tools

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/DemonGiggle/qwork/internal/vault"
)

var (
	gitComponent   = regexp.MustCompile("^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$")
	gitHost        = regexp.MustCompile("^[a-zA-Z0-9.-]+$")
	errClone       = errors.New("clone failed: use a public HTTPS Git repository with Smart HTTP, no redirects or authentication")
	errDestination = errors.New("clone requires a new top-level workspace directory")
)

func validateClone(address, dest string) error {
	if !gitComponent.MatchString(dest) || !vault.Valid(dest) || strings.Contains(dest, "..") {
		return errDestination
	}
	u, e := url.Parse(address)
	if e != nil || u.Scheme != "https" || u.String() != address || validateWebURL(u) != nil || !gitHost.MatchString(u.Host) || !strings.Contains(u.Host, ".") || strings.ContainsAny(address, "?#%") || strings.HasSuffix(strings.ToLower(u.Host), ".localhost") {
		return errClone
	}
	for _, part := range strings.Split(strings.TrimPrefix(u.Path, "/"), "/") {
		if !gitComponent.MatchString(part) || strings.Contains(part, "..") {
			return errClone
		}
	}
	return nil
}

// Git speaks only to a short-lived loopback endpoint. QWork builds each
// upstream request from scratch, using the same DNS/IP checks as web_fetch.
// No incoming URL, header, redirect, credential or secondary remote can
// select a different upstream. Smart HTTP v0 needs discovery and upload-pack.
func (r *Registry) cloneRelay(ctx context.Context, address string) (string, func(), error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", nil, errClone
	}
	prefix := "/" + rand.Text()
	client := *r.web.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var requests atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, in *http.Request) {
		var suffix, media string
		switch {
		case in.Method == "GET" && in.RequestURI == prefix+"/info/refs?service=git-upload-pack":
			suffix = "/info/refs?service=git-upload-pack"
			media = "application/x-git-upload-pack-advertisement"
		case in.Method == "POST" && in.RequestURI == prefix+"/git-upload-pack" && in.Header.Get("Content-Type") == "application/x-git-upload-pack-request":
			suffix = "/git-upload-pack"
			media = "application/x-git-upload-pack-result"
		default:
			http.NotFound(w, in)
			return
		}
		if requests.Add(1) > 5 {
			w.WriteHeader(429)
			return
		}
		req, err := http.NewRequestWithContext(ctx, in.Method, address+suffix, nil)
		if err != nil {
			w.WriteHeader(400)
			return
		}
		if in.Method == "POST" {
			if in.ContentLength < 1 || in.ContentLength > 1<<20 {
				w.WriteHeader(413)
				return
			}
			req.Body = in.Body
			req.ContentLength = in.ContentLength
			req.Header.Set("Content-Type", "application/x-git-upload-pack-request")
		}
		req.Header.Set("Accept", media)
		resp, err := client.Do(req)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != media || resp.ContentLength > 64<<20 {
			w.WriteHeader(502)
			return
		}
		w.Header().Set("Content-Type", media)
		if _, err := io.CopyN(w, resp.Body, (64<<20)+1); err != io.EOF {
			panic(http.ErrAbortHandler)
		}
	})
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, MaxHeaderBytes: 32 << 10}
	go server.Serve(listener)
	return "http://" + listener.Addr().String() + prefix, func() { server.Close() }, nil
}

// Use an installed Git from a known location, never a program in the
// session. Neither the user's Git configuration nor PATH is inherited.
func cloneGit(ctx context.Context, dir string, args ...string) (*exec.Cmd, error) {
	bin := "/usr/bin/git"
	path := "/usr/bin:/bin"
	var env []string
	switch runtime.GOOS {
	case "linux":
	case "windows":
		root := os.Getenv("SystemRoot")
		programFiles := os.Getenv("ProgramFiles")
		if !filepath.IsAbs(root) || !filepath.IsAbs(programFiles) {
			return nil, errClone
		}
		bin = filepath.Join(programFiles, "Git", "cmd", "git.exe")
		path = filepath.Dir(bin) + ";" + filepath.Join(root, "System32")
		env = []string{"SystemRoot=" + root, "WINDIR=" + root, "USERPROFILE=" + dir, "TEMP=" + dir, "TMP=" + dir}
	default:
		return nil, errNoIsolation
	}
	if _, err := os.Stat(bin); err != nil {
		return nil, errors.New("git_clone requires system Git at " + bin)
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = append(env, "PATH="+path, "HOME="+dir, "XDG_CONFIG_HOME="+dir,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_ATTR_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=http", "GIT_LFS_SKIP_SMUDGE=1",
		"GIT_CEILING_DIRECTORIES="+dir, "LC_ALL=C")
	cmd.WaitDelay = time.Second
	return cmd, nil
}

func (r *Registry) gitClone(ctx context.Context, address, dest string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	ws, err := r.OpenWorkspace()
	if err != nil {
		return "", errDestination
	}
	defer ws.Close()
	entries, err := fs.ReadDir(ws.FS(), ".")
	if err != nil {
		return "", errDestination
	}
	for _, entry := range entries {
		if strings.EqualFold(entry.Name(), dest) {
			return "", errDestination
		}
	}
	dir, err := os.MkdirTemp("", "qwork-clone-")
	if err != nil {
		return "", errClone
	}
	defer os.RemoveAll(dir)
	relay, closeRelay, err := r.cloneRelay(ctx, address)
	if err != nil {
		return "", err
	}
	defer closeRelay()
	// insteadOf keeps the approved URL in remote.origin.url. Git itself
	// cannot use HTTPS, SSH, local paths, external helpers or submodules.
	cmd, err := cloneGit(ctx, dir, "-c", "url."+relay+".insteadOf="+address,
		"-c", "protocol.version=0", "-c", "http.followRedirects=false", "-c", "credential.helper=",
		"-c", "fetch.fsckObjects=true", "-c", "core.hooksPath="+filepath.Join(dir, "no-hooks"),
		"clone", "--quiet", "--template=", "--no-local", "--no-tags", "--single-branch", "--depth=1",
		"--no-recurse-submodules", "--config", "core.symlinks=false", "--config", "core.autocrlf=false",
		"--", address, "repo")
	if err != nil {
		return "", err
	}
	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errClone
	}
	repo, err := os.OpenRoot(filepath.Join(dir, "repo"))
	if err != nil {
		return "", errClone
	}
	defer repo.Close()
	if err = copyClone(ctx, repo, ws, dest); err != nil {
		return "", err
	}
	return fmt.Sprintf("Cloned %s into %s/ (default branch, depth 1)", address, dest), nil
}

// Never point host Git at a writable session tree. Publish only ordinary
// portable files into an exclusively-created directory and roll back on error.
func copyClone(ctx context.Context, repo, ws *os.Root, dest string) (err error) {
	if err = ws.Mkdir(dest, 0700); err != nil {
		return errDestination
	}
	defer func() {
		if err != nil {
			ws.RemoveAll(dest)
		}
	}()
	target, err := openFolder(ws, dest)
	if err != nil {
		return err
	}
	defer target.Close()
	seen := map[string]bool{}
	var size int64
	return fs.WalkDir(repo.FS(), ".", func(path string, d fs.DirEntry, e error) error {
		if e != nil {
			return errClone
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if path == "." {
			return nil
		}
		key := strings.ToUpper(path)
		info, e := d.Info()
		if e != nil || !safeStageEntry(info) || !vault.Valid(dest+"/"+path) || seen[key] {
			return errClone
		}
		seen[key] = true
		size += info.Size()
		if len(seen) > 20000 || size > 256<<20 {
			return errors.New("clone exceeds the 20,000 entry or 256 MiB checkout limit")
		}
		name := filepath.FromSlash(path)
		if info.IsDir() {
			return target.Mkdir(name, 0700)
		}
		f, e := repo.Open(name)
		if e != nil {
			return errClone
		}
		defer f.Close()
		if checkStageFile(f) != nil {
			return errClone
		}
		dst, e := target.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600|(info.Mode()&0100))
		if e != nil {
			return errDestination
		}
		_, e = io.Copy(dst, f)
		return errors.Join(e, dst.Close())
	})
}
