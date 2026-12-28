package phonemic

import (
	"net"
	"net/netip"
	"strconv"
	"strings"

	"github.com/pion/webrtc/v4"
)

const (
	// RFC 8445 §5.1.2.2 host candidate type preference.
	iceTypePrefHost uint32 = 126

	// localPreference tiers for UDP host candidates (zero candidate dropping).
	iceLocalPrefDirectLAN uint32 = 65535 // matches direct signaling localIP or same subnet physical interface
	iceLocalPrefOtherLAN  uint32 = 49152 // other physical private LAN IPv4
	iceLocalPrefVirtual   uint32 = 32768 // virtual bridge / VLAN / non-primary interface
	iceLocalPrefOverlay   uint32 = 16384 // Tailscale CGNAT (100.64.0.0/10) / utun / link-local
)

type localInterfaceClass int

const (
	ifaceClassUnknown localInterfaceClass = iota
	ifaceClassPhysical
	ifaceClassVirtual
	ifaceClassOverlay
)

type localInterfaceEntry struct {
	class  localInterfaceClass
	prefix netip.Prefix
}

type candidatePrioritizer struct {
	directLocalIP  netip.Addr
	directRemoteIP netip.Addr
	directPrefixes []netip.Prefix
	byIP           map[netip.Addr]localInterfaceEntry
	allPrefixes    []localInterfaceEntry
}

func newCandidatePrioritizer(directLocalIP, directRemoteIP netip.Addr) candidatePrioritizer {
	ifaces, err := net.Interfaces()
	if err != nil {
		return newCandidatePrioritizerFromInterfaces(directLocalIP, directRemoteIP, nil, nil)
	}
	return newCandidatePrioritizerFromInterfaces(directLocalIP, directRemoteIP, ifaces, (*net.Interface).Addrs)
}

func newCandidatePrioritizerFromInterfaces(
	directLocalIP, directRemoteIP netip.Addr,
	ifaces []net.Interface,
	addrs func(*net.Interface) ([]net.Addr, error),
) candidatePrioritizer {
	p := candidatePrioritizer{
		directLocalIP:  directLocalIP.Unmap().WithZone(""),
		directRemoteIP: directRemoteIP.Unmap().WithZone(""),
		byIP:           make(map[netip.Addr]localInterfaceEntry),
	}
	if addrs == nil {
		return p
	}
	for i := range ifaces {
		iface := &ifaces[i]
		class := classifyInterface(iface)
		list, err := addrs(iface)
		if err != nil {
			continue
		}
		for _, address := range list {
			ip, mask, ok := parseInterfaceAddr(address)
			if !ok {
				continue
			}
			ip = ip.Unmap().WithZone("")
			prefix, hasPrefix := ipv4SubnetPrefix(ip, mask)
			entry := localInterfaceEntry{
				class:  class,
				prefix: prefix,
			}
			if prev, exists := p.byIP[ip]; !exists || class < prev.class {
				p.byIP[ip] = entry
			}
			if hasPrefix {
				p.allPrefixes = append(p.allPrefixes, entry)
				if p.directLocalIP.IsValid() && ip == p.directLocalIP && class == ifaceClassPhysical {
					p.directPrefixes = append(p.directPrefixes, prefix)
				}
			}
		}
	}
	return p
}

func classifyInterface(iface *net.Interface) localInterfaceClass {
	if iface == nil {
		return ifaceClassUnknown
	}
	if isOverlayInterfaceName(iface.Name) {
		return ifaceClassOverlay
	}
	if iface.Flags&net.FlagPointToPoint != 0 || isVirtualInterfaceName(iface.Name) {
		return ifaceClassVirtual
	}
	return ifaceClassPhysical
}

func rfc8445Priority(typePref, localPref, componentID uint32) uint32 {
	return (typePref << 24) + (localPref << 8) + (256 - componentID)
}

func (p candidatePrioritizer) localPreference(ip netip.Addr) uint32 {
	ip = ip.Unmap().WithZone("")
	if !ip.IsValid() {
		return iceLocalPrefVirtual
	}

	// Tier 4: Tailscale CGNAT (100.64.0.0/10), overlay (utun/tailscale/wg), or link-local.
	if isCGNATIP(ip) || ip.IsLinkLocalUnicast() {
		return iceLocalPrefOverlay
	}

	entry, isLocal := p.byIP[ip]
	if isLocal {
		switch entry.class {
		case ifaceClassOverlay:
			return iceLocalPrefOverlay
		case ifaceClassVirtual:
			return iceLocalPrefVirtual
		}
	}

	// Tier 1: exact match to direct signaling localIP or same subnet on a physical interface.
	if p.directLocalIP.IsValid() && ip == p.directLocalIP {
		return iceLocalPrefDirectLAN
	}
	if p.directRemoteIP.IsValid() && ip == p.directRemoteIP {
		return iceLocalPrefDirectLAN
	}
	for _, prefix := range p.directPrefixes {
		if prefix.Contains(ip) {
			return iceLocalPrefDirectLAN
		}
	}
	if isLocal && entry.class == ifaceClassPhysical && entry.prefix.IsValid() {
		if p.directRemoteIP.IsValid() && entry.prefix.Contains(p.directRemoteIP) {
			return iceLocalPrefDirectLAN
		}
	}

	// Tier 2: other physical private LAN IPv4 (or loopback when not excluded).
	if ip.Is4() && (ip.IsPrivate() || ip.IsLoopback()) {
		if !isLocal || entry.class == ifaceClassPhysical {
			return iceLocalPrefOtherLAN
		}
		return iceLocalPrefVirtual
	}

	// IPv6 ULA on a physical interface shares tier 2; otherwise tier 3.
	if ip.IsPrivate() && (!isLocal || entry.class == ifaceClassPhysical) {
		return iceLocalPrefOtherLAN
	}
	return iceLocalPrefVirtual
}

// prioritizeCandidateValue rewrites the RFC 8445 priority field of a UDP host
// candidate attribute value (without the "a=candidate:" prefix; an optional
// "candidate:" prefix is preserved). All other candidate fields, TCP
// candidates, non-host candidates, mDNS addresses, and malformed inputs are
// returned unmodified. No candidates are ever dropped.
func prioritizeCandidateValue(raw string, p candidatePrioritizer) string {
	prefix := ""
	body := raw
	if strings.HasPrefix(body, "candidate:") {
		prefix = "candidate:"
		body = strings.TrimPrefix(body, "candidate:")
	}
	fields := strings.Fields(body)
	if len(fields) < 8 {
		return raw
	}
	if !strings.EqualFold(fields[2], "udp") || fields[6] != "typ" || !strings.EqualFold(fields[7], "host") {
		return raw
	}
	comp, err := strconv.ParseUint(fields[1], 10, 32)
	if err != nil || comp < 1 || comp > 255 {
		return raw
	}
	if _, err := strconv.ParseUint(fields[3], 10, 32); err != nil {
		return raw
	}
	ip, err := netip.ParseAddr(fields[4])
	if err != nil {
		return raw
	}
	if !lanIP(ip) {
		return raw
	}
	localPref := p.localPreference(ip)
	newPrio := rfc8445Priority(iceTypePrefHost, localPref, uint32(comp))
	fields[3] = strconv.FormatUint(uint64(newPrio), 10)
	return prefix + strings.Join(fields, " ")
}

func prioritizeCandidateInit(init webrtc.ICECandidateInit, p candidatePrioritizer) webrtc.ICECandidateInit {
	if init.Candidate == "" {
		return init
	}
	init.Candidate = prioritizeCandidateValue(init.Candidate, p)
	return init
}

// prioritizeSDPCandidates rewrites priorities of UDP host candidate lines
// in an SDP payload while preserving line endings, all other attributes, and
// every candidate line (zero drops).
func prioritizeSDPCandidates(rawSDP string, p candidatePrioritizer) string {
	if rawSDP == "" || !strings.Contains(rawSDP, "a=candidate:") {
		return rawSDP
	}
	sep := "\n"
	if strings.Contains(rawSDP, "\r\n") {
		sep = "\r\n"
	}
	lines := strings.Split(rawSDP, sep)
	changed := false
	for i, line := range lines {
		if !strings.HasPrefix(line, "a=candidate:") {
			continue
		}
		val := strings.TrimPrefix(line, "a=candidate:")
		updated := prioritizeCandidateValue(val, p)
		if updated != val {
			lines[i] = "a=candidate:" + updated
			changed = true
		}
	}
	if !changed {
		return rawSDP
	}
	return strings.Join(lines, sep)
}

func parseNetAddrIP(addr net.Addr) netip.Addr {
	if addr == nil {
		return netip.Addr{}
	}
	switch a := addr.(type) {
	case *net.TCPAddr:
		if ip, ok := netip.AddrFromSlice(a.IP); ok {
			return ip.Unmap().WithZone("")
		}
	case *net.UDPAddr:
		if ip, ok := netip.AddrFromSlice(a.IP); ok {
			return ip.Unmap().WithZone("")
		}
	}
	return parseHostPortIP(addr.String())
}

func parseHostPortIP(hostPort string) netip.Addr {
	hostPort = strings.TrimSpace(hostPort)
	if hostPort == "" {
		return netip.Addr{}
	}
	host := hostPort
	if h, _, err := net.SplitHostPort(hostPort); err == nil {
		host = h
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Unmap().WithZone("")
	}
	return netip.Addr{}
}
