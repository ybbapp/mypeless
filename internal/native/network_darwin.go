package native

import (
	"context"
	"errors"
	"net"
	"strings"
	"syscall"
)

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
