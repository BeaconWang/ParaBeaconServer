package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestFileManager(t *testing.T) *FileManager {
	t.Helper()
	manager, err := NewFileManager(filepath.Join(t.TempDir(), "files"))
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}
	return manager
}

func TestFileManagerCreatesUploadsListsAndDeletes(t *testing.T) {
	manager := newTestFileManager(t)
	ctx := context.Background()

	created, err := manager.CreateDirectory(ctx, "/docs/2026")
	if err != nil {
		t.Fatalf("CreateDirectory() error = %v", err)
	}
	if created.Path != "/docs/2026" || created.Kind != "directory" {
		t.Fatalf("created directory = %#v", created)
	}

	entry, err := manager.Upload(ctx, "/docs/2026", "notes.txt", strings.NewReader("hello parabeacon"))
	if err != nil {
		t.Fatalf("Upload() error = %v", err)
	}
	if entry.Path != "/docs/2026/notes.txt" || entry.Kind != "file" || entry.Size != int64(len("hello parabeacon")) {
		t.Fatalf("uploaded entry = %#v", entry)
	}

	listing, err := manager.List(ctx, "/docs/2026")
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if listing.Path != "/docs/2026" || len(listing.Entries) != 1 || listing.Entries[0].Name != "notes.txt" {
		t.Fatalf("listing = %#v", listing)
	}

	file, info, err := manager.Open(ctx, "/docs/2026/notes.txt")
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	content, err := io.ReadAll(file)
	_ = file.Close()
	if err != nil || string(content) != "hello parabeacon" {
		t.Fatalf("downloaded content = %q, error = %v", string(content), err)
	}
	if info.Size() != int64(len("hello parabeacon")) {
		t.Fatalf("downloaded size = %d", info.Size())
	}

	if err := manager.Delete(ctx, "/docs/2026/notes.txt"); err != nil {
		t.Fatalf("Delete() file error = %v", err)
	}
	if _, _, err := manager.Open(ctx, "/docs/2026/notes.txt"); !errors.Is(err, ErrFileManagerNotFound) {
		t.Fatalf("Open() deleted file error = %v, want ErrFileManagerNotFound", err)
	}

	if err := manager.Delete(ctx, "/docs"); err != nil {
		t.Fatalf("Delete() directory error = %v", err)
	}
	if _, err := os.Lstat(filepath.Join(manager.root, "docs")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted directory still exists: %v", err)
	}
}

func TestFileManagerOverwritesExistingFile(t *testing.T) {
	manager := newTestFileManager(t)
	ctx := context.Background()
	if _, err := manager.Upload(ctx, "", "readme.md", strings.NewReader("first")); err != nil {
		t.Fatalf("first Upload() error = %v", err)
	}
	if _, err := manager.Upload(ctx, "", "readme.md", strings.NewReader("second version")); err != nil {
		t.Fatalf("second Upload() error = %v", err)
	}
	file, _, err := manager.Open(ctx, "/readme.md")
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer file.Close()
	content, _ := io.ReadAll(file)
	if string(content) != "second version" {
		t.Fatalf("content after overwrite = %q", string(content))
	}
}

func TestFileManagerRejectsConflictingDirectoryName(t *testing.T) {
	manager := newTestFileManager(t)
	ctx := context.Background()
	if _, err := manager.CreateDirectory(ctx, "/shared"); err != nil {
		t.Fatalf("CreateDirectory() error = %v", err)
	}
	if _, err := manager.CreateDirectory(ctx, "/shared"); !errors.Is(err, ErrFileManagerConflict) {
		t.Fatalf("duplicate CreateDirectory() error = %v, want ErrFileManagerConflict", err)
	}
	if _, err := manager.Upload(ctx, "", "shared", strings.NewReader("x")); !errors.Is(err, ErrFileManagerConflict) {
		t.Fatalf("Upload() over directory error = %v, want ErrFileManagerConflict", err)
	}
}

func TestFileManagerRejectsTraversalAndHiddenNames(t *testing.T) {
	manager := newTestFileManager(t)
	ctx := context.Background()
	if _, err := manager.Upload(ctx, "", "keep.txt", strings.NewReader("safe")); err != nil {
		t.Fatalf("Upload() error = %v", err)
	}

	for _, target := range []string{"/../keep.txt", "/a/../../keep.txt", "..", "/..", "/a/../.."} {
		if _, _, err := manager.Open(ctx, target); !errors.Is(err, ErrFileManagerInvalidPath) {
			t.Errorf("Open(%q) error = %v, want ErrFileManagerInvalidPath", target, err)
		}
		if err := manager.Delete(ctx, target); !errors.Is(err, ErrFileManagerInvalidPath) {
			t.Errorf("Delete(%q) error = %v, want ErrFileManagerInvalidPath", target, err)
		}
	}

	for _, name := range []string{"..", ".", ".hidden", "../escape.txt", "a/b.txt", "bad\x00name", strings.Repeat("x", MaxFileManagerNameLength+1)} {
		if _, err := manager.Upload(ctx, "", name, strings.NewReader("x")); !errors.Is(err, ErrFileManagerInvalidPath) {
			t.Errorf("Upload(%q) error = %v, want ErrFileManagerInvalidPath", name, err)
		}
	}

	if _, err := manager.Upload(ctx, "../outside", "escape.txt", strings.NewReader("x")); !errors.Is(err, ErrFileManagerInvalidPath) {
		t.Fatalf("Upload() into traversal directory error = %v, want ErrFileManagerInvalidPath", err)
	}
	if _, err := os.Lstat(filepath.Join(manager.root, "..", "escape.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("upload escaped the storage root: %v", err)
	}
}

func TestFileManagerRejectsSymlinkEscape(t *testing.T) {
	manager := newTestFileManager(t)
	ctx := context.Background()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("top secret"), 0o600); err != nil {
		t.Fatalf("write secret: %v", err)
	}
	link := filepath.Join(manager.root, "linked")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	listing, err := manager.List(ctx, "")
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(listing.Entries) != 0 {
		t.Fatalf("listing exposed symlink entries: %#v", listing.Entries)
	}
	if _, _, err := manager.Open(ctx, "/linked/secret.txt"); !errors.Is(err, ErrFileManagerInvalidPath) {
		t.Fatalf("Open() through symlink error = %v, want ErrFileManagerInvalidPath", err)
	}
	if _, err := manager.Upload(ctx, "/linked", "planted.txt", bytes.NewBufferString("x")); !errors.Is(err, ErrFileManagerInvalidPath) {
		t.Fatalf("Upload() through symlink error = %v, want ErrFileManagerInvalidPath", err)
	}
	if err := manager.Delete(ctx, "/linked"); !errors.Is(err, ErrFileManagerInvalidPath) {
		t.Fatalf("Delete() of symlink error = %v, want ErrFileManagerInvalidPath", err)
	}
	if _, err := os.Lstat(filepath.Join(outside, "planted.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("upload escaped through symlink: %v", err)
	}
}
