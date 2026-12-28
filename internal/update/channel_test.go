package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func response(data []byte) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data)), ContentLength: int64(len(data))}
}

func TestChannelTransition(t *testing.T) {
	root := t.TempDir()
	files := []string{"qwork.toml", "bin/python-dist/site-packages/package", "tools/script", ".qwork/sessions/history", "workspace/output", "bin/qwork" + binarySuffix()}
	for _, file := range files {
		path := filepath.Join(root, file)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(file), 0600); err != nil {
			t.Fatal(err)
		}
	}
	blob := []byte("binary")
	assets := []asset{{Name: "platform", Size: int64(len(blob)), State: "uploaded", Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(blob))}}
	list := []release{
		{Tag: "v0.5.0-rc.1", Prerelease: true},
		{Tag: "v0.4.0-rc.10", Prerelease: true, Assets: assets},
		{Tag: "v0.4.0-rc.2", Prerelease: true, Assets: assets},
		{Tag: "v0.4.0", Draft: true, Assets: assets},
		{Tag: "v1.0.0", Prerelease: true},
	}
	stable := false
	client := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		url := r.URL.String()
		switch {
		case url == releaseEndpoint && stable:
			b, _ := json.Marshal(list[3])
			return response(b), nil
		case strings.HasPrefix(url, releasesEndpoint+"?") && !stable:
			b, _ := json.Marshal(list)
			return response(b), nil
		case url == downloadBase+"v0.4.0-rc.10/platform" || url == downloadBase+"v0.4.0/platform":
			return response(blob), nil
		}
		return nil, fmt.Errorf("unexpected request %s", url)
	})}
	m := &Manager{tag: "v0.4.0-rc.1", bin: filepath.Join(root, "bin"), name: "platform", client: client}
	ctx := context.Background()
	s, err := m.Execute(ctx, false)
	if err != nil || !s.Available || s.Latest != "v0.4.0-rc.10" || s.Channel != "Release Candidate" || s.Pending != "" {
		t.Fatal(s, err)
	}
	for _, want := range []string{"v0.4.0-rc.10", "v0.4.0"} {
		s, err = m.Execute(ctx, true)
		if err != nil || s.Pending != want || s.Available {
			t.Fatal(s, err)
		}
		m.tag = want
		list[3].Draft = false
	}
	stable = true
	s, err = m.Execute(ctx, true)
	if err != nil || s.Channel != "Stable" || s.Pending != "" || s.Available {
		t.Fatal(s, err)
	}
	for _, file := range files {
		if data, err := os.ReadFile(filepath.Join(root, file)); err != nil || string(data) != file {
			t.Errorf("modified %s", file)
		}
	}
}

func TestConcurrentInstallAndInterruption(t *testing.T) {
	bin := t.TempDir()
	started := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == releaseEndpoint {
			b, _ := json.Marshal(release{Tag: "v2.0.0", Assets: []asset{{Name: "platform", Size: 4, State: "uploaded", Digest: "sha256:" + strings.Repeat("0", 64)}}})
			return response(b), nil
		}
		close(started)
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	m := &Manager{tag: "v1.0.0", bin: bin, name: "platform", client: client}
	done := make(chan error, 1)
	go func() { _, err := m.Execute(ctx, true); done <- err }()
	select {
	case <-started:
	case err := <-done:
		t.Fatal(err)
	}
	if s, err := m.Status(); err != nil || s.Progress != "Downloading and verifying" {
		t.Fatal(s, err)
	}
	for _, other := range []*Manager{m, {bin: bin, tag: m.tag}} {
		if _, err := other.Execute(ctx, true); !errors.Is(err, ErrBusy) {
			t.Fatalf("concurrent install: %v", err)
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if s, err := m.Status(); err != nil || s.Progress != "" || s.Pending != "" {
		t.Fatal(s, err)
	}
	var requests []string
	m.client = fixtureClient(t, release{Tag: m.tag}, nil, &requests)
	if _, err := m.Execute(context.Background(), true); err != nil {
		t.Fatal(err)
	}
}

func TestAutomaticUpdates(t *testing.T) {
	bin := t.TempDir()
	metadataCalls, downloads := 0, 0
	blob := []byte("verified")
	client := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == releaseEndpoint {
			metadataCalls++
			if metadataCalls == 1 {
				return nil, errors.New("offline")
			}
			tag := fmt.Sprintf("v1.0.%d", min(metadataCalls, 3))
			b, _ := json.Marshal(release{Tag: tag, Assets: []asset{{
				Name: "platform", State: "uploaded", Size: int64(len(blob)), Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(blob)),
			}}})
			return response(b), nil
		}
		downloads++
		return response(blob), nil
	})}
	run := func(tag string, count int) Status {
		t.Helper()
		m := &Manager{bin: bin, tag: tag, name: "platform", client: client}
		ticks := make(chan time.Time, count)
		for i := 1; i < count; i++ {
			ticks <- time.Time{}
		}
		close(ticks)
		m.RunAutomatic(context.Background(), ticks, t.Logf)
		s, err := m.Status()
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if s := run("dev", 1); s.Automatic != nil || metadataCalls != 0 {
		t.Fatal(s)
	}
	m := &Manager{bin: bin, tag: "v1.0.0"}
	if err := m.SetAutomatic(false); err != nil {
		t.Fatal(err)
	}
	if s := run(m.tag, 2); *s.Automatic || metadataCalls != 0 || !s.Enabled {
		t.Fatal(s)
	}
	if err := m.SetAutomatic(true); err != nil {
		t.Fatal(err)
	}
	if s := run(m.tag, 4); !*s.Automatic || s.Pending != "v1.0.3" || downloads != 2 || metadataCalls != 4 {
		t.Fatalf("%+v downloads=%d checks=%d", s, downloads, metadataCalls)
	}
	if s := run("v1.0.2", 1); s.Pending != "v1.0.3" {
		t.Fatal(s)
	}
	if s := run("v1.0.3", 1); s.Pending != "" || downloads != 2 {
		t.Fatal(s)
	}
}

func TestBetaChannel(t *testing.T) {
	bin := t.TempDir()
	blob := []byte("rc-binary")
	assets := []asset{{Name: "platform", Size: int64(len(blob)), State: "uploaded", Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(blob))}}
	latestStable := release{Tag: "v0.4.0", Assets: assets}
	list := []release{
		{Tag: "v0.5.0-rc.2", Prerelease: true, Assets: assets},
		{Tag: "v0.5.0-rc.1", Prerelease: true, Assets: assets},
		{Tag: "v0.6.0-rc.1", Draft: true, Prerelease: true, Assets: assets},
		{Tag: "v0.6.0", Prerelease: true, Assets: assets}, // mismatched prerelease flag ignored
		latestStable,
	}
	client := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		url := r.URL.String()
		switch {
		case url == releaseEndpoint:
			b, _ := json.Marshal(latestStable)
			return response(b), nil
		case strings.HasPrefix(url, releasesEndpoint+"?"):
			b, _ := json.Marshal(list)
			return response(b), nil
		case url == downloadBase+"v0.5.0-rc.2/platform" || url == downloadBase+"v0.5.0/platform":
			return response(blob), nil
		}
		return nil, fmt.Errorf("unexpected request %s", url)
	})}

	dev := &Manager{tag: "dev", bin: bin, name: "platform", client: client}
	if err := dev.SetBeta(true); err == nil {
		t.Fatal("dev build should reject beta channel")
	}

	m := &Manager{tag: "v0.4.0", bin: bin, name: "platform", client: client}
	ctx := context.Background()
	// Default Stable channel ignores -rc.x releases.
	s, err := m.Execute(ctx, false)
	if err != nil || s.Available || s.Channel != "Stable" || s.Beta == nil || *s.Beta {
		t.Fatalf("stable default: %+v %v", s, err)
	}

	// Enabling Beta clears cached latest and discovers v0.5.0-rc.2.
	if err := m.SetBeta(true); err != nil {
		t.Fatal(err)
	}
	if s, err := m.Status(); err != nil || s.Channel != "Beta" || s.Beta == nil || !*s.Beta || s.Latest != "" {
		t.Fatalf("after enable beta: %+v %v", s, err)
	}
	s, err = m.Execute(ctx, false)
	if err != nil || !s.Available || s.Latest != "v0.5.0-rc.2" || s.Channel != "Beta" {
		t.Fatalf("beta check: %+v %v", s, err)
	}

	// Switching back to Stable clears stale RC availability immediately.
	if err := m.SetBeta(false); err != nil {
		t.Fatal(err)
	}
	if s, err := m.Status(); err != nil || s.Available || s.Latest != "" || s.Channel != "Stable" || *s.Beta {
		t.Fatalf("after disable beta: %+v %v", s, err)
	}

	// Re-enable Beta and install v0.5.0-rc.2, then receive v0.5.0 when published.
	if err := m.SetBeta(true); err != nil {
		t.Fatal(err)
	}
	s, err = m.Execute(ctx, true)
	if err != nil || s.Pending != "v0.5.0-rc.2" || s.Channel != "Beta" {
		t.Fatalf("beta install: %+v %v", s, err)
	}
	m.tag = "v0.5.0-rc.2"
	list = append(list, release{Tag: "v0.5.0", Assets: assets})
	s, err = m.Execute(ctx, true)
	if err != nil || s.Pending != "v0.5.0" || s.Channel != "Beta" {
		t.Fatalf("beta to stable: %+v %v", s, err)
	}

	// New Manager reading the same bin dir remembers the beta preference.
	m2 := &Manager{tag: "v0.5.0", bin: bin, name: "platform", client: client}
	if s, err := m2.Status(); err != nil || s.Channel != "Beta" || s.Beta == nil || !*s.Beta {
		t.Fatalf("persisted beta: %+v %v", s, err)
	}
}
