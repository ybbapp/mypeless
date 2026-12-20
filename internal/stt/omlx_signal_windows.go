//go:build windows

package stt

import (
	"os"
	"syscall"
)

func signalOSProcess(pid int, sig syscall.Signal) error {
	proc, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return proc.Signal(sig)
}
