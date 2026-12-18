package native

import (
	"fmt"
	"net"
	"slices"
	"syscall"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestClassifyNWBrowserState(t *testing.T) {
	cases := []struct {
		name      string
		state     int32
		errDomain int32
		errCode   int32
		wantState domain.PermissionState
		wantDone  bool
		wantErr   error
	}{
		{"ready", nwBrowserStateReady, 0, 0, domain.PermissionGranted, true, nil},
		{"waiting policy denied", nwBrowserStateWaiting, nwErrorDomainDNS, dnsServiceErrPolicyDenied, domain.PermissionDenied, true, nil},
		{"failed policy denied", nwBrowserStateFailed, nwErrorDomainDNS, dnsServiceErrPolicyDenied, domain.PermissionDenied, true, nil},
		{"waiting eperm", nwBrowserStateWaiting, nwErrorDomainPOSIX, int32(syscall.EPERM), domain.PermissionDenied, true, nil},
		{"failed eacces", nwBrowserStateFailed, nwErrorDomainPOSIX, int32(syscall.EACCES), domain.PermissionDenied, true, nil},
		{"waiting offline enetdown", nwBrowserStateWaiting, nwErrorDomainPOSIX, int32(syscall.ENETDOWN), domain.PermissionUnknown, true, syscall.ENETDOWN},
		{"waiting offline enetunreach", nwBrowserStateWaiting, nwErrorDomainPOSIX, int32(syscall.ENETUNREACH), domain.PermissionUnknown, true, syscall.ENETUNREACH},
		{"waiting transient", nwBrowserStateWaiting, nwErrorDomainDNS, -65537, domain.PermissionUnknown, false, nil},
		{"cancelled", nwBrowserStateCancelled, 0, 0, domain.PermissionUnknown, false, nil},
		{"invalid", nwBrowserStateInvalid, 0, 0, domain.PermissionUnknown, false, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err, done := classifyNWBrowserState(tc.state, tc.errDomain, tc.errCode)
			if got != tc.wantState || done != tc.wantDone || err != tc.wantErr {
				t.Fatalf("classify(%d, %d, %d) = (%v, %v, %v), want (%v, %v, %v)",
					tc.state, tc.errDomain, tc.errCode, got, err, done, tc.wantState, tc.wantErr, tc.wantDone)
			}
		})
	}
}

func TestNetworkAddressFallback(t *testing.T) {
	dock, wifi := net.Interface{Name: "en0"}, net.Interface{Name: "en1"}
	addresses := []networkAddress{{dock, net.ParseIP("fe80::1")}, {dock, net.ParseIP("2001:db8::1")}, {dock, net.ParseIP("192.168.1.1")}, {wifi, net.ParseIP("10.0.0.1")}}
	var order []string
	err := tryNetworkAddresses(addresses, func(addr networkAddress) error {
		order = append(order, addr.iface.Name+"/"+addr.ip.String())
		if len(order) == 4 {
			return syscall.EADDRNOTAVAIL
		}
		return syscall.ENETUNREACH
	})
	if err != syscall.EADDRNOTAVAIL || !slices.Equal(order, []string{"en0/192.168.1.1", "en1/10.0.0.1", "en0/2001:db8::1", "en0/fe80::1"}) {
		t.Fatal(order, err)
	}
	for _, want := range []error{nil, fmt.Errorf("connect: %w", syscall.EPERM), fmt.Errorf("connect: %w", syscall.EACCES)} {
		attempts := 0
		got := tryNetworkAddresses(addresses, func(addr networkAddress) error {
			attempts++
			if addr.iface.Name == dock.Name {
				return syscall.EHOSTUNREACH
			}
			return want
		})
		if got != want || attempts != 2 {
			t.Fatal(got, attempts)
		}
	}
}
