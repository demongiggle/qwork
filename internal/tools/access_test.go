package tools

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DemonGiggle/qwork/internal/approval"
	"github.com/DemonGiggle/qwork/internal/config"
	"github.com/DemonGiggle/qwork/internal/llm"
)

func granted(t *testing.T, r *Registry, tc llm.ToolCall) llm.ToolResult {
	t.Helper()
	if !r.RequiresToolApproval(tc.Name) {
		t.Fatal("unguarded", tc.Name)
	}
	ctx := approval.WithGrant(t.Context(), r, tc, time.Now().Add(time.Minute))
	res, err := r.ExecuteDetailed(ctx, tc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.ExecuteDetailed(ctx, tc); err == nil {
		t.Fatal("grant replayed")
	}
	return res
}

func TestPrivilegeBoundToExactSessionAndArguments(t *testing.T) {
	r := shellRegistry(t)
	tc := call("list_documents", map[string]any{"folder": "Desktop"})
	for _, name := range []string{"delete_tool", "generate_image", "future_tool", "import_document", "export_document", "list_documents", "copy_session_document", "download_file", "upload_file", "git_clone", "install_wheel"} {
		if _, err := r.ExecuteDetailed(t.Context(), call(name, map[string]any{})); err == nil || !strings.Contains(err.Error(), "approval") {
			t.Fatal("missing approval gate for", name)
		}
	}
	for _, change := range []string{"arguments", "id", "name", "scope", "expired", "cancelled"} {
		t.Run(change, func(t *testing.T) {
			target, other, expiry := r, tc, time.Now().Add(time.Minute)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch change {
			case "arguments":
				other.Arguments = []byte(`{"folder":"Documents"}`)
			case "id":
				other.ID = "different"
			case "name":
				other.Name = "export_document"
			case "scope":
				target = shellRegistry(t)
			case "expired":
				expiry = time.Now().Add(-time.Second)
			case "cancelled":
				cancel()
			}
			ctx = approval.WithGrant(ctx, r, tc, expiry)
			if _, err := target.ExecuteDetailed(ctx, other); err == nil {
				t.Fatal("changed request allowed")
			}
			if _, err := r.ExecuteDetailed(ctx, tc); err == nil {
				t.Fatal("replay allowed")
			}
		})
	}
}

func TestPrivilegedDocuments(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	desktop := filepath.Join(home, "Desktop")
	if err := os.Mkdir(desktop, 0700); err != nil {
		t.Fatal(err)
	}
	root, _ := newTestRegistry(t)
	cfg := config.Config{Path: filepath.Join(home, "qwork.toml"), Provider: config.Provider{APIKeyPath: filepath.Join(desktop, "ordinary.txt")}}
	root.CheckDocument = func(path string) error { return cfg.CheckPrivatePaths(path) }
	r, err := root.ForSession("chat")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"sales.csv", "ordinary.txt", "cookie.json", "passwords.txt", ".env", "hidden.key"} {
		if err := os.WriteFile(filepath.Join(desktop, file), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	listing := granted(t, r, call("list_documents", map[string]any{"folder": "Desktop"}))
	if listing.Content != `["sales.csv"]` {
		t.Fatalf("bad listing %v", listing)
	}
	imp := func(file string) llm.ToolCall {
		return call("import_document", map[string]any{"folder": "Desktop", "file": file})
	}
	if !granted(t, r, imp("ordinary.txt")).IsError {
		t.Fatal("imported a configured key")
	}
	for _, file := range []string{".env", "../sales.csv", "a/b.txt", "token.json", "id_rsa.txt", "file.txt:stream.txt", "Cookies.json", "run.bat"} {
		if r.CheckAccessRequest(imp(file)) == nil {
			t.Fatal(file)
		}
	}
	if os.Symlink(filepath.Join(desktop, "ordinary.txt"), filepath.Join(desktop, "alias.txt")) == nil && !granted(t, r, imp("alias.txt")).IsError {
		t.Fatal("followed link")
	}
	if os.Link(filepath.Join(desktop, "ordinary.txt"), filepath.Join(desktop, "alias2.txt")) == nil && !granted(t, r, imp("alias2.txt")).IsError {
		t.Fatal("read hardlink")
	}
	if res := granted(t, r, imp("sales.csv")); res.IsError {
		t.Fatal(res)
	}
	if data, _ := os.ReadFile(filepath.Join(r.WorkspaceDir(), "sales.csv")); string(data) != "fixture" {
		t.Fatal("missing import")
	}
	if err := os.WriteFile(filepath.Join(r.WorkspaceDir(), "sales.csv"), []byte("sales"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, overwrite := range []bool{false, true} {
		res := granted(t, r, call("export_document", map[string]any{"folder": "Desktop", "file": "sales.csv", "overwrite": overwrite}))
		if res.IsError == overwrite {
			t.Fatal(res)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(desktop, "sales.csv")); string(data) != "sales" {
		t.Fatal("missing replacement")
	}
	other, err := root.Branch(filepath.Join(t.TempDir(), "branches"), "followup")
	if err != nil {
		t.Fatal(err)
	}
	if res := granted(t, other, call("copy_session_document", map[string]any{"file": "sales.csv", "session": "chat"})); res.IsError {
		t.Fatal(res)
	}
	if data, _ := os.ReadFile(filepath.Join(other.WorkspaceDir(), "sales.csv")); string(data) != "sales" {
		t.Fatal("missing copy")
	}
}

func TestAccessPreflight(t *testing.T) {
	r := shellRegistry(t)
	for _, raw := range []string{
		`{"folder":"Desktop","folder":"Downloads"}`,
		`{"folder":"Downloads","note":"hi"}`,
		`{"Folder":"Desktop"}`, `{"folder":"../Documents"}`, `{"folder":null}`,
	} {
		if r.CheckAccessRequest(llm.ToolCall{Name: "list_documents", Arguments: json.RawMessage(raw)}) == nil {
			t.Fatal(raw)
		}
	}
	for _, address := range []string{"https://user:pass@example.com", "http://example.com", "https://127.0.0.1", "https://[::1]", "https://169.254.169.254", "https://example.com/?key=sensitive", "https://example.com/?access_token=value", "https://example.com/#foo"} {
		if validateTransferURL(address, true) == nil {
			t.Fatal("bad URL allowed", address)
		}
	}
}

func TestApprovedTransfers(t *testing.T) {
	var count atomic.Int32
	base := fixtureWeb(t, func(w http.ResponseWriter, req *http.Request) {
		count.Add(1)
		if req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" {
			t.Error("sent credentials")
		}
		switch req.URL.Path {
		case "/redirect":
			http.Redirect(w, req, "https://example.org/data", 302)
		case "/data":
			fmt.Fprint(w, "fixture")
		case "/send":
			b, _ := io.ReadAll(req.Body)
			if req.Method != "POST" || string(b) != "fixture" {
				t.Error("unexpected upload")
			}
		default:
			t.Error("unexpected request")
		}
	})
	r, err := base.ForCLI()
	if err != nil {
		t.Fatal(err)
	}
	transfer := func(name, url string) llm.ToolCall { return call(name, map[string]any{"url": url, "file": "data.txt"}) }
	redirect := transfer("download_file", "https://example.org/redirect")
	if _, err := r.ExecuteDetailed(t.Context(), redirect); err == nil || count.Load() != 0 {
		t.Fatal("requested before approval")
	}
	if !granted(t, r, redirect).IsError || count.Load() != 1 {
		t.Fatal("followed redirect")
	}
	for _, tc := range []llm.ToolCall{transfer("download_file", "https://example.org/data"), transfer("upload_file", "https://example.org/send")} {
		if res := granted(t, r, tc); res.IsError {
			t.Fatal(res)
		}
	}
	if count.Load() != 3 {
		t.Fatal(count.Load())
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "local") }))
	defer server.Close()
	t.Setenv("QWORK_LOCAL_GET_URLS", server.URL+"/one")
	if validateTransferURL(server.URL+"/two", true) == nil || validateTransferURL(server.URL+"/one", false) == nil {
		t.Fatal("wrong scope")
	}
	if res := granted(t, r, call("download_file", map[string]any{"url": server.URL + "/one", "file": "local.txt"})); res.IsError {
		t.Fatal(res)
	}
}

func TestApprovedWheel(t *testing.T) {
	const file = "sample-1.0-py3-none-any.whl"
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for path, body := range map[string]string{"sample.py": "answer=42", "sample-1.0.dist-info/METADATA": "Metadata-Version: 2.1\nName: sample\nVersion: 1.0\n", "sample-1.0.dist-info/WHEEL": "Wheel-Version: 1.0\nGenerator: fixture\nRoot-Is-Purelib: true\nTag: py3-none-any\n", "sample-1.0.dist-info/RECORD": "sample.py,,\nsample-1.0.dist-info/METADATA,,\nsample-1.0.dist-info/WHEEL,,\nsample-1.0.dist-info/RECORD,,\n"} {
		w, e := z.Create(path)
		if e != nil {
			t.Fatal(e)
		}
		io.WriteString(w, body)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	var valid atomic.Bool
	base := fixtureWeb(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.Host + req.URL.Path {
		case "pypi.org/pypi/sample/1.0/json":
			sum := sha256.Sum256(buf.Bytes())
			if !valid.Load() {
				sum[0]++
			}
			fmt.Fprintf(w, `{"urls":[{"filename":"%s","url":"https://files.pythonhosted.org/dist/%s","digests":{"sha256":"%x"}}]}`, file, file, sum)
		case "files.pythonhosted.org/dist/" + file:
			w.Write(buf.Bytes())
		default:
			t.Errorf("unexpected endpoint %v", req.URL)
		}
	})
	r, err := base.ForCLI()
	if err != nil {
		t.Fatal(err)
	}
	tc := call("install_wheel", map[string]any{"package": "sample", "version": "1.0"})
	if res := granted(t, r, tc); !res.IsError || !strings.Contains(res.Content, "transfer failed") {
		t.Fatal(res)
	}
	if dist := os.Getenv("QWORK_TEST_PYTHON_DIST"); dist != "" {
		r.runtimeDir = dist
		valid.Store(true)
		if res := granted(t, r, tc); res.IsError {
			t.Fatal(res)
		}
		if data, _ := os.ReadFile(filepath.Join(r.TmpDir(), "packages", "sample.py")); string(data) != "answer=42" {
			t.Fatal("wheel missing")
		}
	}
}
