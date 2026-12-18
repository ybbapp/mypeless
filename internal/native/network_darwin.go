package native

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	localNetworkBonjourService = "_mypeless._tcp"
	localNetworkProbeTimeout   = 2 * time.Second
	localNetworkCancelTimeout  = 2 * time.Second

	// Network.framework nw_browser_state_t (Network/browser.h).
	nwBrowserStateInvalid   int32 = 0
	nwBrowserStateReady     int32 = 1
	nwBrowserStateFailed    int32 = 2
	nwBrowserStateCancelled int32 = 3
	nwBrowserStateWaiting   int32 = 4

	// Network.framework nw_error_domain_t (Network/error.h).
	nwErrorDomainPOSIX int32 = 1
	nwErrorDomainDNS   int32 = 2

	// dns_sd.h kDNSServiceErr_PolicyDenied.
	dnsServiceErrPolicyDenied int32 = -65570
)

type networkAPI struct {
	createDesc      func(string, uintptr) uintptr
	createParams    func() uintptr
	setP2P          func(uintptr, bool)
	createBrowser   func(uintptr, uintptr) uintptr
	setQueue        func(uintptr, uintptr)
	setStateHandler func(uintptr, objc.Block)
	startBrowser    func(uintptr)
	cancelBrowser   func(uintptr)
	errDomain       func(uintptr) int32
	errCode         func(uintptr) int32
	nwRelease       func(uintptr)
	createQueue     func(string, uintptr) uintptr
	dispatchRelease func(uintptr)
}

var loadNetworkAPI = sync.OnceValues(func() (*networkAPI, error) {
	nw, err := purego.Dlopen("/System/Library/Frameworks/Network.framework/Network", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	sys, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	a := &networkAPI{}
	purego.RegisterLibFunc(&a.createDesc, nw, "nw_browse_descriptor_create_bonjour_service")
	purego.RegisterLibFunc(&a.createParams, nw, "nw_parameters_create")
	purego.RegisterLibFunc(&a.setP2P, nw, "nw_parameters_set_include_peer_to_peer")
	purego.RegisterLibFunc(&a.createBrowser, nw, "nw_browser_create")
	purego.RegisterLibFunc(&a.setQueue, nw, "nw_browser_set_queue")
	purego.RegisterLibFunc(&a.setStateHandler, nw, "nw_browser_set_state_changed_handler")
	purego.RegisterLibFunc(&a.startBrowser, nw, "nw_browser_start")
	purego.RegisterLibFunc(&a.cancelBrowser, nw, "nw_browser_cancel")
	purego.RegisterLibFunc(&a.errDomain, nw, "nw_error_get_error_domain")
	purego.RegisterLibFunc(&a.errCode, nw, "nw_error_get_error_code")
	purego.RegisterLibFunc(&a.nwRelease, nw, "nw_release")
	purego.RegisterLibFunc(&a.createQueue, sys, "dispatch_queue_create")
	purego.RegisterLibFunc(&a.dispatchRelease, sys, "dispatch_release")
	return a, nil
})

func classifyNWBrowserState(state, errDomain, errCode int32) (domain.PermissionState, error, bool) {
	switch state {
	case nwBrowserStateReady:
		return domain.PermissionGranted, nil, true
	case nwBrowserStateWaiting:
		if isLocalNetworkPolicyDenied(errDomain, errCode) {
			return domain.PermissionDenied, nil, true
		}
		if isLocalNetworkOffline(errDomain, errCode) {
			return domain.PermissionUnknown, syscall.Errno(errCode), true
		}
		return domain.PermissionUnknown, nil, false
	case nwBrowserStateFailed:
		if isLocalNetworkPolicyDenied(errDomain, errCode) {
			return domain.PermissionDenied, nil, true
		}
		if isLocalNetworkOffline(errDomain, errCode) {
			return domain.PermissionUnknown, syscall.Errno(errCode), true
		}
		return domain.PermissionUnknown, fmt.Errorf("local network browser failed: domain=%d code=%d", errDomain, errCode), true
	default:
		return domain.PermissionUnknown, nil, false
	}
}

func isLocalNetworkPolicyDenied(errDomain, errCode int32) bool {
	if errDomain == nwErrorDomainDNS && errCode == dnsServiceErrPolicyDenied {
		return true
	}
	if errDomain == nwErrorDomainPOSIX {
		errno := syscall.Errno(errCode)
		return errno == syscall.EPERM || errno == syscall.EACCES
	}
	return false
}

func isLocalNetworkOffline(errDomain, errCode int32) bool {
	if errDomain != nwErrorDomainPOSIX {
		return false
	}
	errno := syscall.Errno(errCode)
	return errno == syscall.ENETDOWN || errno == syscall.ENETUNREACH || errno == syscall.EHOSTDOWN
}

// ProbeLocalNetwork observes macOS Local Network privacy status using
// Network.framework's Bonjour browser (TN3179): ready indicates granted, while
// waiting/failed with kDNSServiceErr_PolicyDenied (-65570) or EPERM/EACCES
// indicates denied. Starting the browser may trigger the system prompt when
// permission is not yet determined.
func ProbeLocalNetwork(ctx context.Context) (domain.PermissionState, error) {
	if err := ctx.Err(); err != nil {
		return domain.PermissionUnknown, err
	}
	a, err := loadNetworkAPI()
	if err != nil {
		return domain.PermissionUnavailable, err
	}
	probeCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		probeCtx, cancel = context.WithTimeout(ctx, localNetworkProbeTimeout)
		defer cancel()
	}

	desc := a.createDesc(localNetworkBonjourService, 0)
	params := a.createParams()
	if desc == 0 || params == 0 {
		if desc != 0 {
			a.nwRelease(desc)
		}
		if params != 0 {
			a.nwRelease(params)
		}
		return domain.PermissionUnavailable, errors.New("could not initialize local network probe")
	}
	a.setP2P(params, true)
	browser := a.createBrowser(desc, params)
	queue := a.createQueue("dev.ybbapp.mypeless.lanprobe", 0)
	if browser == 0 || queue == 0 {
		if browser != 0 {
			a.nwRelease(browser)
		}
		if queue != 0 {
			a.dispatchRelease(queue)
		}
		a.nwRelease(params)
		a.nwRelease(desc)
		return domain.PermissionUnavailable, errors.New("could not create local network browser")
	}
	a.setQueue(browser, queue)

	type probeResult struct {
		state domain.PermissionState
		err   error
	}
	resultCh := make(chan probeResult, 1)
	cancelledCh := make(chan struct{})
	var sendOnce sync.Once
	var cancelOnce sync.Once
	block := objc.NewBlock(func(_ objc.Block, state int32, nwErr uintptr) {
		if state == nwBrowserStateCancelled {
			cancelOnce.Do(func() { close(cancelledCh) })
			return
		}
		var dom, code int32
		if nwErr != 0 {
			dom = a.errDomain(nwErr)
			code = a.errCode(nwErr)
		}
		if perm, perr, done := classifyNWBrowserState(state, dom, code); done {
			sendOnce.Do(func() { resultCh <- probeResult{state: perm, err: perr} })
		}
	})
	a.setStateHandler(browser, block)
	a.startBrowser(browser)

	var out probeResult
	select {
	case out = <-resultCh:
	case <-probeCtx.Done():
		out = probeResult{state: domain.PermissionUnknown, err: probeCtx.Err()}
	}

	a.cancelBrowser(browser)
	// Wait for nw_browser_state_cancelled before releasing the block and NW objects
	// so libnetwork never invokes a freed callback.
	timer := time.NewTimer(localNetworkCancelTimeout)
	select {
	case <-cancelledCh:
		if !timer.Stop() {
			<-timer.C
		}
		block.Release()
		a.nwRelease(browser)
		a.nwRelease(params)
		a.nwRelease(desc)
		a.dispatchRelease(queue)
	case <-timer.C:
		// Intentionally leak on abnormal hang rather than risk use-after-free.
	}
	return out.state, out.err
}

// WarmLocalNetwork performs TN3179's UDP connect without sending a packet.
// A nil error indicates an attempt only, never a permission grant.
func WarmLocalNetwork(ctx context.Context) error {
	interfaces, err := net.Interfaces()
	if err != nil {
		return err
	}
	var candidates []networkAddress
	for _, iface := range interfaces {
		if !strings.HasPrefix(iface.Name, "en") || iface.Flags&(net.FlagUp|net.FlagRunning|net.FlagMulticast) != net.FlagUp|net.FlagRunning|net.FlagMulticast || iface.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
			continue
		}
		addresses, _ := iface.Addrs()
		for _, addr := range addresses {
			ip, ok := addr.(*net.IPNet)
			if !ok || !ip.IP.IsGlobalUnicast() && !ip.IP.IsLinkLocalUnicast() {
				continue
			}
			candidates = append(candidates, networkAddress{iface, ip.IP})
		}
	}
	return tryNetworkAddresses(candidates, func(addr networkAddress) error {
		return dialLocalNetwork(ctx, addr)
	})
}

type networkAddress struct {
	iface net.Interface
	ip    net.IP
}

func tryNetworkAddresses(addresses []networkAddress, dial func(networkAddress) error) error {
	var lastErr error = syscall.ENETDOWN
	// Exhaust routable IPv4 and IPv6 across all interfaces before link-local.
	for _, linkLocal := range []bool{false, true} {
		for _, ipv4 := range []bool{true, false} {
			for _, addr := range addresses {
				if addr.ip.IsLinkLocalUnicast() != linkLocal || (addr.ip.To4() != nil) != ipv4 {
					continue
				}
				lastErr = dial(addr)
				if lastErr == nil || errors.Is(lastErr, syscall.EPERM) || errors.Is(lastErr, syscall.EACCES) {
					return lastErr
				}
			}
		}
	}
	return lastErr
}

func dialLocalNetwork(ctx context.Context, addr networkAddress) error {
	iface, ip := addr.iface, addr.ip
	local := &net.UDPAddr{IP: ip}
	target := "224.0.0.251:5353"
	option, level := syscall.IP_BOUND_IF, syscall.IPPROTO_IP
	if ip.To4() == nil {
		local.Zone = iface.Name
		target = "[ff02::fb%" + iface.Name + "]:5353"
		option, level = syscall.IPV6_BOUND_IF, syscall.IPPROTO_IPV6
	}
	d := net.Dialer{LocalAddr: local, Control: func(_, _ string, raw syscall.RawConn) error {
		var bindErr error
		if err := raw.Control(func(fd uintptr) { bindErr = syscall.SetsockoptInt(int(fd), level, option, iface.Index) }); err != nil {
			return err
		}
		return bindErr
	}}
	conn, err := d.DialContext(ctx, "udp", target)
	if err != nil {
		return err
	}
	return conn.Close()
}
