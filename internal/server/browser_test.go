package server

import (
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

func TestBrowserURL(t *testing.T) {
	for _, tc := range []struct{ listen, want string }{
		{"", "http://127.0.0.1:7788"},
		{"127.0.0.1:7788", "http://127.0.0.1:7788"},
		{":7788", "http://127.0.0.1:7788"},
		{"0.0.0.0:7788", "http://127.0.0.1:7788"},
		{"[::]:7788", "http://127.0.0.1:7788"},
		{"localhost:7788", "http://localhost:7788"},
	} {
		if got := BrowserURL(tc.listen); got != tc.want {
			t.Errorf("BrowserURL(%q) = %q, want %q", tc.listen, got, tc.want)
		}
	}
}

func TestAutoOpenBrowser(t *testing.T) {
	t.Setenv("QWORK_NO_BROWSER", "1")
	if AutoOpenBrowser() {
		t.Fatal("QWORK_NO_BROWSER=1 should disable auto-open")
	}
	t.Setenv("QWORK_NO_BROWSER", "")
	if !AutoOpenBrowser() {
		t.Fatal("empty opt-out should auto-open")
	}
}

func TestOpenBrowserWhenReady(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()

	old := browserOpener
	defer func() { browserOpener = old }()
	opened := make(chan string, 1)
	browserOpener = func(url string) error {
		opened <- url
		return nil
	}
	OpenBrowserWhenReady(ln.Addr().String(), 5*time.Second)
	select {
	case url := <-opened:
		if !strings.HasPrefix(url, "http://127.0.0.1:") {
			t.Fatalf("opened %q", url)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("browser was not opened once the server was ready")
	}
}

func TestOpenBrowserWhenReadyTimeout(t *testing.T) {
	old := browserOpener
	defer func() { browserOpener = old }()
	browserOpener = func(url string) error {
		return fmt.Errorf("must not open %s", url)
	}
	// Unroutable test port: nothing should pop within 200ms.
	OpenBrowserWhenReady("127.0.0.1:1", 200*time.Millisecond)
}
