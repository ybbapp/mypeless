package agentcli

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	backupPath   = ".last-backup/snapshot.json"
	feedbackPath = "vocab-feedback.json"
)

var ErrNoBackup = errors.New("no maintenance changes to revert")

type runBackup struct {
	dir    string
	Before map[string][]byte
	// Empty digest means the agent deleted this file. Only changed files participate.
	Changed map[string]string
}

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func backupFiles(dir string, snap workSnapshot) (map[string][]byte, error) {
	if snap.incomplete {
		return nil, errors.New("incomplete maintenance snapshot")
	}
	files := maps.Clone(snap.markdown)
	path := filepath.Join(dir, feedbackPath)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return files, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, os.ErrInvalid
	}
	files[feedbackPath], err = os.ReadFile(path)
	return files, err
}

// A single archive avoids exposing backup Markdown to profile scans and diffs.
func (b *runBackup) save() ([]byte, error) {
	data, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(b.dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := root.MkdirAll(filepath.Dir(backupPath), 0700); err != nil {
		return nil, err
	}
	return data, replaceFile(root, backupPath, data)
}

func replaceFile(root *os.Root, path string, data []byte) error {
	temp := filepath.Join(filepath.Dir(path), ".restore-"+rand.Text())
	f, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return root.Rename(temp, path)
}

func (runner *Runner) prepareBackup(dir string, before *workSnapshot) error {
	files, err := backupFiles(dir, *before)
	if err != nil {
		return err
	}
	b := &runBackup{dir: dir, Before: files}
	data, err := b.save()
	if err != nil {
		return err
	}
	// Include our own write in the baseline for the no-changes fallback guard.
	before.other[filepath.Join(dir, backupPath)] = sha256.Sum256(data)
	runner.backup = b
	return nil
}

func (runner *Runner) finishBackup(after workSnapshot) bool {
	b := runner.backup
	files, err := backupFiles(b.dir, after)
	if err != nil {
		return false
	}
	b.Changed = make(map[string]string)
	for _, path := range diffFiles(b.Before, files).ChangedFiles {
		b.Changed[path] = ""
		if data, ok := files[path]; ok {
			b.Changed[path] = digest(data)
		}
	}
	if len(b.Changed) == 0 {
		return false
	}
	// The in-memory snapshot remains usable if the disk fills after launch.
	_, _ = b.save()
	return true
}

func (runner *Runner) RevertLastRun() error {
	runner.mu.Lock()
	if runner.cancel != nil || runner.queued != nil || runner.reverting {
		runner.mu.Unlock()
		return ErrBusy
	}
	runner.reverting = true
	b := runner.backup
	runner.mu.Unlock()
	var err error
	if b == nil {
		b = &runBackup{dir: filepath.Join(runner.manager.home, ".mypeless")}
		var data []byte
		if runner.manager.home == "" {
			err = ErrNoBackup
		} else {
			data, err = os.ReadFile(filepath.Join(b.dir, backupPath))
		}
		if errors.Is(err, os.ErrNotExist) {
			err = ErrNoBackup
		}
		if err == nil {
			err = json.Unmarshal(data, b)
		}
	}
	if err == nil {
		err = b.restore(runner.Reload)
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	runner.reverting = false
	if err == nil {
		runner.backup = &runBackup{}
		runner.state.CanRevert = false
		runner.publishLocked()
	}
	return err
}

func (b *runBackup) restore(reload func() error) error {
	if len(b.Changed) == 0 {
		return ErrNoBackup
	}
	root, err := os.OpenRoot(b.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	paths := slices.Sorted(maps.Keys(b.Changed))
	current := make(map[string][]byte)
	// Validate every target before the first rename. Keep the post-run contents
	// for compensating writes if a later rename or profile reload fails.
	for _, path := range paths {
		if !filepath.IsLocal(path) || filepath.Clean(path) != path ||
			path != feedbackPath && !strings.EqualFold(filepath.Ext(path), ".md") {
			return os.ErrInvalid
		}
		info, err := root.Lstat(path)
		if errors.Is(err, os.ErrNotExist) && b.Changed[path] == "" {
			if _, exists := b.Before[path]; !exists {
				return os.ErrInvalid
			}
			if err := root.MkdirAll(filepath.Dir(path), 0700); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return os.ErrInvalid
		}
		data, err := root.ReadFile(path)
		if err != nil {
			return err
		}
		if digest(data) != b.Changed[path] {
			return fmt.Errorf("%s changed since maintenance", path)
		}
		current[path] = data
	}
	apply := func(path string, files map[string][]byte) error {
		if data, ok := files[path]; ok {
			return replaceFile(root, path, data)
		}
		return root.Remove(path)
	}
	rollback := func(count int, cause error) error {
		for _, path := range slices.Backward(paths[:count]) {
			cause = errors.Join(cause, apply(path, current))
		}
		return cause
	}
	for i, path := range paths {
		if err := apply(path, b.Before); err != nil {
			return rollback(i, err)
		}
	}
	if reload != nil {
		if err := reload(); err != nil {
			return rollback(len(paths), err)
		}
	}
	// The changed-file fingerprints also prevent replay of an already used backup.
	_ = root.Remove(backupPath)
	return nil
}
