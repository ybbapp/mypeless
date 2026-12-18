package native

import (
	"fmt"
	"net"
	"slices"
	"syscall"
	"testing"
)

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
