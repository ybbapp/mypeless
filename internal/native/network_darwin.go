package native

import (
	"context"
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
			local := &net.UDPAddr{IP: ip.IP}
			target := "224.0.0.251:5353"
			option, level := syscall.IP_BOUND_IF, syscall.IPPROTO_IP
			if ip.IP.To4() == nil {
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
	}
	return syscall.ENETDOWN
}
