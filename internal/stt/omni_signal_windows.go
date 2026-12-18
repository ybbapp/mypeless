//go:build windows

package stt

import "os"

var omniTerminateSignal os.Signal = os.Kill
