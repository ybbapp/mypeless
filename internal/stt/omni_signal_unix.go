//go:build !windows

package stt

import (
	"os"
	"syscall"
)

var omniTerminateSignal os.Signal = syscall.SIGTERM
