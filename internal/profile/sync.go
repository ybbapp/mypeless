package profile

import (
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"os"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/profile/syncpath"
)

func validSyncRelPath(rel string) bool { return syncpath.Valid(rel) }

func (store *Store) syncRoot(create bool) (*os.Root, error) {
	info, err := os.Lstat(store.dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, os.ErrInvalid
	}
	root, err := os.OpenRoot(store.dir)
	if err != nil {
		return nil, err
	}
	info, err = root.Lstat("scenes")
	if errors.Is(err, os.ErrNotExist) {
		err = nil
		if create {
			err = root.Mkdir("scenes", 0700)
		}
	} else if err == nil && !info.IsDir() {
		err = os.ErrInvalid
	}
	if err != nil {
		root.Close()
		return nil, err
	}
	return root, nil
}

func (store *Store) SyncableFiles() (map[string][]byte, error) {
	root, err := store.syncRoot(false)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), "scenes")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	names := []string{"polish.md", "vocabulary.md", syncpath.MaintenanceState, syncpath.VocabFeedback}
	for _, entry := range entries {
		if rel := "scenes/" + entry.Name(); validSyncRelPath(rel) {
			names = append(names, rel)
		}
	}
	files := make(map[string][]byte, len(names))
	for _, rel := range names {
		info, err := root.Lstat(rel)
		if errors.Is(err, os.ErrNotExist) && !syncpath.Scene(rel) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() || info.Size() > syncpath.MaxBytes {
			return nil, os.ErrInvalid
		}
		file, err := root.Open(rel)
		if err != nil {
			return nil, err
		}
		opened, err := file.Stat()
		if err != nil || !os.SameFile(info, opened) {
			file.Close()
			return nil, os.ErrInvalid
		}
		data, err := io.ReadAll(io.LimitReader(file, syncpath.MaxBytes+1))
		file.Close()
		if err != nil {
			return nil, err
		}
		if len(data) > syncpath.MaxBytes || !utf8.Valid(data) {
			return nil, os.ErrInvalid
		}
		files[rel] = data
	}
	return files, nil
}

func (store *Store) ApplySyncedFile(rel string, data []byte) error {
	if !validSyncRelPath(rel) || len(data) > syncpath.MaxBytes || !utf8.Valid(data) {
		return os.ErrInvalid
	}
	if syncpath.Scene(rel) {
		if _, err := parseRule(rel, string(data)); err != nil {
			return err
		}
	}
	return store.updateSyncedFile(rel, data, false)
}

func (store *Store) DeleteSyncedFile(rel string) error {
	if !syncpath.Scene(rel) {
		return os.ErrInvalid
	}
	return store.updateSyncedFile(rel, nil, true)
}

func (store *Store) updateSyncedFile(rel string, data []byte, deleted bool) error {
	root, err := store.syncRoot(true)
	if err != nil {
		return err
	}
	defer root.Close()
	info, err := root.Lstat(rel)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if info != nil && !info.Mode().IsRegular() {
		return os.ErrInvalid
	}
	if deleted {
		if err = root.Remove(rel); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else {
		temp := ".sync-" + rand.Text()
		file, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		defer root.Remove(temp)
		_, err = file.Write(data)
		closeErr := file.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		if err = root.Rename(temp, rel); err != nil {
			return err
		}
	}
	_, err = store.Reload()
	return err
}
