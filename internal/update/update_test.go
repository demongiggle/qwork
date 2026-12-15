package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DemonGiggle/qwork/internal/version"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (fn transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func fixtureClient(t *testing.T, rel release, blob []byte, requests *[]string) *http.Client {
	t.Helper()
	meta, err := json.Marshal(rel)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		u := req.URL.String()
		*requests = append(*requests, u)
		b := blob
		if u == releaseEndpoint {
			b = meta
		} else if u != downloadBase+rel.Tag+"/qwork-platform" {
			return nil, fmt.Errorf("unexpected URL %s", u)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(b)), ContentLength: -1}, nil
	})}
}

func TestInstallOnlyVerifiedForwardRelease(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "portable", "bin")
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(bin, "qwork"+binarySuffix())
	if err := os.WriteFile(original, []byte("original executable"), 0755); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(filepath.Dir(bin), "qwork.toml")
	if err := os.WriteFile(config, []byte("leave untouched"), 0600); err != nil {
		t.Fatal(err)
	}

	blob := []byte("new executable")
	rel := release{Tag: "v1.10.0", Assets: []asset{
		{Name: "wrong-platform", Digest: "wrong", Size: 3, State: "uploaded"},
		{Name: "qwork-platform", Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(blob)), Size: int64(len(blob)), State: "uploaded"},
	}}
	var requests []string
	if err := install(context.Background(), fixtureClient(t, rel, blob, &requests), bin, "v1.9.0", "qwork-platform", io.Discard); err != nil {
		t.Fatal(err)
	}
	v, _ := version.Parse("v1.9.0")
	installed, err := newerSlot(bin, v)
	if err != nil || filepath.Base(installed) != "qwork-v1.10.0"+binarySuffix() {
		t.Fatalf("installed=%q err=%v", installed, err)
	}
	for path, want := range map[string]string{installed: string(blob), original: "original executable", config: "leave untouched"} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v", path, got, err)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(bin), ".qwork")); !os.IsNotExist(err) {
		t.Fatalf("opened workspace: %v", err)
	}
	if len(requests) != 2 {
		t.Fatalf("wanted metadata + selected asset, got %v", requests)
	}

	// Even the original launcher must not reinstall the same or an older release.
	for _, tag := range []string{"v1.9.1", "v1.10.0"} {
		rel.Tag = tag
		requests = nil
		if err := install(context.Background(), fixtureClient(t, rel, blob, &requests), bin, "v1.9.0", "qwork-platform", io.Discard); err != nil {
			t.Fatal(err)
		}
		if len(requests) != 1 {
			t.Fatalf("downgrade/reinstall attempted: %v", requests)
		}
	}
}

func TestRejectUnsafeReleaseBeforeActivation(t *testing.T) {
	payload := []byte("release binary")
	good := asset{Name: "qwork-platform", Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(payload)), Size: int64(len(payload)), State: "uploaded"}
	for _, test := range []struct {
		name   string
		modify func(*release)
		body   []byte
	}{
		{"prerelease", func(r *release) { r.Prerelease = true }, payload},
		{"draft", func(r *release) { r.Draft = true }, payload},
		{"unsafe tag", func(r *release) { r.Tag = "../../invalid" }, payload},
		{"missing digest", func(r *release) { r.Assets[0].Digest = "" }, payload},
		{"wrong platform", func(r *release) { r.Assets[0].Name = "qwork-other" }, payload},
		{"duplicate", func(r *release) { r.Assets = append(r.Assets, good) }, payload},
		{"wrong checksum", func(_ *release) {}, bytes.Repeat([]byte{'x'}, len(payload))},
		{"truncated", func(_ *release) {}, payload[:1]},
		{"oversized", func(_ *release) {}, append(bytes.Clone(payload), byte('x'))},
	} {
		t.Run(test.name, func(t *testing.T) {
			bin := t.TempDir()
			rel := release{Tag: "v2.0.0", Assets: []asset{good}}
			test.modify(&rel)
			var requests []string
			if err := install(context.Background(), fixtureClient(t, rel, test.body, &requests), bin, "v1.0.0", "qwork-platform", io.Discard); err == nil {
				t.Fatal("invalid release installed")
			}
			v, _ := version.Parse("v1.0.0")
			if path, err := newerSlot(bin, v); path != "" || err != nil {
				t.Fatalf("activated invalid download: %s, %v", path, err)
			}
			entries, err := os.ReadDir(filepath.Join(bin, slots))
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Name() != ".install-lock" {
				t.Fatalf("unexpected staged files: %v", entries)
			}
		})
	}
}

func TestReleaseRedirectRestricted(t *testing.T) {
	api, _ := http.NewRequest("GET", releaseEndpoint, nil)
	download, _ := http.NewRequest("GET", downloadBase+"v1.1.0/qwork", nil)
	for _, test := range []struct {
		url     string
		initial *http.Request
		allowed bool
	}{
		{"https://release-assets.githubusercontent.com/download", download, true},
		{"https://release-assets.githubusercontent.com/download", api, false},
		{"http://release-assets.githubusercontent.com/download", download, false},
		{"https://example.org/download", download, false},
	} {
		req, _ := http.NewRequest("GET", test.url, nil)
		if ok := isReleaseRedirect(req, []*http.Request{test.initial}) == nil; ok != test.allowed {
			t.Errorf("%s from %s: allowed=%v", test.url, test.initial.URL, ok)
		}
	}
}

func TestStableTags(t *testing.T) {
	for _, s := range strings.Fields("v1.2.3 v0.10.0 v10.0.12") {
		if _, ok := version.Parse(s); !ok {
			t.Errorf("rejected %s", s)
		}
	}
	for _, s := range strings.Fields("v1.2 v1.2.3-rc.0 v1.2.3+local 1.2.3 v1.01.3 v1.2.3/ v1.2.18446744073709551616") {
		if _, ok := version.Parse(s); ok {
			t.Errorf("accepted %s", s)
		}
	}
}

func install(ctx context.Context, client *http.Client, bin, tag, name string, _ io.Writer) error {
	_, err := (&Manager{client: client, bin: bin, tag: tag, name: name}).Execute(ctx, true)
	return err
}
