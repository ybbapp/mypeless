package phonemic

import (
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"

	"github.com/pion/webrtc/v4"
)

const (
	// RFC 8445 §5.1.2.2 host candidate type preference.
	iceTypePrefHost uint32 = 126

	// localPreference tiers for UDP host candidates (zero candidate dropping).
	iceLocalPrefSameSubnetLAN uint32 = 65535 // physical NIC sharing an L2 subnet with a peer host IP or direct non-NAT signaling
	iceLocalPrefDirectLAN     uint32 = iceLocalPrefSameSubnetLAN
	iceLocalPrefSignalingNAT  uint32 = 57344 // direct signaling localIP when signaling crossed a router/NAT
	iceLocalPrefOtherLAN      uint32 = 49152 // other physical private LAN IPv4
	iceLocalPrefVirtual       uint32 = 32768 // virtual bridge / VLAN / non-primary interface
	iceLocalPrefOverlay       uint32 = 16384 // Tailscale CGNAT (100.64.0.0/10) / utun / link-local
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

	mu            sync.RWMutex
	remoteHostIPs map[netip.Addr]struct{}
}

func newCandidatePrioritizer(directLocalIP, directRemoteIP netip.Addr) *candidatePrioritizer {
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
) *candidatePrioritizer {
	p := &candidatePrioritizer{
		directLocalIP:  directLocalIP.Unmap().WithZone(""),
		directRemoteIP: directRemoteIP.Unmap().WithZone(""),
		byIP:           make(map[netip.Addr]localInterfaceEntry),
		remoteHostIPs:  make(map[netip.Addr]struct{}),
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

func (p *candidatePrioritizer) resetRemoteHostIPs() {
	if p == nil {
		return
	}
	p.mu.Lock()
	clear(p.remoteHostIPs)
	p.mu.Unlock()
}

func (p *candidatePrioritizer) observeRemoteCandidateInit(init webrtc.ICECandidateInit) {
	if p == nil || init.Candidate == "" {
		return
	}
	ip, ok := extractPrivateHostIP(init.Candidate)
	if !ok {
		return
	}
	p.mu.Lock()
	if p.remoteHostIPs == nil {
		p.remoteHostIPs = make(map[netip.Addr]struct{})
	}
	p.remoteHostIPs[ip] = struct{}{}
	p.mu.Unlock()
}

func (p *candidatePrioritizer) observeRemoteCandidates(inits []webrtc.ICECandidateInit) {
	if p == nil || len(inits) == 0 {
		return
	}
	for _, init := range inits {
		p.observeRemoteCandidateInit(init)
	}
}

func extractPrivateHostIP(raw string) (netip.Addr, bool) {
	body := strings.TrimPrefix(raw, "a=candidate:")
	body = strings.TrimPrefix(body, "candidate:")
	fields := strings.Fields(body)
	if len(fields) < 8 {
		return netip.Addr{}, false
	}
	if !strings.EqualFold(fields[2], "udp") || fields[6] != "typ" || !strings.EqualFold(fields[7], "host") {
		return netip.Addr{}, false
	}
	ip, err := netip.ParseAddr(fields[4])
	if err != nil {
		return netip.Addr{}, false
	}
	ip = ip.Unmap().WithZone("")
	if !lanIP(ip) || isCGNATIP(ip) || ip.IsLinkLocalUnicast() || !ip.Is4() || !ip.IsPrivate() {
		return netip.Addr{}, false
	}
	return ip, true
}

func (p *candidatePrioritizer) isDirectSameSubnet() bool {
	if p == nil || !p.directLocalIP.IsValid() || !p.directRemoteIP.IsValid() {
		return false
	}
	for _, prefix := range p.directPrefixes {
		if prefix.Contains(p.directRemoteIP) {
			return true
		}
	}
	return false
}

func (p *candidatePrioritizer) localMatchesRemoteHostSubnet(entry localInterfaceEntry) bool {
	if p == nil || entry.class != ifaceClassPhysical || !entry.prefix.IsValid() {
		return false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	for remoteIP := range p.remoteHostIPs {
		if entry.prefix.Contains(remoteIP) {
			return true
		}
	}
	return false
}

func (p *candidatePrioritizer) hasAnyRemoteHostSubnetMatch() bool {
	if p == nil {
		return false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if len(p.remoteHostIPs) == 0 {
		return false
	}
	for _, entry := range p.allPrefixes {
		if entry.class != ifaceClassPhysical || !entry.prefix.IsValid() {
			continue
		}
		for remoteIP := range p.remoteHostIPs {
			if entry.prefix.Contains(remoteIP) {
				return true
			}
		}
	}
	return false
}

func (p *candidatePrioritizer) hasSameSubnetLocalMatch() bool {
	if p == nil {
		return false
	}
	return p.isDirectSameSubnet() || p.hasAnyRemoteHostSubnetMatch()
}

func (p *candidatePrioritizer) isSameSubnetLocalIP(ip netip.Addr) bool {
	if p == nil {
		return false
	}
	ip = ip.Unmap().WithZone("")
	if !ip.IsValid() || isCGNATIP(ip) || ip.IsLinkLocalUnicast() {
		return false
	}
	entry, isLocal := p.byIP[ip]
	if !isLocal || entry.class != ifaceClassPhysical {
		return false
	}
	if p.localMatchesRemoteHostSubnet(entry) {
		return true
	}
	if p.isDirectSameSubnet() {
		if p.directLocalIP.IsValid() && ip == p.directLocalIP {
			return true
		}
		if entry.prefix.IsValid() && p.directRemoteIP.IsValid() && entry.prefix.Contains(p.directRemoteIP) {
			return true
		}
	}
	return false
}

func extractCandidateIP(raw string) (netip.Addr, bool) {
	body := strings.TrimPrefix(raw, "a=candidate:")
	body = strings.TrimPrefix(body, "candidate:")
	fields := strings.Fields(body)
	if len(fields) < 8 || fields[6] != "typ" {
		return netip.Addr{}, false
	}
	ip, err := netip.ParseAddr(fields[4])
	if err != nil {
		return netip.Addr{}, false
	}
	return ip.Unmap().WithZone(""), true
}

// shouldDeferLocalCandidate reports whether a local candidate should wait a
// brief window before being trickled out because a same-subnet physical NIC
// candidate is available. Candidates are delayed, never dropped, so fallback to
// cross-subnet/NAT/overlay remains intact when L2 connectivity is blocked.
func (p *candidatePrioritizer) shouldDeferLocalCandidate(raw string) bool {
	if !p.hasSameSubnetLocalMatch() {
		return false
	}
	ip, ok := extractCandidateIP(raw)
	if !ok {
		return false
	}
	return !p.isSameSubnetLocalIP(ip)
}

func (p *candidatePrioritizer) matchesAnyLocalPrefixClass(ip netip.Addr, class localInterfaceClass) bool {
	if p == nil || !ip.IsValid() {
		return false
	}
	for _, entry := range p.allPrefixes {
		if entry.class == class && entry.prefix.IsValid() && entry.prefix.Contains(ip) {
			return true
		}
	}
	return false
}

func (p *candidatePrioritizer) localPreference(ip netip.Addr) uint32 {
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

	// Tier 1a: local physical NIC sharing an L2 subnet with any observed remote
	// private physical host IP (e.g. en1=10.1.0.99/16 matching peer 10.1.0.209).
	if isLocal && p.localMatchesRemoteHostSubnet(entry) {
		return iceLocalPrefSameSubnetLAN
	}

	// Tier 1b: direct non-NAT signaling (directLocalIP and directRemoteIP share
	// the same subnet on a physical interface).
	if p.isDirectSameSubnet() {
		if p.directLocalIP.IsValid() && ip == p.directLocalIP {
			return iceLocalPrefSameSubnetLAN
		}
		if p.directRemoteIP.IsValid() && ip == p.directRemoteIP {
			return iceLocalPrefSameSubnetLAN
		}
		for _, prefix := range p.directPrefixes {
			if prefix.Contains(ip) {
				return iceLocalPrefSameSubnetLAN
			}
		}
		if isLocal && entry.class == ifaceClassPhysical && entry.prefix.IsValid() {
			if p.directRemoteIP.IsValid() && entry.prefix.Contains(p.directRemoteIP) {
				return iceLocalPrefSameSubnetLAN
			}
		}
	} else {
		if isLocal && entry.class == ifaceClassPhysical && entry.prefix.IsValid() {
			if p.directRemoteIP.IsValid() && entry.prefix.Contains(p.directRemoteIP) {
				return iceLocalPrefSameSubnetLAN
			}
		}
		// Signaling crossed a router/NAT: keep signaling localIP above unrelated
		// LANs, VLANs, and Tailscale, but strictly below true same-subnet NICs.
		if p.directLocalIP.IsValid() && ip == p.directLocalIP {
			if p.directRemoteIP.IsValid() || p.hasAnyRemoteHostSubnetMatch() {
				return iceLocalPrefSignalingNAT
			}
			return iceLocalPrefSameSubnetLAN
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

// remoteLocalPreference scores a peer's UDP host candidate without ever using
// directLocalIP/directRemoteIP to demote a peer's physical private LAN address.
func (p *candidatePrioritizer) remoteLocalPreference(ip netip.Addr) uint32 {
	ip = ip.Unmap().WithZone("")
	if !ip.IsValid() {
		return iceLocalPrefVirtual
	}

	// Tier 4: Tailscale CGNAT (100.64.0.0/10), overlay, or link-local.
	if isCGNATIP(ip) || ip.IsLinkLocalUnicast() {
		return iceLocalPrefOverlay
	}

	// Tier 1: remote host candidate sharing an L2 subnet with any local physical NIC.
	if p.matchesAnyLocalPrefixClass(ip, ifaceClassPhysical) {
		return iceLocalPrefSameSubnetLAN
	}

	// Tier 3/4: remote IP matching only a local virtual/overlay NIC subnet.
	if p.matchesAnyLocalPrefixClass(ip, ifaceClassVirtual) {
		return iceLocalPrefVirtual
	}
	if p.matchesAnyLocalPrefixClass(ip, ifaceClassOverlay) {
		return iceLocalPrefOverlay
	}

	// Tier 2: other private LAN / loopback address on the peer.
	if ip.Is4() && (ip.IsPrivate() || ip.IsLoopback()) {
		return iceLocalPrefOtherLAN
	}
	if ip.IsPrivate() {
		return iceLocalPrefOtherLAN
	}
	return iceLocalPrefVirtual
}

// prioritizeCandidateValue rewrites the RFC 8445 priority field of a UDP host
// candidate attribute value (without the "a=candidate:" prefix; an optional
// "candidate:" prefix is preserved). All other candidate fields, TCP
// candidates, non-host candidates, mDNS addresses, and malformed inputs are
// returned unmodified. No candidates are ever dropped.
func prioritizeCandidateValue(raw string, p *candidatePrioritizer) string {
	return rewriteCandidatePriority(raw, p.localPreference)
}

func prioritizeRemoteCandidateValue(raw string, p *candidatePrioritizer) string {
	return rewriteCandidatePriority(raw, p.remoteLocalPreference)
}

func rewriteCandidatePriority(raw string, score func(netip.Addr) uint32) string {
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
	localPref := score(ip)
	newPrio := rfc8445Priority(iceTypePrefHost, localPref, uint32(comp))
	fields[3] = strconv.FormatUint(uint64(newPrio), 10)
	return prefix + strings.Join(fields, " ")
}

func prioritizeCandidateInit(init webrtc.ICECandidateInit, p *candidatePrioritizer) webrtc.ICECandidateInit {
	if init.Candidate == "" {
		return init
	}
	init.Candidate = prioritizeCandidateValue(init.Candidate, p)
	return init
}

func prioritizeRemoteCandidateInit(init webrtc.ICECandidateInit, p *candidatePrioritizer) webrtc.ICECandidateInit {
	if init.Candidate == "" {
		return init
	}
	init.Candidate = prioritizeRemoteCandidateValue(init.Candidate, p)
	return init
}

// prioritizeSDPCandidates rewrites priorities of UDP host candidate lines
// in an SDP payload while preserving line endings, all other attributes, and
// every candidate line (zero drops).
func prioritizeSDPCandidates(rawSDP string, p *candidatePrioritizer) string {
	return rewriteSDPCandidates(rawSDP, p.localPreference)
}

func prioritizeRemoteSDPCandidates(rawSDP string, p *candidatePrioritizer) string {
	return rewriteSDPCandidates(rawSDP, p.remoteLocalPreference)
}

func rewriteSDPCandidates(rawSDP string, score func(netip.Addr) uint32) string {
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
		updated := rewriteCandidatePriority(val, score)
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
