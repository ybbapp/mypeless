//go:build darwin || linux || freebsd

package stt

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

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
	lockPath := filepath.Join(dir, "server.lock")
	file, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer func() { _ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN) }()
	return fn()
}
