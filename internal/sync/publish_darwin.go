package sync

import (
	"os"

	"github.com/ybbapp/mypeless/internal/native"
)

func publishExclusive(dir *os.Root, tmp, name string) error {
	handle, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer handle.Close()
	return native.RenameExclusive(handle, tmp, name)
}
