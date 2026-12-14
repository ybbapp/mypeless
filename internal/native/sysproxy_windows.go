//go:build windows

package native

import (
	"syscall"
	"unsafe"
)

func loadSystemProxyConfig() systemProxyConfig {
	const internetSettings = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`
	pathPtr, err := syscall.UTF16PtrFromString(internetSettings)
	if err != nil {
		return systemProxyConfig{}
	}
	var key syscall.Handle
	if err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, pathPtr, 0, syscall.KEY_READ, &key); err != nil {
		return systemProxyConfig{}
	}
	defer syscall.RegCloseKey(key)

	if enabled, ok := readRegDWORD(key, "ProxyEnable"); !ok || enabled == 0 {
		return systemProxyConfig{}
	}
	server := readRegString(key, "ProxyServer")
	override := readRegString(key, "ProxyOverride")
	return parseWindowsProxy(server, override)
}

func readRegDWORD(key syscall.Handle, name string) (uint32, bool) {
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0, false
	}
	var typ, val uint32
	size := uint32(unsafe.Sizeof(val))
	if err := syscall.RegQueryValueEx(key, namePtr, nil, &typ, (*byte)(unsafe.Pointer(&val)), &size); err != nil {
		return 0, false
	}
	return val, typ == syscall.REG_DWORD
}

func readRegString(key syscall.Handle, name string) string {
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return ""
	}
	var typ, size uint32
	if err := syscall.RegQueryValueEx(key, namePtr, nil, &typ, nil, &size); err != nil || size == 0 {
		return ""
	}
	buf := make([]uint16, size/2+1)
	if err := syscall.RegQueryValueEx(key, namePtr, nil, &typ, (*byte)(unsafe.Pointer(&buf[0])), &size); err != nil {
		return ""
	}
	return syscall.UTF16ToString(buf)
}
