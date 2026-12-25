package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	launchers "github.com/DemonGiggle/qwork"
	"github.com/DemonGiggle/qwork/internal/version"
)

func testAsset(name string, data []byte) asset {
	return asset{Name: name, Size: int64(len(data)), State: "uploaded", Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(data))}
}

type zipEntry struct {
	name, body string
	mode       os.FileMode
}

func testPackage(t *testing.T, entries []zipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, entry := range entries {
		h := &zip.FileHeader{Name: "qwork-linux-amd64/" + entry.name, Method: zip.Deflate}
		h.SetMode(entry.mode)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(entry.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func assertContents(t *testing.T, path, expected string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != expected {
		t.Fatalf("%s: got %q, %v, want %q", path, got, err, expected)
	}
}

func TestPortablePackageInstall(t *testing.T) {
	const tag = "v2.0.0"
	const archiveName = "qwork-v2.0.0-linux-amd64.zip"
	for _, scenario := range []string{"install", "bad ZIP digest", "wrong binary", "missing script", "duplicate script", "symbolic link", "invalid target", "oversize script", "missing ZIP"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			bin := filepath.Join(root, "bin")
			if err := os.Mkdir(bin, 0755); err != nil {
				t.Fatal(err)
			}
			sh, bat := filepath.Join(root, "run.sh"), filepath.Join(root, "run.bat")
			if err := os.WriteFile(sh, []byte("custom"), 0600); err != nil {
				t.Fatal(err)
			}
			if scenario == "invalid target" {
				if err := os.Mkdir(bat, 0755); err != nil {
					t.Fatal(err)
				}
			}
			const shell = "#!/bin/sh\nexit 0\n"
			const batch = "@echo off\r\n"
			entries := []zipEntry{
				{"bin/qwork" + binarySuffix(), "program", 0755},
				{"run.sh", shell, 0755}, {"run.bat", batch, 0644},
				{"qwork.toml", "ignored", 0644},
			}
			switch scenario {
			case "missing script":
				entries = entries[:2]
			case "duplicate script":
				entries = append(entries, entries[1])
			case "symbolic link":
				entries[1].mode = os.ModeSymlink | 0777
			case "oversize script":
				entries[1].body = string(bytes.Repeat([]byte("a"), maxLauncher+1))
			case "wrong binary":
				entries[0].body = "changed"
			}
			data := testPackage(t, entries)
			name := "qwork-linux-amd64" + binarySuffix()
			rel := release{Tag: tag, Assets: []asset{testAsset(name, []byte("program")), testAsset(archiveName, data)}}
			if scenario == "bad ZIP digest" {
				data[0] ^= 1
			}
			if scenario == "missing ZIP" {
				rel.Assets[1].Name = "other.zip"
			}
			meta, err := json.Marshal(rel)
			if err != nil {
				t.Fatal(err)
			}
			downloads := 0
			m := Manager{bin: bin, tag: "v1.0.0", name: name, client: &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
				switch r.URL.String() {
				case releaseEndpoint:
					return response(meta), nil
				case downloadBase + tag + "/" + archiveName:
					downloads++
					return response(data), nil
				}
				return nil, fmt.Errorf("unexpected URL: %s", r.URL)
			})}}
			ctx := context.Background()
			if s, err := m.Execute(ctx, false); err != nil || !s.Available || downloads != 0 {
				t.Fatal(s, err, downloads)
			}
			assertContents(t, sh, "custom")
			s, err := m.Execute(ctx, true)
			dir := filepath.Join(bin, slots)
			dst := filepath.Join(dir, "qwork-"+tag+binarySuffix())
			if scenario != "install" {
				if err == nil {
					t.Fatal("accepted unsafe update")
				}
				assertContents(t, sh, "custom")
				if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("slot activated: %v", err)
				}
				if _, err := os.Lstat(bat); scenario != "invalid target" && !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("installed run.bat: %v", err)
				}
				return
			}
			if err != nil || downloads != 1 || s.Pending != tag {
				t.Fatal(s, err, downloads)
			}
			assertContents(t, sh, shell)
			assertContents(t, bat, batch)
			assertContents(t, dst, "program")
			if _, err := os.Stat(filepath.Join(root, "qwork.toml")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("unexpected extracted file")
			}
			backups, _ := filepath.Glob(filepath.Join(dir, "run.sh.before-"+tag+"-*"))
			if len(backups) != 1 {
				t.Fatal(backups)
			}
			assertContents(t, backups[0], "custom")
			if info, err := os.Stat(sh); err != nil || runtime.GOOS != "windows" && info.Mode()&0111 != 0111 {
				t.Fatal("run.sh not executable")
			}
			if _, err := m.Execute(ctx, true); err != nil || downloads != 1 {
				t.Fatal("reinstalled pending package", err)
			}
		})
	}
}

func TestLauncherRollbackAndLegacyUpgrade(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	dir := filepath.Join(bin, slots)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	sh, bat := filepath.Join(root, "run.sh"), filepath.Join(root, "run.bat")
	if err := os.WriteFile(bat, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	const tag = "v1.2.0"
	failure := errors.New("commit failed")
	err := installScripts(dir, tag, scripts{[]byte("new shell"), []byte("new batch")}, func() error { return failure })
	if !errors.Is(err, failure) {
		t.Fatal(err)
	}
	assertContents(t, bat, "old")
	if _, err := os.Stat(sh); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("new file left after failed activation")
	}
	v, _ := version.Parse(tag)
	if err := finishLaunchers(bin, tag, v); err != nil {
		t.Fatal(err)
	}
	assertContents(t, sh, launchers.Shell)
	assertContents(t, bat, launchers.Batch)
	if err := os.WriteFile(sh, []byte("custom after upgrade"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := finishLaunchers(bin, tag, v); err != nil {
		t.Fatal(err)
	}
	assertContents(t, sh, "custom after upgrade")
}

func TestOlderSlotNeverRevertsLaunchers(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	dir := filepath.Join(bin, slots)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "qwork-v1.3.0"+binarySuffix()), []byte("newer"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "run.sh"), []byte("latest"), 0755); err != nil {
		t.Fatal(err)
	}
	current, _ := version.Parse("v1.2.0")
	if err := finishLaunchers(bin, "v1.2.0", current); err != nil {
		t.Fatal(err)
	}
	assertContents(t, filepath.Join(root, "run.sh"), "latest")
	if _, err := os.Lstat(filepath.Join(root, "run.bat")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stale launchers installed")
	}
}

func TestLauncherTargetSymlink(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "bin", slots)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "settings")
	if err := os.WriteFile(target, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "run.bat")); err != nil {
		t.Skip(err)
	}
	files := scripts{[]byte("new shell"), []byte("new batch")}
	if err := installScripts(dir, "v1.2.3", files, nil); err == nil {
		t.Fatal("accepted symlink target")
	}
	assertContents(t, target, "private")
	if _, err := os.Lstat(filepath.Join(root, "run.sh")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partially installed launchers")
	}
}
