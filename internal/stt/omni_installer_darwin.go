//go:build darwin

package stt

import (
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

const omniQuarantineAttr = "com.apple.quarantine"

func removeQuarantine(path string) error {
	p, err := syscall.BytePtrFromString(path)
	if err != nil {
		return err
	}
	attr, err := syscall.BytePtrFromString(omniQuarantineAttr)
	if err != nil {
		return err
	}
	_, _, errno := syscall.Syscall(syscall.SYS_REMOVEXATTR, uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(attr)), 0)
	if errno == 0 || errors.Is(errno, syscall.ENOATTR) || errors.Is(errno, syscall.ENOENT) || errors.Is(errno, syscall.ENOTSUP) {
		return nil
	}
	return errno
}

func detectTotalRAMBytes() uint64 {
	out, err := exec.Command("/usr/sbin/sysctl", "-n", "hw.memsize").Output()
	if err != nil {
		return 0
	}
	size, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return 0
	}
	return size
}
