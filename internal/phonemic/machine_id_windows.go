package phonemic

import (
	"os"
	"strings"
	"syscall"
	"unsafe"
)

func readMachineID() (string, error) {
	key, _ := syscall.UTF16PtrFromString(`SOFTWARE\Microsoft\Cryptography`)
	name, _ := syscall.UTF16PtrFromString("MachineGuid")
	var data [128]uint16
	size := uint32(unsafe.Sizeof(data))
	result, _, _ := syscall.NewLazyDLL("advapi32.dll").NewProc("RegGetValueW").Call(0x80000002, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(name)), 0x10002, 0, uintptr(unsafe.Pointer(&data[0])), uintptr(unsafe.Pointer(&size)))
	if id := strings.TrimSpace(syscall.UTF16ToString(data[:])); result == 0 && id != "" {
		return id, nil
	}
	host, err := os.Hostname()
	if err != nil {
		return "", err
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return host + ":" + dir, nil
}
