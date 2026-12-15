package vault

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsSharingViolation(t *testing.T) {
	v, e := New(t.TempDir())
	check(t, e)
	dir := t.TempDir()
	path := filepath.Join(dir, "檔案 test.txt")
	check(t, os.WriteFile(path, []byte("before"), 0600))
	before, e := v.Capture("main", dir, "reply")
	check(t, e)
	name, e := windows.UTF16PtrFromString(path)
	check(t, e)
	h, e := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	check(t, e)
	_, err := v.Capture("main", dir, "delete")
	check(t, windows.CloseHandle(h))
	if err == nil {
		t.Fatal("exclusive file handle ignored")
	}
	c, e := v.Read()
	check(t, e)
	if c.Heads["main"] != before.ID {
		t.Fatal("failed scan advanced head")
	}
	check(t, os.Chmod(path, 0400))
	defer os.Chmod(path, 0600)
	if e = v.copyFile(dir, "檔案 test.txt", c.Revisions[before.Files["檔案 test.txt"]]); e == nil {
		t.Fatal("replaced read-only file")
	}
}
