//go:build darwin && !ios

package displayctrl

import (
	"bytes"
	"path"
	"strings"
	"time"
)

type i2c func(uintptr, uint32, uint32, *byte, uint32) int32

var (
	coreDisplay = framework("", "CoreDisplay")
	displayInfo = bind[func(uint32) uintptr](coreDisplay, "CoreDisplay_DisplayCreateInfoDictionary")
	vendor      = bind[flagFunc](cg, "CGDisplayVendorNumber")
	model       = bind[flagFunc](cg, "CGDisplayModelNumber")
	fromPath    = bind[func(uint32, uintptr) uint32](ioKit, "IORegistryEntryCopyFromPath")
	ioPath      = bind[func(uint32, string, *byte) int32](ioKit, "IORegistryEntryGetPath")
	property    = bind[func(uint32, uintptr, uintptr, uint32) uintptr](ioKit, "IORegistryEntryCreateCFProperty")
	match       = bind[func(string) uintptr](ioKit, "IOServiceMatching")
	services    = bind[func(uint32, uintptr, *uint32) int32](ioKit, "IOServiceGetMatchingServices")
	next        = bind[func(uint32) uint32](ioKit, "IOIteratorNext")
	drop        = bind[func(uint32) int32](ioKit, "IOObjectRelease")
	createAV    = bind[func(uintptr, uint32) uintptr](ioKit, "IOAVServiceCreateWithService")
	readI2C     = bind[i2c](ioKit, "IOAVServiceReadI2C")
	writeI2C    = bind[i2c](ioKit, "IOAVServiceWriteI2C")
)

func registryPath(service uint32) string {
	var b [4096]byte
	if ioPath(service, "IOService", &b[0]) != 0 {
		return ""
	}
	return string(bytes.TrimRight(b[:], "\x00"))
}

func attribute(service uint32, name string) string {
	k := makeString(0, name, utf8)
	defer release(k)
	v := property(service, k, 0, 0)
	defer release(v)
	return str(v)
}

// Match the CG framebuffer by registry path and EDID vendor/product bytes.
// Only a unique External proxy under the same display controller is usable.
func channel(id uint32) (uintptr, bool) {
	if displayInfo == nil || fromPath == nil {
		return 0, false
	}
	info := displayInfo(id)
	defer release(info)
	key := makeString(0, "IODisplayLocation", utf8)
	defer release(key)
	loc := get(info, key)
	if loc == 0 {
		return 0, false
	}
	adapter := fromPath(0, loc)
	if adapter == 0 {
		return 0, false
	}
	defer drop(adapter)
	edid := attribute(adapter, "EDID UUID")
	if !matchesEDID(edid, vendor(id), model(id)) {
		return 0, false
	}
	if createAV == nil || readI2C == nil || writeI2C == nil {
		return 0, true
	}
	root := path.Dir(registryPath(adapter))
	if root == "." || root == "/" {
		return 0, true
	}
	var iterator uint32
	matching := match("DCPAVServiceProxy")
	if matching == 0 || services(0, matching, &iterator) != 0 {
		return 0, true
	}
	defer drop(iterator)
	var av uintptr
	found := false
	for proxy := next(iterator); proxy != 0; proxy = next(iterator) {
		defer drop(proxy)
		if attribute(proxy, "Location") != "External" || !strings.HasPrefix(registryPath(proxy), root+"/") {
			continue
		}
		if found {
			release(av)
			return 0, true
		}
		found = true
		av = createAV(0, proxy)
	}
	return av, true
}

func send(av uintptr, data []byte) error {
	time.Sleep(50 * time.Millisecond)
	if writeI2C(av, 0x37, 0x51, &data[0], uint32(len(data))) != 0 {
		return ErrVerify
	}
	return nil
}

func query(av uintptr) (uint16, uint16, error) {
	for range 2 {
		if send(av, request(nil)) != nil {
			continue
		}
		time.Sleep(50 * time.Millisecond)
		var data [12]byte
		if readI2C(av, 0x37, 0x51, &data[0], 12) == 0 {
			if v, m, e := decode(data[:11]); e == nil {
				return v, m, nil
			}
		}
	}
	return 0, 0, ErrVerify
}
