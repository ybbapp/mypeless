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

	// RUSAGE_INFO_V4 and struct rusage_info_v4 layout verified against macOS SDK
	// <sys/resource.h> on both arm64 and x86_64 (_Static_assert passed):
	//   RUSAGE_INFO_V4                          = 4
	//   sizeof(struct rusage_info_v4)           = 296
	//   _Alignof(struct rusage_info_v4)         = 8
	//   offsetof(ri_resident_size)              = 64  (uint64)
	//   offsetof(ri_phys_footprint)             = 72  (uint64)
	//   offsetof(ri_lifetime_max_phys_footprint)= 240 (uint64)
	darwinRusageInfoV4                      = 4
	rusageInfoV4Size                        = 296
	rusageInfoV4PhysFootprintOffset         = 72
	rusageInfoV4LifetimeMaxPhysFootprintOff = 240
)

// procTaskInfo matches Darwin's `struct proc_taskinfo` from <sys/proc_info.h>.
// Used only as a fallback when proc_pid_rusage fails.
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
	libSystemOnce     sync.Once
	procPIDRusageFn   func(pid int32, flavor int32, buffer unsafe.Pointer) int32
	procPIDInfoFn     func(pid int32, flavor int32, arg uint64, buffer unsafe.Pointer, buffersize int32) int32
)

func loadDarwinProcFns() (
	func(pid int32, flavor int32, buffer unsafe.Pointer) int32,
	func(pid int32, flavor int32, arg uint64, buffer unsafe.Pointer, buffersize int32) int32,
) {
	libSystemOnce.Do(func() {
		lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_LAZY|purego.RTLD_LOCAL)
		if err != nil {
			return
		}
		purego.RegisterLibFunc(&procPIDRusageFn, lib, "proc_pid_rusage")
		purego.RegisterLibFunc(&procPIDInfoFn, lib, "proc_pidinfo")
	})
	return procPIDRusageFn, procPIDInfoFn
}

func bytesToMB(b uint64) int {
	if b == 0 {
		return 0
	}
	mb := int((b + bytesPerMB/2) / bytesPerMB)
	if mb < 1 {
		return 1
	}
	return mb
}

// readProcessMemoryMB returns the process physical memory footprint and
// lifetime peak footprint in MB via proc_pid_rusage(RUSAGE_INFO_V4), which
// accounts for Apple Silicon Metal/IOAccelerator unified memory. If
// proc_pid_rusage fails or returns zero, it falls back to
// proc_pidinfo(PROC_PIDTASKINFO).
func readProcessMemoryMB(pid int) (memMB, peakMB int) {
	if pid <= 0 {
		return 0, 0
	}
	rusageFn, infoFn := loadDarwinProcFns()
	if rusageFn != nil {
		var buf [rusageInfoV4Size / 8]uint64
		if rusageFn(int32(pid), darwinRusageInfoV4, unsafe.Pointer(&buf[0])) == 0 {
			footprint := buf[rusageInfoV4PhysFootprintOffset/8]
			lifetimeMax := buf[rusageInfoV4LifetimeMaxPhysFootprintOff/8]
			if footprint > 0 {
				memMB = bytesToMB(footprint)
				peakMB = bytesToMB(lifetimeMax)
				if peakMB < memMB {
					peakMB = memMB
				}
				return memMB, peakMB
			}
		}
	}
	if infoFn == nil {
		return 0, 0
	}
	var info procTaskInfo
	size := int32(unsafe.Sizeof(info))
	n := infoFn(int32(pid), darwinProcPIDTaskInfo, 0, unsafe.Pointer(&info), size)
	if n != size || info.ResidentSize == 0 {
		return 0, 0
	}
	rssMB := bytesToMB(info.ResidentSize)
	return rssMB, rssMB
}
