package profile

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestSyncFiles(test *testing.T) {
	store := NewStore(test.TempDir())
	const rel = "scenes/微信.md"
	data := bytes.Repeat([]byte("x"), 64<<10)
	check(test, store.ApplySyncedFile(rel, data))
	path := filepath.Join(store.Dir(), rel)
	info, err := os.Stat(path)
	check(test, err)
	files, err := store.SyncableFiles()
	check(test, err)
	if info.Mode().Perm() != 0600 || !bytes.Equal(files[rel], data) {
		test.Fatal("bad mode or contents")
	}
	check(test, os.WriteFile(path, append(data, 'x'), 0600))
	if _, err := store.SyncableFiles(); err == nil {
		test.Fatal("oversized scene would look deleted")
	}
	check(test, store.DeleteSyncedFile(rel))
	check(test, store.DeleteSyncedFile(rel))
}

func TestSyncRejectsLinkedDirectory(test *testing.T) {
	store := NewStore(test.TempDir())
	check(test, os.Symlink(test.TempDir(), filepath.Join(store.Dir(), "scenes")))
	if _, err := store.SyncableFiles(); err == nil || store.ApplySyncedFile("scenes/x.md", nil) == nil || store.DeleteSyncedFile("scenes/x.md") == nil {
		test.Fatal("followed linked directory")
	}
}
