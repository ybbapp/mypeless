//go:build darwin

package phonemic

import (
	"context"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func TestLoadDNSSDAPIAndRegister(t *testing.T) {
	api, err := loadDNSSDAPI()
	if err != nil {
		t.Fatalf("loadDNSSDAPI: %v", err)
	}
	if api.register == nil || api.browse == nil || api.resolve == nil ||
		api.getAddrInfo == nil || api.processResult == nil || api.sockFD == nil ||
		api.deallocate == nil || api.poll == nil {
		t.Fatal("expected all DNS-SD and poll symbols to be loaded")
	}
	stop := registerBonjour("mypeless-test", 19499)
	stop()
}

func TestParseDarwinSockaddr(t *testing.T) {
	// IPv4: 192.168.1.42
	v4 := [16]byte{16, syscall.AF_INET, 0, 0, 192, 168, 1, 42}
	ip4, ok := parseDarwinSockaddr(unsafe.Pointer(&v4[0]))
	if !ok || ip4.String() != "192.168.1.42" {
		t.Fatalf("parseDarwinSockaddr IPv4 = (%v, %v), want 192.168.1.42", ip4, ok)
	}

	// IPv6: fd00::1
	var v6 [28]byte
	v6[0] = 28
	v6[1] = syscall.AF_INET6
	v6[8] = 0xfd
	v6[23] = 0x01
	ip6, ok := parseDarwinSockaddr(unsafe.Pointer(&v6[0]))
	if !ok || ip6.String() != "fd00::1" {
		t.Fatalf("parseDarwinSockaddr IPv6 = (%v, %v), want fd00::1", ip6, ok)
	}

	if _, ok := parseDarwinSockaddr(nil); ok {
		t.Fatal("expected nil sockaddr to return false")
	}
}

func TestDarwinBrowseCancelClean(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Millisecond)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		browseBonjour(ctx, func(bonjourBrowseEvent) {})
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("browseBonjour did not exit promptly on context cancel")
	}
}
