//go:build darwin || linux || freebsd

package cli

import (
	"fmt"
	"os"
	"syscall"
)

// A short, private directory works across GUI and terminal TMPDIR values
// and stays below macOS's sockaddr_un limit even for long home paths.
func runtimeDir() string { return fmt.Sprintf("/tmp/mypeless-cli-%d", os.Geteuid()) }

func checkDir() error {
	info, err := os.Lstat(runtimeDir())
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return os.ErrPermission
	}
	return nil
}

func acquire(path string) (*os.File, error) {
	if err := os.Mkdir(runtimeDir(), 0700); err != nil && !os.IsExist(err) {
		return nil, err
	}
	if err := checkDir(); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path+".lock", os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}
