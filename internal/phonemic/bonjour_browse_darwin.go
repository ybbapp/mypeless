//go:build darwin

package phonemic

import (
	"context"
	"log"
	"net/netip"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	dnsServiceFlagsMoreComing uint32 = 0x1
	dnsServiceFlagsAdd        uint32 = 0x2

	dnsServiceProtocolIPv4 uint32 = 0x1
	dnsServiceProtocolIPv6 uint32 = 0x2

	darwinPollIn   int16 = 0x0001
	darwinPollErr  int16 = 0x0008
	darwinPollHup  int16 = 0x0010
	darwinPollNval int16 = 0x0020
)

type darwinPollFD struct {
	FD      int32
	Events  int16
	Revents int16
}

type darwinBrowseHandler func(flags, ifaceIdx uint32, errCode int32, name, regtype, domain string)
type darwinResolveHandler func(flags, ifaceIdx uint32, errCode int32, hostTarget string, port int, txt map[string]string)
type darwinAddrHandler func(flags, ifaceIdx uint32, errCode int32, ip netip.Addr)

var (
	darwinCBOnce     sync.Once
	darwinBrowseCB   uintptr
	darwinResolveCB  uintptr
	darwinAddrInfoCB uintptr

	darwinHandleSeq  atomic.Uintptr
	darwinHandlesMu  sync.Mutex
	darwinBrowseMap  = make(map[uintptr]darwinBrowseHandler)
	darwinResolveMap = make(map[uintptr]darwinResolveHandler)
	darwinAddrMap    = make(map[uintptr]darwinAddrHandler)
)

func initDarwinDNSSDCallbacks() {
	darwinCBOnce.Do(func() {
		darwinBrowseCB = purego.NewCallback(func(
			_ uintptr,
			flags uint32,
			ifaceIdx uint32,
			errCode int32,
			serviceName unsafe.Pointer,
			regtype unsafe.Pointer,
			replyDomain unsafe.Pointer,
			ctxID uintptr,
		) {
			darwinHandlesMu.Lock()
			fn := darwinBrowseMap[ctxID]
			darwinHandlesMu.Unlock()
			if fn == nil {
				return
			}
			fn(flags, ifaceIdx, errCode, cString(serviceName), cString(regtype), cString(replyDomain))
		})

		darwinResolveCB = purego.NewCallback(func(
			_ uintptr,
			flags uint32,
			ifaceIdx uint32,
			errCode int32,
			_ unsafe.Pointer,
			hostTarget unsafe.Pointer,
			netPort uint16,
			txtLen uint16,
			txtRecord unsafe.Pointer,
			ctxID uintptr,
		) {
			darwinHandlesMu.Lock()
			fn := darwinResolveMap[ctxID]
			darwinHandlesMu.Unlock()
			if fn == nil {
				return
			}
			port := int(netPort>>8 | netPort<<8)
			var txt map[string]string
			if txtLen > 0 && txtRecord != nil {
				raw := unsafe.Slice((*byte)(txtRecord), int(txtLen))
				txt = decodeTXTRecord(raw)
			}
			fn(flags, ifaceIdx, errCode, cString(hostTarget), port, txt)
		})

		darwinAddrInfoCB = purego.NewCallback(func(
			_ uintptr,
			flags uint32,
			ifaceIdx uint32,
			errCode int32,
			_ unsafe.Pointer,
			sockaddrPtr unsafe.Pointer,
			_ uint32,
			ctxID uintptr,
		) {
			darwinHandlesMu.Lock()
			fn := darwinAddrMap[ctxID]
			darwinHandlesMu.Unlock()
			if fn == nil {
				return
			}
			ip, _ := parseDarwinSockaddr(sockaddrPtr)
			fn(flags, ifaceIdx, errCode, ip)
		})
	})
}

func cString(ptr unsafe.Pointer) string {
	if ptr == nil {
		return ""
	}
	const maxLen = 1024
	buf := make([]byte, 0, 64)
	for i := 0; i < maxLen; i++ {
		b := *(*byte)(unsafe.Add(ptr, i))
		if b == 0 {
			break
		}
		buf = append(buf, b)
	}
	return string(buf)
}

func parseDarwinSockaddr(ptr unsafe.Pointer) (netip.Addr, bool) {
	if ptr == nil {
		return netip.Addr{}, false
	}
	saLen := *(*uint8)(ptr)
	family := *(*uint8)(unsafe.Add(ptr, 1))
	switch int(family) {
	case syscall.AF_INET:
		if saLen < 8 {
			return netip.Addr{}, false
		}
		var b [4]byte
		copy(b[:], unsafe.Slice((*byte)(unsafe.Add(ptr, 4)), 4))
		return netip.AddrFrom4(b), true
	case syscall.AF_INET6:
		if saLen < 24 {
			return netip.Addr{}, false
		}
		var b [16]byte
		copy(b[:], unsafe.Slice((*byte)(unsafe.Add(ptr, 8)), 16))
		return netip.AddrFrom16(b).Unmap(), true
	default:
		return netip.Addr{}, false
	}
}

func browseBonjour(ctx context.Context, onEvent func(bonjourBrowseEvent)) {
	api, err := loadDNSSDAPI()
	if err != nil {
		log.Printf("phonemic bonjour browse unavailable: %v", err)
		return
	}
	initDarwinDNSSDCallbacks()

	var wg sync.WaitGroup
	defer wg.Wait()

	handleID := darwinHandleSeq.Add(1)
	darwinHandlesMu.Lock()
	darwinBrowseMap[handleID] = func(flags, ifaceIdx uint32, errCode int32, name, regtype, domain string) {
		if errCode != 0 || name == "" || ctx.Err() != nil {
			return
		}
		if flags&dnsServiceFlagsAdd == 0 {
			onEvent(bonjourBrowseEvent{
				Added:        false,
				InstanceName: name,
				Domain:       domain,
				IfaceIndex:   ifaceIdx,
			})
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			resolveDarwinInstance(ctx, api, name, regtype, domain, ifaceIdx, onEvent)
		}()
	}
	darwinHandlesMu.Unlock()

	var browseRef uintptr
	code := api.browse(&browseRef, 0, 0, bonjourServiceType, 0, darwinBrowseCB, handleID)
	if code != 0 || browseRef == 0 {
		darwinHandlesMu.Lock()
		delete(darwinBrowseMap, handleID)
		darwinHandlesMu.Unlock()
		log.Printf("phonemic bonjour browse %s failed: %d", bonjourServiceType, code)
		return
	}
	defer func() {
		api.deallocate(browseRef)
		darwinHandlesMu.Lock()
		delete(darwinBrowseMap, handleID)
		darwinHandlesMu.Unlock()
	}()

	pumpDarwinDNSService(ctx, api, browseRef, nil)
}

func resolveDarwinInstance(
	ctx context.Context,
	api *dnsSDAPI,
	name, regtype, domain string,
	ifaceIdx uint32,
	onEvent func(bonjourBrowseEvent),
) {
	resolveCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	var (
		got        bool
		hostTarget string
		port       int
		txt        map[string]string
		resolvedIF uint32
	)
	done := false

	handleID := darwinHandleSeq.Add(1)
	darwinHandlesMu.Lock()
	darwinResolveMap[handleID] = func(flags, rIface uint32, errCode int32, target string, rPort int, rTXT map[string]string) {
		if errCode != 0 {
			done = true
			return
		}
		got = true
		hostTarget = target
		port = rPort
		txt = rTXT
		resolvedIF = rIface
		if flags&dnsServiceFlagsMoreComing == 0 {
			done = true
		}
	}
	darwinHandlesMu.Unlock()

	var resolveRef uintptr
	code := api.resolve(&resolveRef, 0, ifaceIdx, name, regtype, domain, darwinResolveCB, handleID)
	if code != 0 || resolveRef == 0 {
		darwinHandlesMu.Lock()
		delete(darwinResolveMap, handleID)
		darwinHandlesMu.Unlock()
		return
	}
	pumpDarwinDNSService(resolveCtx, api, resolveRef, func() bool { return done })
	api.deallocate(resolveRef)
	darwinHandlesMu.Lock()
	delete(darwinResolveMap, handleID)
	darwinHandlesMu.Unlock()

	if !got || hostTarget == "" || ctx.Err() != nil {
		return
	}
	if resolvedIF == 0 {
		resolvedIF = ifaceIdx
	}

	addrs := resolveDarwinAddresses(resolveCtx, api, hostTarget, resolvedIF)
	if ctx.Err() != nil {
		return
	}
	onEvent(bonjourBrowseEvent{
		Added:        true,
		InstanceName: name,
		Domain:       domain,
		IfaceIndex:   resolvedIF,
		HostTarget:   hostTarget,
		Port:         port,
		TXT:          txt,
		Addresses:    addrs,
	})
}

func resolveDarwinAddresses(ctx context.Context, api *dnsSDAPI, hostTarget string, ifaceIdx uint32) []string {
	addrCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	var (
		addrs      []string
		firstFound time.Time
		done       bool
	)

	handleID := darwinHandleSeq.Add(1)
	darwinHandlesMu.Lock()
	darwinAddrMap[handleID] = func(flags, _ uint32, errCode int32, ip netip.Addr) {
		if errCode != 0 {
			done = true
			return
		}
		if flags&dnsServiceFlagsAdd != 0 && ip.IsValid() && lanIP(ip) {
			addrs = append(addrs, ip.Unmap().WithZone("").String())
			if firstFound.IsZero() {
				firstFound = time.Now()
			}
		}
		if flags&dnsServiceFlagsMoreComing == 0 && len(addrs) > 0 {
			done = true
		}
	}
	darwinHandlesMu.Unlock()

	var addrRef uintptr
	code := api.getAddrInfo(&addrRef, 0, ifaceIdx, dnsServiceProtocolIPv4|dnsServiceProtocolIPv6, hostTarget, darwinAddrInfoCB, handleID)
	if code != 0 || addrRef == 0 {
		darwinHandlesMu.Lock()
		delete(darwinAddrMap, handleID)
		darwinHandlesMu.Unlock()
		return nil
	}
	pumpDarwinDNSService(addrCtx, api, addrRef, func() bool {
		if done {
			return true
		}
		return !firstFound.IsZero() && time.Since(firstFound) >= 250*time.Millisecond
	})
	api.deallocate(addrRef)
	darwinHandlesMu.Lock()
	delete(darwinAddrMap, handleID)
	darwinHandlesMu.Unlock()

	return normalizeNearbyAddresses(addrs)
}

func pumpDarwinDNSService(ctx context.Context, api *dnsSDAPI, ref uintptr, stop func() bool) {
	fd := api.sockFD(ref)
	if fd < 0 {
		return
	}
	for ctx.Err() == nil {
		if stop != nil && stop() {
			return
		}
		pfd := darwinPollFD{FD: fd, Events: darwinPollIn}
		n := api.poll(unsafe.Pointer(&pfd), 1, 50)
		if n < 0 {
			return
		}
		if n == 0 {
			continue
		}
		if pfd.Revents&(darwinPollErr|darwinPollHup|darwinPollNval) != 0 {
			return
		}
		if pfd.Revents&darwinPollIn != 0 {
			if api.processResult(ref) != 0 {
				return
			}
		}
	}
}
