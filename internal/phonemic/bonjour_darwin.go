//go:build darwin

package phonemic

import (
	"log"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ybbapp/mypeless/internal/buildinfo"
)

type dnsSDAPI struct {
	register      func(*uintptr, uint32, uint32, uintptr, string, uintptr, uintptr, uint16, uint16, uintptr, uintptr, uintptr) int32
	browse        func(*uintptr, uint32, uint32, string, uintptr, uintptr, uintptr) int32
	resolve       func(*uintptr, uint32, uint32, string, string, string, uintptr, uintptr) int32
	getAddrInfo   func(*uintptr, uint32, uint32, uint32, string, uintptr, uintptr) int32
	processResult func(uintptr) int32
	sockFD        func(uintptr) int32
	deallocate    func(uintptr)
	poll          func(unsafe.Pointer, uint32, int32) int32
}

var loadDNSSDAPI = sync.OnceValues(func() (*dnsSDAPI, error) {
	sys, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	api := &dnsSDAPI{}
	purego.RegisterLibFunc(&api.register, sys, "DNSServiceRegister")
	purego.RegisterLibFunc(&api.browse, sys, "DNSServiceBrowse")
	purego.RegisterLibFunc(&api.resolve, sys, "DNSServiceResolve")
	purego.RegisterLibFunc(&api.getAddrInfo, sys, "DNSServiceGetAddrInfo")
	purego.RegisterLibFunc(&api.processResult, sys, "DNSServiceProcessResult")
	purego.RegisterLibFunc(&api.sockFD, sys, "DNSServiceRefSockFD")
	purego.RegisterLibFunc(&api.deallocate, sys, "DNSServiceRefDeallocate")
	purego.RegisterLibFunc(&api.poll, sys, "poll")
	return api, nil
})

func registerBonjour(hostName string, port int) func() {
	channel, rid, ok := currentBonjourMeta()
	if !ok {
		channel = bonjourChannel(buildinfo.Channel)
	}
	version, protocol := currentBonjourVersion()
	return registerBonjourWithMeta(hostName, port, channel, rid, version, protocol)
}

func registerBonjourWithMeta(hostName string, port int, channel, rid, version string, protocol int) func() {
	if port < 1 || port > 65535 {
		return func() {}
	}
	api, err := loadDNSSDAPI()
	if err != nil {
		log.Printf("phonemic bonjour unavailable: %v", err)
		return func() {}
	}
	instance := strings.TrimSpace(strings.TrimSuffix(hostName, ".local"))
	var nameBytes []byte
	var namePtr uintptr
	if instance != "" {
		if len(instance) > 63 {
			instance = instance[:63]
		}
		nameBytes = append([]byte(instance), 0)
		namePtr = uintptr(unsafe.Pointer(&nameBytes[0]))
	}
	txt := encodeTXTRecord(bonjourTXTEntriesWithVersion(hostName, channel, rid, version, protocol))
	var txtPtr uintptr
	if len(txt) > 0 {
		txtPtr = uintptr(unsafe.Pointer(&txt[0]))
	}
	netPort := uint16(port)<<8 | uint16(port)>>8
	var ref uintptr
	code := api.register(&ref, 0, 0, namePtr, bonjourServiceType, 0, 0, netPort, uint16(len(txt)), txtPtr, 0, 0)
	runtime.KeepAlive(nameBytes)
	runtime.KeepAlive(txt)
	if code != 0 || ref == 0 {
		log.Printf("phonemic bonjour register %s:%d failed: %d", bonjourServiceType, port, code)
		return func() {}
	}
	var once sync.Once
	return func() {
		once.Do(func() { api.deallocate(ref) })
	}
}
