//go:build darwin

package stt

import (
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	darwinProcPIDTaskInfo = 4
	bytesPerMB            = 1024 * 1024
)

// procTaskInfo matches Darwin's `struct proc_taskinfo` from <sys/proc_info.h>.
type procTaskInfo struct {
	VirtualSize      uint64
	ResidentSize     uint64
	TotalUser        uint64
	TotalSystem      uint64
	ThreadsUser      uint64
	ThreadsSystem    uint64
	Policy           int32
	Faults           int32
	Pageins          int32
	CowFaults        int32
	MessagesSent     int32
	MessagesReceived int32
	SyscallsMach     int32
	SyscallsUnix     int32
	CSW              int32
	ThreadNum        int32
	NumRunning       int32
	Priority         int32
}

var (
	procPIDInfoOnce sync.Once
	procPIDInfoFn   func(pid int32, flavor int32, arg uint64, buffer unsafe.Pointer, buffersize int32) int32
)

func loadProcPIDInfo() func(pid int32, flavor int32, arg uint64, buffer unsafe.Pointer, buffersize int32) int32 {
	procPIDInfoOnce.Do(func() {
		lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_LAZY|purego.RTLD_LOCAL)
		if err != nil {
			return
		}
		purego.RegisterLibFunc(&procPIDInfoFn, lib, "proc_pidinfo")
	})
	return procPIDInfoFn
}

func readProcessResidentMB(pid int) int {
	if pid <= 0 {
		return 0
	}
	fn := loadProcPIDInfo()
	if fn == nil {
		return 0
	}
	var info procTaskInfo
	size := int32(unsafe.Sizeof(info))
	n := fn(int32(pid), darwinProcPIDTaskInfo, 0, unsafe.Pointer(&info), size)
	if n != size || info.ResidentSize == 0 {
		return 0
	}
	mb := int((info.ResidentSize + bytesPerMB/2) / bytesPerMB)
	if mb < 1 {
		return 1
	}
	return mb
}
