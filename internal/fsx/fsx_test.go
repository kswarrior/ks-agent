package fsx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPathJail(t *testing.T) {
	root := t.TempDir()
	for _, rel := range []string{"../escape", "/etc/passwd", "a/../../escape"} {
		if _, err := Resolve(root, rel); err == nil {
			t.Fatalf("expected %q to be rejected", rel)
		}
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := Resolve(root, "link/secret.txt"); err == nil {
		t.Fatal("expected symlink escape to be rejected")
	}
}

func TestReadWriteEditAndGrep(t *testing.T) {
	root := t.TempDir()
	if err := Write(root, "notes/a.txt", "hello world\n", false); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := Write(root, "notes/a.txt", "second line\n", true); err != nil {
		t.Fatalf("append: %v", err)
	}
	content, err := Read(root, "notes/a.txt")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if content.Content != "hello world\nsecond line\n" {
		t.Fatalf("content = %q", content.Content)
	}
	count, err := Edit(root, "notes/a.txt", "world", "there", false)
	if err != nil || count != 1 {
		t.Fatalf("edit count = %d, err = %v", count, err)
	}
	matches, err := Grep(root, ".", "second", false, false, 10)
	if err != nil || len(matches) != 1 {
		t.Fatalf("grep matches = %#v, err = %v", matches, err)
	}
	if !strings.Contains(matches[0].Content, "second line") {
		t.Fatalf("unexpected match: %#v", matches[0])
	}
	listing, err := List(root, ".")
	if err != nil || len(listing.Entries) != 1 || listing.Entries[0].Type != "dir" {
		t.Fatalf("listing = %#v, err = %v", listing, err)
	}
}
