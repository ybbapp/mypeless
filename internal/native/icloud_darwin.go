package native

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

type renameAt func(int32, string, int32, string, uint32) int32

var loadRenameAt = sync.OnceValues(func() (renameAt, error) {
	address, err := purego.Dlsym(purego.RTLD_DEFAULT, "renameatx_np")
	if err != nil {
		return nil, err
	}
	var rename renameAt
	purego.RegisterFunc(&rename, address)
	return rename, nil
})

func RenameExclusive(dir *os.File, from, to string) error {
	if filepath.Base(from) != from || filepath.Base(to) != to {
		return os.ErrInvalid
	}
	rename, err := loadRenameAt()
	if err != nil {
		return err
	}
	const renameExcl = 0x4
	fd := int32(dir.Fd())
	result := rename(fd, from, fd, to, renameExcl)
	runtime.KeepAlive(dir)
	if result != 0 {
		return errors.New("exclusive file publication failed")
	}
	return nil
}

func ICloudDrivePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, "Library", "Mobile Documents", "com~apple~CloudDocs")
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", os.ErrNotExist
	}
	return filepath.Join(dir, "Mypeless"), nil
}

func DownloadICloudItem(path string) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("iCloud unavailable")
		}
	}()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if _, err = loadMacAPI(); err != nil {
		return err
	}
	defer autoreleasePool()()
	manager := send[objc.ID](class("NSFileManager"), "defaultManager")
	url := send[objc.ID](class("NSURL"), "fileURLWithPath:", nsString(path))
	if manager == 0 || url == 0 || !send[bool](manager, "startDownloadingUbiquitousItemAtURL:error:", url, uintptr(0)) {
		return errors.New("iCloud download unavailable")
	}
	return nil
}
