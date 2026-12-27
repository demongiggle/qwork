package tools

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DemonGiggle/qwork/internal/llm"
)

func cloneCall(address, dest string) llm.ToolCall {
	return call("git_clone", map[string]any{"url": address, "destination": dest})
}

func TestGitClonePolicy(t *testing.T) {
	r := shellRegistry(t)
	const good = "https://github.com/example/project.git"
	if err := r.CheckAccessRequest(cloneCall(good, "project")); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"http://example.org/a", "git@example.org:a", "file:///a", "ssh://example.org/a", "https://127.0.0.1/a", "https://[::1]/repo", "https://10.0.0.1/project", "https://localhost/a", "https://example.org:9000/a", "https://user:secret@example.org/a", "https://example.org/a?token=x", "https://example.org/x#ref", "https://example.org/a/../b", "https://example.org/a%20b", "https://example.org/--upload-pack=cmd", "ext::cmd"} {
		if r.CheckAccessRequest(cloneCall(bad, "project")) == nil {
			t.Error("accepted", bad)
		}
	}
	for _, bad := range []string{"", ".", "..", "../escape", "one/two", "a\\b", "C:bad", ".git", "NUL", "CON.txt", "--config", "bad.", "a:b"} {
		if r.CheckAccessRequest(cloneCall(good, bad)) == nil {
			t.Error("accepted destination", bad)
		}
	}
	if err := r.CheckAccessRequest(llm.ToolCall{Name: "git_clone", Arguments: []byte(`{"url":"https://example.org/project","destination":"one","destination":"two"}`)}); err == nil {
		t.Fatal("duplicate destination")
	}
}

func runFixtureGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd, e := cloneGit(t.Context(), dir, args...)
	if e != nil {
		t.Fatal(e)
	}
	out, e := cmd.CombinedOutput()
	if e != nil {
		t.Fatal(args, e, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestGitCloneEnvironment(t *testing.T) {
	for _, key := range []string{"OPENAI_API_KEY", "CUSTOM_VENDOR_AUTH", "UNRELATED", "HTTPS_PROXY", "GIT_ASKPASS", "HOME", "PATH"} {
		t.Setenv(key, "dummy-host-value")
	}
	dir := t.TempDir()
	cmd, err := cloneGit(t.Context(), dir, "--version")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range cmd.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		if strings.Contains(value, "dummy-host-value") {
			t.Errorf("Git inherited %s", key)
		}
	}
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}

func TestGitCloneApproved(t *testing.T) {
	dir := t.TempDir()
	runFixtureGit(t, dir, "init", "--template=", "-b", "main", "source")
	for _, data := range []string{"first", "second"} {
		if err := os.WriteFile(filepath.Join(dir, "source", "report.txt"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		runFixtureGit(t, dir, "-C", "source", "add", "report.txt")
		runFixtureGit(t, dir, "-C", "source", "-c", "user.name=fixture", "-c", "user.email=test@example.org", "commit", "-m", data)
	}
	want := runFixtureGit(t, dir, "-C", "source", "rev-parse", "HEAD")
	var hits atomic.Int32
	base := fixtureWeb(t, func(w http.ResponseWriter, req *http.Request) {
		hits.Add(1)
		if req.Host != "example.org" || req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" {
			t.Error("unexpected request", req.Host)
		}
		args := []string{"upload-pack", "--stateless-rpc"}
		switch req.Method + " " + req.RequestURI {
		case "GET /team/sample.git/info/refs?service=git-upload-pack":
			w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
			fmt.Fprint(w, "001e# service=git-upload-pack\n0000")
			args = append(args, "--advertise-refs")
		case "POST /team/sample.git/git-upload-pack":
			w.Header().Set("Content-Type", "application/x-git-upload-pack-result")
		default:
			t.Error("wrong endpoint", req.RequestURI)
			return
		}
		cmd, e := cloneGit(req.Context(), dir, append(args, "source")...)
		if e != nil {
			t.Error(e)
			return
		}
		var stderr bytes.Buffer
		cmd.Stdin, cmd.Stdout, cmd.Stderr = req.Body, w, &stderr
		if e = cmd.Run(); e != nil {
			t.Error(e, stderr.String())
		}
	})
	r, err := base.ForSession("chat")
	if err != nil {
		t.Fatal(err)
	}
	const address = "https://example.org/team/sample.git"
	tc := cloneCall(address, "sample")
	if _, err := r.ExecuteDetailed(t.Context(), tc); err == nil || hits.Load() != 0 {
		t.Fatal("unapproved network access")
	}
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "protocol.http.allow")
	t.Setenv("GIT_CONFIG_VALUE_0", "never")
	t.Setenv("GIT_DIR", filepath.Join(dir, "poison"))
	if res := granted(t, r, tc); res.IsError {
		t.Fatal(res.Content)
	}
	if hits.Load() < 2 {
		t.Fatal("missing Git discovery or pack request")
	}
	ws := r.WorkspaceDir()
	if body, e := os.ReadFile(filepath.Join(ws, "sample", "report.txt")); e != nil || string(body) != "second" {
		t.Fatal(e, string(body))
	}
	for _, test := range []struct {
		want string
		args []string
	}{
		{address, []string{"config", "--get", "remote.origin.url"}},
		{want, []string{"rev-parse", "HEAD"}},
		{"1", []string{"rev-list", "--count", "HEAD"}},
		{"", []string{"status", "--porcelain"}},
	} {
		if got := runFixtureGit(t, dir, append([]string{"-C", filepath.Join(ws, "sample")}, test.args...)...); got != test.want {
			t.Fatal(test.args, got)
		}
	}
	before := hits.Load()
	if !granted(t, r, cloneCall(address, "SAMPLE")).IsError || hits.Load() != before {
		t.Fatal("destination collision")
	}
}

func TestGitCloneRedirectAndCleanup(t *testing.T) {
	var hits atomic.Int32
	base := fixtureWeb(t, func(w http.ResponseWriter, req *http.Request) {
		hits.Add(1)
		http.Redirect(w, req, "https://example.org/outside", 302)
	})
	r, err := base.ForCLI()
	if err != nil {
		t.Fatal(err)
	}
	if !granted(t, r, cloneCall("https://example.org/test.git", "project")).IsError || hits.Load() != 1 {
		t.Fatalf("expected one rejected redirect, got %d requests", hits.Load())
	}
	if _, err = os.Stat(filepath.Join(r.WorkspaceDir(), "project")); !os.IsNotExist(err) {
		t.Fatal("partial destination")
	}
	repo, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	ws, err := r.OpenWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if copyClone(ctx, repo, ws, "project") == nil {
		t.Fatal("ignored cancellation")
	}
	if _, err = ws.Stat("project"); !os.IsNotExist(err) {
		t.Fatal("published cancelled clone")
	}
}
