//go:build !windows

package stt

import "syscall"

func signalOSProcess(pid int, sig syscall.Signal) error {
	return syscall.Kill(pid, sig)
}
