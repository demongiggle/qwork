package sessions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DemonGiggle/qwork/internal/llm"
)

func TestCreateGetRoundtrip(t *testing.T) {
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := st.Create("hello")
	if err != nil {
		t.Fatal(err)
	}
	if s.ID == "" || s.Title != "hello" {
		t.Fatalf("sess = %+v", s)
	}
	// File lives under .qwork/sessions.
	if !strings.HasSuffix(st.Dir(), filepath.Join(".qwork", "sessions")) {
		t.Fatalf("dir = %q", st.Dir())
	}
	got, err := st.Get(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "hello" {
		t.Fatalf("title = %q", got.Title)
	}
}

func TestListEmptyWhenNoDir(t *testing.T) {
	base := t.TempDir()
	st, _ := NewStore(filepath.Join(base, "nodir-work"))
	list, err := st.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("want empty, got %v", list)
	}
}

func TestListNewestFirst(t *testing.T) {
	st, _ := NewStore(t.TempDir())
	a, _ := st.Create("a")
	b, _ := st.Create("b")
	// Bump b to be newer via rename (updates UpdatedAt).
	if _, err := st.Rename(b.ID, "b2"); err != nil {
		t.Fatal(err)
	}
	list, err := st.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("list = %v", list)
	}
	if list[0].ID != b.ID || list[1].ID != a.ID {
		t.Fatalf("order = %v", list)
	}
}

func TestDeleteIdempotent(t *testing.T) {
	st, _ := NewStore(t.TempDir())
	s, _ := st.Create("x")
	if err := st.Delete(s.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete(s.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Get(s.ID); err == nil {
		t.Fatal("want not-found after delete")
	}
}

func TestValidateIDRejectsTraversal(t *testing.T) {
	for _, bad := range []string{"", "../x", "a/b", ".", "a/b.json", strings.Repeat("a", 65)} {
		if err := ValidateID(bad); err == nil {
			t.Fatalf("want error for %q", bad)
		}
	}
	st, _ := NewStore(t.TempDir())
	if _, err := st.Get("../x"); err == nil {
		t.Fatal("want error for traversal")
	}
	if err := st.Delete("a/b"); err == nil {
		t.Fatal("want error for slash")
	}
}

func TestRename(t *testing.T) {
	st, _ := NewStore(t.TempDir())
	s, _ := st.Create("old")
	got, err := st.Rename(s.ID, "new title")
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "new title" {
		t.Fatalf("title = %q", got.Title)
	}
	if _, err := st.Rename(s.ID, "  "); err == nil {
		t.Fatal("want error for empty title")
	}
}

func TestDefaultTitle(t *testing.T) {
	if got := DefaultTitle(""); got != "New chat" {
		t.Fatalf("empty = %q", got)
	}
	if got := DefaultTitle("hi"); got != "hi" {
		t.Fatalf("short = %q", got)
	}
	long := "this is a very long prompt that should be truncated by the default title logic"
	got := DefaultTitle(long)
	if len([]rune(got)) != 25 || !strings.HasSuffix(got, "…") { // 24 + …
		t.Fatalf("long = %q", got)
	}
	multi := "  hello   \n  world  "
	if got := DefaultTitle(multi); got != "hello world" {
		t.Fatalf("ws = %q", got)
	}
}

func TestSavePersistsMessages(t *testing.T) {
	st, _ := NewStore(t.TempDir())
	s, _ := st.Create("t")
	s.Messages = []llm.Message{
		{Role: "user", Content: "hi"},
		{Role: "assistant", Content: "hello"},
		{Role: "tool", Content: "out", Name: "shell", ToolCallID: "c1"},
	}
	if err := st.Save(s); err != nil {
		t.Fatal(err)
	}
	got, err := st.Get(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != 3 || got.Messages[2].ToolCallID != "c1" {
		t.Fatalf("messages = %+v", got.Messages)
	}
	list, _ := st.List()
	if len(list) != 1 || list[0].MessageCount != 3 {
		t.Fatalf("list = %+v", list)
	}
}

func TestNoHomeDirLeak(t *testing.T) {
	st, _ := NewStore(t.TempDir())
	if strings.Contains(st.Dir(), os.Getenv("HOME")) && os.Getenv("HOME") != "" {
		// TempDir is already outside HOME on some CI; the point is the suffix.
		t.Logf("dir = %q (temp ok)", st.Dir())
	}
	if !strings.Contains(st.Dir(), ".qwork") {
		t.Fatalf("dir must stay under workdir/.qwork, got %q", st.Dir())
	}
}

func TestCreateMintsCacheSessionID(t *testing.T) {
	st, _ := NewStore(t.TempDir())
	s, _ := st.Create("c")
	if s.CacheSessionID == "" {
		t.Fatal("Create should mint cache_session_id")
	}
	got, _ := st.Get(s.ID)
	if got.CacheSessionID != s.CacheSessionID {
		t.Fatalf("cache id roundtrip = %q vs %q", got.CacheSessionID, s.CacheSessionID)
	}
	// The base identity must never reach API responses.
	pub := got.PublicView()
	if pub.CacheSessionID != "" {
		t.Fatalf("PublicView leaked cache id: %q", pub.CacheSessionID)
	}
	if pub.ID != got.ID || pub.Title != got.Title {
		t.Fatalf("PublicView changed public fields: %+v", pub)
	}
	// PublicView is a copy: clearing it must not clear the stored session.
	if got.CacheSessionID == "" {
		t.Fatal("PublicView mutated the source session")
	}
}

func TestInternalImageHistory(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Create("images")
	if err != nil {
		t.Fatal(err)
	}
	s.Messages = []llm.Message{
		{Role: "user", Content: llm.ToolImagePrompt},
		{Role: "tool", Content: "image.png"},
		{Role: "user", Content: llm.ToolImagePrompt},
		{Role: "assistant", Content: "done"},
		{Role: "user", Content: "explicit marker", Internal: true},
	}
	if err := store.Save(s); err != nil {
		t.Fatal(err)
	}
	saved, err := store.Get(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	msgs := saved.PublicView().Messages
	if len(msgs) != 5 || msgs[0].Internal || !msgs[2].Internal || !msgs[4].Internal || msgs[3].Content != "done" {
		t.Fatalf("unexpected transcript: %+v", msgs)
	}
}

func TestPinnedSessions(t *testing.T) {
	root := t.TempDir()
	st, _ := NewStore(root)
	a, _ := st.Create("a")
	b, _ := st.Create("b")
	c, _ := st.Create("c")
	b.UpdatedAt = a.UpdatedAt.Add(1)
	c.UpdatedAt = b.UpdatedAt.Add(1)
	for _, sess := range []*Session{a, b} {
		if err := st.SetPinned(sess.ID, true); err != nil {
			t.Fatal(err)
		}
		if err := st.Save(sess); err != nil {
			t.Fatal(err)
		}
		if err := st.Delete(sess.ID); err != ErrPinned {
			t.Fatalf("delete = %v", err)
		}
	}
	if err := st.Save(c); err != nil {
		t.Fatal(err)
	}
	st, _ = NewStore(root)
	rows, err := st.List()
	if err != nil || len(rows) != 3 || rows[0].ID != b.ID || rows[1].ID != a.ID || !rows[1].Pinned || rows[2].Pinned {
		t.Fatalf("pinned list = %v, %v", rows, err)
	}
	if err := st.SetPinned(b.ID, false); err != nil {
		t.Fatal(err)
	}
	rows, err = st.List()
	if err != nil || len(rows) != 3 || rows[0].ID != a.ID || rows[1].ID != c.ID || rows[2].Pinned {
		t.Fatalf("after unpin = %v, %v", rows, err)
	}
}
