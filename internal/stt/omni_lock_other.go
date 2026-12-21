//go:build !darwin && !linux && !freebsd

package stt

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
)

var managedDirLockFallback sync.Mutex

func withManagedDirLock(dir string, create bool, fn func() error) error {
	if !filepath.IsAbs(dir) {
		return errors.New("sglang-omni: missing managed directory")
	}
	if info, err := os.Lstat(dir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("sglang-omni: private directory must not be a symlink")
		}
		if !info.IsDir() {
			return errors.New("sglang-omni: private directory is not a directory")
		}
	} else if os.IsNotExist(err) {
		if !create {
			return fn()
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	} else {
		return err
	}
	managedDirLockFallback.Lock()
	defer managedDirLockFallback.Unlock()
	return fn()
}
