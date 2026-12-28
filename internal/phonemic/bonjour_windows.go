//go:build windows

package phonemic

import (
	"context"
	"encoding/binary"
	"log"
	"net/netip"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/ybbapp/mypeless/internal/buildinfo"
)

const (
	winDNSQueryRequestVersion1 = 1
	winDNSRequestPending       = 9506
	winDNSTypePTR              = 12
	winDNSFreeRecordList       = 1
)

type winDNSServiceInstance struct {
	InstanceName   *uint16
	HostName       *uint16
	IP4Address     *uint32
	IP6Address     *[16]byte
	Port           uint16
	Priority       uint16
	Weight         uint16
	PropertyCount  uint32
	Keys           **uint16
	Values         **uint16
	InterfaceIndex uint32
}

type winDNSServiceRegisterRequest struct {
	Version                    uint32
	InterfaceIndex             uint32
	ServiceInstance            *winDNSServiceInstance
	RegisterCompletionCallback uintptr
	QueryContext               uintptr
	Credentials                uintptr
	UnicastEnabled             int32
}

type winDNSServiceBrowseRequest struct {
	Version        uint32
	InterfaceIndex uint32
	QueryName      *uint16
	BrowseCallback uintptr
	QueryContext   uintptr
}

type winDNSServiceResolveRequest struct {
	Version                   uint32
	InterfaceIndex            uint32
	QueryName                 *uint16
	ResolveCompletionCallback uintptr
	QueryContext              uintptr
}

type winDNSServiceCancel struct {
	Reserved uintptr
}

type winDNSRecordPTR struct {
	Next       uintptr
	Name       *uint16
	Type       uint16
	DataLength uint16
	Flags      uint32
	TTL        uint32
	Reserved   uint32
	NameHost   *uint16
}

type winDNSSDAPI struct {
	register      *syscall.LazyProc
	deregister    *syscall.LazyProc
	browse        *syscall.LazyProc
	browseCancel  *syscall.LazyProc
	resolve       *syscall.LazyProc
	resolveCancel *syscall.LazyProc
	freeInstance  *syscall.LazyProc
	freeRecord    *syscall.LazyProc
}

var (
	winDNSAPIMu   sync.Once
	winDNSAPIInst *winDNSSDAPI
	winDNSAPIErr  error

	winCBOnce       sync.Once
	winRegisterCB   uintptr
	winBrowseCB     uintptr
	winResolveCB    uintptr
	winHandleSeq    atomic.Uintptr
	winHandlesMu    sync.Mutex
	winRegisterDone = make(map[uintptr]chan uint32)
	winBrowseMap    = make(map[uintptr]func(status uint32, recPtr uintptr))
	winResolveMap   = make(map[uintptr]func(status uint32, instPtr uintptr))
)

func loadWinDNSSDAPI() (*winDNSSDAPI, error) {
	winDNSAPIMu.Do(func() {
		dll := syscall.NewLazyDLL("dnsapi.dll")
		api := &winDNSSDAPI{
			register:      dll.NewProc("DnsServiceRegister"),
			deregister:    dll.NewProc("DnsServiceDeRegister"),
			browse:        dll.NewProc("DnsServiceBrowse"),
			browseCancel:  dll.NewProc("DnsServiceBrowseCancel"),
			resolve:       dll.NewProc("DnsServiceResolve"),
			resolveCancel: dll.NewProc("DnsServiceResolveCancel"),
			freeInstance:  dll.NewProc("DnsServiceFreeInstance"),
			freeRecord:    dll.NewProc("DnsRecordListFree"),
		}
		for _, proc := range []*syscall.LazyProc{
			api.register,
			api.deregister,
			api.browse,
			api.browseCancel,
			api.resolve,
			api.resolveCancel,
		} {
			if err := proc.Find(); err != nil {
				winDNSAPIErr = err
				return
			}
		}
		winDNSAPIInst = api
	})
	return winDNSAPIInst, winDNSAPIErr
}

func initWinDNSSDCallbacks(api *winDNSSDAPI) {
	winCBOnce.Do(func() {
		winRegisterCB = syscall.NewCallback(func(status, ctxID, instPtr uintptr) uintptr {
			if instPtr != 0 && api.freeInstance.Find() == nil {
				_, _, _ = api.freeInstance.Call(instPtr)
			}
			winHandlesMu.Lock()
			ch := winRegisterDone[ctxID]
			winHandlesMu.Unlock()
			if ch != nil {
				select {
				case ch <- uint32(status):
				default:
				}
			}
			return 0
		})

		winBrowseCB = syscall.NewCallback(func(status, ctxID, recPtr uintptr) uintptr {
			winHandlesMu.Lock()
			fn := winBrowseMap[ctxID]
			winHandlesMu.Unlock()
			if fn != nil {
				fn(uint32(status), recPtr)
			}
			if recPtr != 0 && api.freeRecord.Find() == nil {
				_, _, _ = api.freeRecord.Call(recPtr, winDNSFreeRecordList)
			}
			return 0
		})

		winResolveCB = syscall.NewCallback(func(status, ctxID, instPtr uintptr) uintptr {
			winHandlesMu.Lock()
			fn := winResolveMap[ctxID]
			winHandlesMu.Unlock()
			if fn != nil {
				fn(uint32(status), instPtr)
			}
			if instPtr != 0 && api.freeInstance.Find() == nil {
				_, _, _ = api.freeInstance.Call(instPtr)
			}
			return 0
		})
	})
}

func winPtrFromUintptr(p uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&p))
}

func winUTF16ToString(ptr *uint16) string {
	if ptr == nil {
		return ""
	}
	const maxRunes = 1024
	slice := unsafe.Slice(ptr, maxRunes)
	n := 0
	for n < len(slice) && slice[n] != 0 {
		n++
	}
	return syscall.UTF16ToString(slice[:n])
}

type winRegistrationState struct {
	req      winDNSServiceRegisterRequest
	instance winDNSServiceInstance
	cancel   winDNSServiceCancel
	nameU16  *uint16
	hostU16  *uint16
	keys     []*uint16
	values   []*uint16
	done     chan uint32
	handleID uintptr
}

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
	api, err := loadWinDNSSDAPI()
	if err != nil {
		log.Printf("phonemic windows bonjour unavailable: %v", err)
		return func() {}
	}
	initWinDNSSDCallbacks(api)

	cleanHost := strings.TrimSpace(strings.TrimSuffix(hostName, ".local"))
	if cleanHost == "" {
		cleanHost = "Mypeless"
	}
	if len(cleanHost) > 63 {
		cleanHost = cleanHost[:63]
	}
	instanceName := cleanHost + "." + bonjourServiceType + ".local"
	fullHost := cleanHost + ".local"

	nameU16, err := syscall.UTF16PtrFromString(instanceName)
	if err != nil {
		return func() {}
	}
	hostU16, err := syscall.UTF16PtrFromString(fullHost)
	if err != nil {
		return func() {}
	}

	txtEntries := bonjourTXTEntriesWithVersion(hostName, channel, rid, version, protocol)
	keys := make([]*uint16, 0, len(txtEntries))
	values := make([]*uint16, 0, len(txtEntries))
	for _, entry := range txtEntries {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || k == "" {
			continue
		}
		kPtr, errK := syscall.UTF16PtrFromString(k)
		vPtr, errV := syscall.UTF16PtrFromString(v)
		if errK != nil || errV != nil {
			continue
		}
		keys = append(keys, kPtr)
		values = append(values, vPtr)
	}

	st := &winRegistrationState{
		nameU16:  nameU16,
		hostU16:  hostU16,
		keys:     keys,
		values:   values,
		done:     make(chan uint32, 2),
		handleID: winHandleSeq.Add(1),
	}
	st.instance = winDNSServiceInstance{
		InstanceName:  st.nameU16,
		HostName:      st.hostU16,
		Port:          uint16(port),
		PropertyCount: uint32(len(st.keys)),
	}
	if len(st.keys) > 0 {
		st.instance.Keys = &st.keys[0]
		st.instance.Values = &st.values[0]
	}
	st.req = winDNSServiceRegisterRequest{
		Version:                    winDNSQueryRequestVersion1,
		InterfaceIndex:             0,
		ServiceInstance:            &st.instance,
		RegisterCompletionCallback: winRegisterCB,
		QueryContext:               st.handleID,
	}

	winHandlesMu.Lock()
	winRegisterDone[st.handleID] = st.done
	winHandlesMu.Unlock()

	ret, _, _ := api.register.Call(
		uintptr(unsafe.Pointer(&st.req)),
		uintptr(unsafe.Pointer(&st.cancel)),
	)
	if ret != 0 && ret != winDNSRequestPending {
		winHandlesMu.Lock()
		delete(winRegisterDone, st.handleID)
		winHandlesMu.Unlock()
		log.Printf("phonemic windows bonjour register %s:%d failed: %d", instanceName, port, ret)
		return func() {}
	}

	var once sync.Once
	return func() {
		once.Do(func() {
			deregRet, _, _ := api.deregister.Call(
				uintptr(unsafe.Pointer(&st.req)),
				0,
			)
			if deregRet == winDNSRequestPending {
				select {
				case <-st.done:
				case <-time.After(time.Second):
				}
			}
			winHandlesMu.Lock()
			delete(winRegisterDone, st.handleID)
			winHandlesMu.Unlock()
			runtime.KeepAlive(st)
		})
	}
}

func browseBonjour(ctx context.Context, onEvent func(bonjourBrowseEvent)) {
	api, err := loadWinDNSSDAPI()
	if err != nil {
		log.Printf("phonemic windows bonjour browse unavailable: %v", err)
		return
	}
	initWinDNSSDCallbacks(api)

	queryName, err := syscall.UTF16PtrFromString(bonjourServiceType + ".local")
	if err != nil {
		return
	}

	var wg sync.WaitGroup
	defer wg.Wait()

	handleID := winHandleSeq.Add(1)
	winHandlesMu.Lock()
	winBrowseMap[handleID] = func(status uint32, recPtr uintptr) {
		if status != 0 || recPtr == 0 || ctx.Err() != nil {
			return
		}
		for cur := recPtr; cur != 0; {
			rec := (*winDNSRecordPTR)(winPtrFromUintptr(cur))
			cur = rec.Next
			if rec.Type != winDNSTypePTR || rec.NameHost == nil {
				continue
			}
			fullName := strings.TrimSpace(winUTF16ToString(rec.NameHost))
			if fullName == "" {
				continue
			}
			instName, domain := splitWinServiceInstanceName(fullName)
			if instName == "" {
				continue
			}
			if rec.TTL == 0 {
				onEvent(bonjourBrowseEvent{
					Added:        false,
					InstanceName: instName,
					Domain:       domain,
				})
				continue
			}
			wg.Add(1)
			go func(target string) {
				defer wg.Done()
				resolveWinInstance(ctx, api, target, onEvent)
			}(fullName)
		}
	}
	winHandlesMu.Unlock()

	req := winDNSServiceBrowseRequest{
		Version:        winDNSQueryRequestVersion1,
		InterfaceIndex: 0,
		QueryName:      queryName,
		BrowseCallback: winBrowseCB,
		QueryContext:   handleID,
	}
	var cancel winDNSServiceCancel
	ret, _, _ := api.browse.Call(
		uintptr(unsafe.Pointer(&req)),
		uintptr(unsafe.Pointer(&cancel)),
	)
	if ret != 0 && ret != winDNSRequestPending {
		winHandlesMu.Lock()
		delete(winBrowseMap, handleID)
		winHandlesMu.Unlock()
		log.Printf("phonemic windows bonjour browse failed: %d", ret)
		return
	}

	<-ctx.Done()
	_, _, _ = api.browseCancel.Call(uintptr(unsafe.Pointer(&cancel)))
	winHandlesMu.Lock()
	delete(winBrowseMap, handleID)
	winHandlesMu.Unlock()
	runtime.KeepAlive(queryName)
	runtime.KeepAlive(&req)
}

func resolveWinInstance(ctx context.Context, api *winDNSSDAPI, fullInstanceName string, onEvent func(bonjourBrowseEvent)) {
	resolveCtx, cancelCtx := context.WithTimeout(ctx, 4*time.Second)
	defer cancelCtx()

	queryName, err := syscall.UTF16PtrFromString(fullInstanceName)
	if err != nil {
		return
	}

	resultCh := make(chan bonjourBrowseEvent, 1)
	handleID := winHandleSeq.Add(1)
	winHandlesMu.Lock()
	winResolveMap[handleID] = func(status uint32, instPtr uintptr) {
		if status != 0 || instPtr == 0 {
			return
		}
		inst := (*winDNSServiceInstance)(winPtrFromUintptr(instPtr))
		rawName := winUTF16ToString(inst.InstanceName)
		if rawName == "" {
			rawName = fullInstanceName
		}
		instName, domain := splitWinServiceInstanceName(rawName)
		if instName == "" {
			return
		}
		hostTarget := strings.TrimSpace(winUTF16ToString(inst.HostName))
		var addrs []string
		if inst.IP4Address != nil {
			var b [4]byte
			binary.LittleEndian.PutUint32(b[:], *inst.IP4Address)
			if ip := netip.AddrFrom4(b); lanIP(ip) {
				addrs = append(addrs, ip.String())
			}
		}
		if inst.IP6Address != nil {
			ip := netip.AddrFrom16(*inst.IP6Address).Unmap()
			if ip.IsValid() && lanIP(ip) {
				addrs = append(addrs, ip.String())
			}
		}
		txt := make(map[string]string, inst.PropertyCount)
		if inst.PropertyCount > 0 && inst.Keys != nil && inst.Values != nil {
			count := int(min(inst.PropertyCount, 64))
			kSlice := unsafe.Slice(inst.Keys, count)
			vSlice := unsafe.Slice(inst.Values, count)
			for i := 0; i < count; i++ {
				k := strings.ToLower(strings.TrimSpace(winUTF16ToString(kSlice[i])))
				if k == "" {
					continue
				}
				txt[k] = winUTF16ToString(vSlice[i])
			}
		}
		ev := bonjourBrowseEvent{
			Added:        true,
			InstanceName: instName,
			Domain:       domain,
			IfaceIndex:   inst.InterfaceIndex,
			HostTarget:   hostTarget,
			Port:         int(inst.Port),
			TXT:          txt,
			Addresses:    normalizeNearbyAddresses(addrs),
		}
		select {
		case resultCh <- ev:
		default:
		}
	}
	winHandlesMu.Unlock()

	req := winDNSServiceResolveRequest{
		Version:                   winDNSQueryRequestVersion1,
		InterfaceIndex:            0,
		QueryName:                 queryName,
		ResolveCompletionCallback: winResolveCB,
		QueryContext:              handleID,
	}
	var cancel winDNSServiceCancel
	ret, _, _ := api.resolve.Call(
		uintptr(unsafe.Pointer(&req)),
		uintptr(unsafe.Pointer(&cancel)),
	)
	if ret != 0 && ret != winDNSRequestPending {
		winHandlesMu.Lock()
		delete(winResolveMap, handleID)
		winHandlesMu.Unlock()
		return
	}

	select {
	case ev := <-resultCh:
		if ctx.Err() == nil {
			onEvent(ev)
		}
	case <-resolveCtx.Done():
		_, _, _ = api.resolveCancel.Call(uintptr(unsafe.Pointer(&cancel)))
	}

	winHandlesMu.Lock()
	delete(winResolveMap, handleID)
	winHandlesMu.Unlock()
	runtime.KeepAlive(queryName)
	runtime.KeepAlive(&req)
}

func splitWinServiceInstanceName(full string) (instance, domain string) {
	trimmed := strings.TrimSuffix(strings.TrimSpace(full), ".")
	marker := "." + bonjourServiceType + "."
	lower := strings.ToLower(trimmed)
	idx := strings.Index(lower, marker)
	if idx > 0 {
		return trimmed[:idx], trimmed[idx+len(marker):]
	}
	suffix := "." + bonjourServiceType
	if strings.HasSuffix(lower, suffix) && len(trimmed) > len(suffix) {
		return trimmed[:len(trimmed)-len(suffix)], "local"
	}
	return trimmed, "local"
}
