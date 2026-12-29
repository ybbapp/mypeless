package phonemic

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/cc"
	"github.com/pion/interceptor/pkg/gcc"
	"github.com/pion/interceptor/pkg/twcc"
	"github.com/pion/mdns/v2"
	"github.com/pion/sdp/v3"
	"github.com/pion/transport/v5"
	"github.com/pion/transport/v5/stdnet"
	"github.com/pion/webrtc/v4"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

var (
	mdnsName            = regexp.MustCompile(`(?i)^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.local$`)
	fakeBenchmarkPrefix = netip.MustParsePrefix("198.18.0.0/15")
	cgnatPrefix         = netip.MustParsePrefix("100.64.0.0/10")

	virtualInterfacePrefixes = []string{
		// macOS / BSD virtual interfaces
		"bridge", "utun", "awdl", "llw", "anpi", "feth", "vmenet", "vmnet", "vlan",
		"gif", "stf", "pktap", "iptap", "xhc",
		// Linux / container / VPN interfaces
		"docker", "br-", "veth", "virbr", "cni", "flannel", "kube",
		"podman", "tailscale", "wg", "tun", "tap", "zt",
	}

	virtualInterfaceIndexedPrefixes = []string{
		"lo", "ap",
	}

	virtualInterfaceSubstrings = []string{
		// Windows virtual adapters & VPNs
		"vethernet", "wsl", "hyper-v", "vmware", "virtualbox", "vbox",
		"docker", "tailscale", "zerotier", "wintun", "wireguard",
		"clash", "sing-box", "tap-windows", "npcap", "teredo", "isatap", "loopback",
	}
)

func hasIndexedPrefix(lower, prefix string) bool {
	if !strings.HasPrefix(lower, prefix) {
		return false
	}
	rest := lower[len(prefix):]
	if rest == "" {
		return true
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] < '0' || rest[i] > '9' {
			return false
		}
	}
	return true
}

func isLoopbackInterfaceName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return hasIndexedPrefix(lower, "lo") || strings.Contains(lower, "loopback")
}

func isVirtualInterfaceName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	for _, prefix := range virtualInterfaceIndexedPrefixes {
		if hasIndexedPrefix(lower, prefix) {
			return true
		}
	}
	for _, prefix := range virtualInterfacePrefixes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	for _, sub := range virtualInterfaceSubstrings {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}

func isOverlayInterfaceName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, prefix := range []string{"utun", "tailscale", "wg"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func isFakeOrBenchmarkIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsValid() && ip.Is4() && fakeBenchmarkPrefix.Contains(ip)
}

func isCGNATIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsValid() && ip.Is4() && cgnatPrefix.Contains(ip)
}

func isNetworkZeroIPv4(ip netip.Addr, mask net.IPMask) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || !ip.Is4() {
		return false
	}
	if len(mask) == net.IPv6len {
		mask = mask[12:]
	}
	if len(mask) != net.IPv4len {
		return false
	}
	ones, bits := mask.Size()
	if bits != 32 || ones <= 0 || ones >= 31 {
		return false
	}
	a4 := ip.As4()
	return (a4[0]&^mask[0])|(a4[1]&^mask[1])|(a4[2]&^mask[2])|(a4[3]&^mask[3]) == 0
}

func physicalNICRank(name string) int {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "en0", "en1", "eth0", "wlan0":
		return 0
	}
	if strings.Contains(lower, "wi-fi") || strings.Contains(lower, "wifi") || strings.Contains(lower, "ethernet") {
		return 0
	}
	return 1
}

func compareNatural(a, b string) int {
	ia, ib := 0, 0
	for ia < len(a) && ib < len(b) {
		da := a[ia] >= '0' && a[ia] <= '9'
		db := b[ib] >= '0' && b[ib] <= '9'
		if da && db {
			ja, jb := ia, ib
			for ja < len(a) && a[ja] >= '0' && a[ja] <= '9' {
				ja++
			}
			for jb < len(b) && b[jb] >= '0' && b[jb] <= '9' {
				jb++
			}
			na, errA := strconv.Atoi(a[ia:ja])
			nb, errB := strconv.Atoi(b[ib:jb])
			if errA == nil && errB == nil && na != nb {
				if na < nb {
					return -1
				}
				return 1
			}
			if c := strings.Compare(a[ia:ja], b[ib:jb]); c != 0 {
				return c
			}
			ia, ib = ja, jb
			continue
		}
		if a[ia] != b[ib] {
			if a[ia] < b[ib] {
				return -1
			}
			return 1
		}
		ia++
		ib++
	}
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}

func parseInterfaceAddr(address net.Addr) (netip.Addr, net.IPMask, bool) {
	if ipNet, ok := address.(*net.IPNet); ok && ipNet != nil {
		ip, valid := netip.AddrFromSlice(ipNet.IP)
		if !valid {
			return netip.Addr{}, nil, false
		}
		return ip.Unmap(), ipNet.Mask, true
	}
	text, prefixLen, hasPrefix := strings.Cut(address.String(), "/")
	ip, err := netip.ParseAddr(text)
	if err != nil {
		return netip.Addr{}, nil, false
	}
	ip = ip.Unmap()
	var mask net.IPMask
	if hasPrefix && ip.Is4() {
		if ones, err := strconv.Atoi(prefixLen); err == nil && ones >= 0 && ones <= 32 {
			mask = net.CIDRMask(ones, 32)
		}
	}
	return ip, mask, true
}

func ipv4SubnetPrefix(ip netip.Addr, mask net.IPMask) (netip.Prefix, bool) {
	ip = ip.Unmap()
	if !ip.IsValid() || !ip.Is4() {
		return netip.Prefix{}, false
	}
	if len(mask) == net.IPv6len {
		mask = mask[12:]
	}
	if len(mask) != net.IPv4len {
		return netip.Prefix{}, false
	}
	ones, bits := mask.Size()
	if bits != 32 || ones <= 0 || ones >= 32 {
		return netip.Prefix{}, false
	}
	return netip.PrefixFrom(ip, ones).Masked(), true
}

func defaultRouteIPv4() netip.Addr {
	conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 9})
	if err != nil {
		return netip.Addr{}
	}
	defer conn.Close()
	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || addr == nil {
		return netip.Addr{}
	}
	ip, ok := netip.AddrFromSlice(addr.IP)
	if !ok {
		return netip.Addr{}
	}
	return ip.Unmap()
}

func localHostInfo() (hostName string, ips []string) {
	return readHostInfoWithPrimary(os.Hostname, net.Interfaces, (*net.Interface).Addrs, defaultRouteIPv4())
}

func readHostInfo(hostname func() (string, error), interfaces func() ([]net.Interface, error), addrs func(*net.Interface) ([]net.Addr, error)) (string, []string) {
	return readHostInfoWithPrimary(hostname, interfaces, addrs, netip.Addr{})
}

func readHostInfoWithPrimary(hostname func() (string, error), interfaces func() ([]net.Interface, error), addrs func(*net.Interface) ([]net.Addr, error), primaryIP netip.Addr) (string, []string) {
	name, err := hostname()
	if err != nil {
		name = ""
	}
	primaryIP = primaryIP.Unmap()
	type hostCandidate struct {
		primary   bool
		nicRank   int
		ifaceName string
		ip        netip.Addr
		prefix    netip.Prefix
		ipText    string
	}
	var tiers [3][]hostCandidate
	ifaces, err := interfaces()
	if err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			addresses, err := addrs(&iface)
			if err != nil {
				continue
			}
			virtual := iface.Flags&net.FlagPointToPoint != 0 || isVirtualInterfaceName(iface.Name)
			nicRank := physicalNICRank(iface.Name)
			ifaceLower := strings.ToLower(strings.TrimSpace(iface.Name))
			for _, address := range addresses {
				ip, mask, ok := parseInterfaceAddr(address)
				if !ok || !ip.Is4() || ip.IsLoopback() || isFakeOrBenchmarkIP(ip) || isCGNATIP(ip) {
					continue
				}
				prefix, _ := ipv4SubnetPrefix(ip, mask)
				cand := hostCandidate{
					primary:   primaryIP.IsValid() && ip == primaryIP,
					nicRank:   nicRank,
					ifaceName: ifaceLower,
					ip:        ip,
					prefix:    prefix,
					ipText:    ip.String(),
				}
				switch {
				case ip.IsPrivate():
					if isNetworkZeroIPv4(ip, mask) {
						continue
					}
					tier := 0
					if virtual {
						tier = 1
					}
					tiers[tier] = append(tiers[tier], cand)
				case ip.IsLinkLocalUnicast():
					tiers[2] = append(tiers[2], cand)
				}
			}
		}
	}

	var chosen []hostCandidate
	for i := range tiers {
		if len(tiers[i]) > 0 {
			chosen = tiers[i]
			break
		}
	}
	slices.SortFunc(chosen, func(a, b hostCandidate) int {
		if a.primary != b.primary {
			if a.primary {
				return -1
			}
			return 1
		}
		if a.nicRank != b.nicRank {
			return a.nicRank - b.nicRank
		}
		if c := compareNatural(a.ifaceName, b.ifaceName); c != 0 {
			return c
		}
		return strings.Compare(a.ipText, b.ipText)
	})
	ips := make([]string, 0, len(chosen))
	backups := make([]string, 0)
	seen := make(map[netip.Addr]struct{}, len(chosen))
	seenSubnets := make([]netip.Prefix, 0, len(chosen))
	for _, cand := range chosen {
		if _, dup := seen[cand.ip]; dup {
			continue
		}
		seen[cand.ip] = struct{}{}
		if cand.prefix.IsValid() {
			subnetDup := false
			for _, existing := range seenSubnets {
				if existing.Contains(cand.prefix.Addr()) || cand.prefix.Contains(existing.Addr()) {
					subnetDup = true
					break
				}
			}
			if subnetDup {
				backups = append(backups, cand.ipText)
				continue
			}
			seenSubnets = append(seenSubnets, cand.prefix)
		}
		ips = append(ips, cand.ipText)
	}
	ips = append(ips, backups...)
	return strings.TrimSpace(name), ips
}

func isMDNS(address string) bool { return mdnsName.MatchString(address) }

func lanIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || isFakeOrBenchmarkIP(ip) {
		return false
	}
	if ip.IsPrivate() || ip.IsLoopback() || isCGNATIP(ip) {
		return true
	}
	return ip.Is4() && ip.IsLinkLocalUnicast()
}

func lanAddress(address string) bool {
	ip, err := netip.ParseAddr(address)
	return err == nil && lanIP(ip)
}

func lanInterfaceFilter(ifaces []net.Interface) func(string) bool {
	return lanInterfaceFilterWithAddrs(ifaces, func(iface *net.Interface) ([]net.Addr, error) {
		if iface.Index <= 0 {
			return nil, nil
		}
		return iface.Addrs()
	})
}

func lanInterfaceFilterWithAddrs(ifaces []net.Interface, addrs func(*net.Interface) ([]net.Addr, error)) func(string) bool {
	loopbackNames := make(map[string]struct{})
	overlayNames := make(map[string]struct{})
	hasRealNIC := false
	for _, iface := range ifaces {
		lower := strings.ToLower(strings.TrimSpace(iface.Name))
		if iface.Flags&net.FlagLoopback != 0 {
			loopbackNames[lower] = struct{}{}
			continue
		}
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		if isOverlayInterfaceName(lower) && addrs != nil {
			if list, err := addrs(&iface); err == nil {
				for _, address := range list {
					if ip, _, ok := parseInterfaceAddr(address); ok && isCGNATIP(ip) {
						overlayNames[lower] = struct{}{}
						break
					}
				}
			}
			continue
		}
		if iface.Flags&net.FlagPointToPoint == 0 && !isVirtualInterfaceName(iface.Name) {
			hasRealNIC = true
		}
	}
	if !hasRealNIC {
		return func(string) bool { return true }
	}
	return func(name string) bool {
		lower := strings.ToLower(strings.TrimSpace(name))
		if _, ok := loopbackNames[lower]; ok || isLoopbackInterfaceName(lower) {
			return true
		}
		if _, ok := overlayNames[lower]; ok {
			return true
		}
		return !isVirtualInterfaceName(lower)
	}
}

func hostHasPrivateLAN(ifaces []net.Interface, addrs func(*net.Interface) ([]net.Addr, error)) bool {
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 ||
			iface.Flags&net.FlagPointToPoint != 0 || isVirtualInterfaceName(iface.Name) {
			continue
		}
		list, err := addrs(&iface)
		if err != nil {
			continue
		}
		for _, address := range list {
			ip, mask, ok := parseInterfaceAddr(address)
			if !ok || isFakeOrBenchmarkIP(ip) || isCGNATIP(ip) {
				continue
			}
			if ip.IsPrivate() && (!ip.Is4() || !isNetworkZeroIPv4(ip, mask)) {
				return true
			}
		}
	}
	return false
}

func h264Level(fmtp string) int {
	for field := range strings.SplitSeq(fmtp, ";") {
		key, value, ok := strings.Cut(field, "=")
		value = strings.TrimSpace(value)
		if ok && strings.EqualFold(strings.TrimSpace(key), "profile-level-id") && len(value) == 6 {
			if profile, err := strconv.ParseUint(value, 16, 24); err == nil {
				return int(profile & 0xff)
			}
		}
	}
	return 31
}

var (
	defaultTCPMuxMu  sync.Mutex
	defaultTCPMuxVal ice.TCPMux
)

func sharedDefaultTCPMux() ice.TCPMux {
	defaultTCPMuxMu.Lock()
	defer defaultTCPMuxMu.Unlock()
	if defaultTCPMuxVal != nil {
		return defaultTCPMuxVal
	}
	ln, err := net.Listen("tcp4", ":0")
	if err != nil {
		return nil
	}
	defaultTCPMuxVal = webrtc.NewICETCPMux(nil, ln, 8)
	return defaultTCPMuxVal
}

const (
	lanBWEInitialBitrate      = 6_000_000
	lanBWEMinBitrate          = 1_500_000
	lanBWEMaxBitrate          = 40_000_000
	iceUDPSocketBufBytes      = 4 << 20 // 4 MiB target OS UDP socket read/write buffer
	sctpMaxRecvBufferSize     = 4 << 20 // 4 MiB SCTP receive window (a_rwnd)
	iceHostAcceptanceMinWait  = 200 * time.Millisecond
	icePrflxAcceptanceMinWait = 1000 * time.Millisecond
)

var iceUDPBufferFallbackSizes = []int{
	4 << 20,
	2 << 20,
	1 << 20,
	512 << 10,
}

func tuneUDPSocketBuffers(conn any, targetBytes int) {
	if conn == nil || targetBytes <= 0 {
		return
	}
	type readBufSetter interface{ SetReadBuffer(int) error }
	type writeBufSetter interface{ SetWriteBuffer(int) error }

	trySet := func(set func(int) error) {
		if set(targetBytes) == nil {
			return
		}
		for _, sz := range iceUDPBufferFallbackSizes {
			if sz < targetBytes && set(sz) == nil {
				return
			}
		}
	}
	if rc, ok := conn.(readBufSetter); ok {
		trySet(rc.SetReadBuffer)
	}
	if wc, ok := conn.(writeBufSetter); ok {
		trySet(wc.SetWriteBuffer)
	}
}

type bufferedUDPNet struct {
	transport.Net
	bufBytes int
}

type bufferedListenConfig struct {
	transport.ListenConfig
	bufBytes int
}

func (c bufferedListenConfig) ListenPacket(ctx context.Context, network, address string) (net.PacketConn, error) {
	conn, err := c.ListenConfig.ListenPacket(ctx, network, address)
	if err != nil {
		return nil, err
	}
	tuneUDPSocketBuffers(conn, c.bufBytes)
	return conn, nil
}

func newBufferedUDPNet(bufBytes int) (transport.Net, error) {
	base, err := stdnet.NewNet()
	if err != nil {
		return nil, err
	}
	return &bufferedUDPNet{Net: base, bufBytes: bufBytes}, nil
}

func (n *bufferedUDPNet) ListenUDP(network string, locAddr *net.UDPAddr) (transport.UDPConn, error) {
	conn, err := n.Net.ListenUDP(network, locAddr)
	if err != nil {
		return nil, err
	}
	tuneUDPSocketBuffers(conn, n.bufBytes)
	return conn, nil
}

func (n *bufferedUDPNet) DialUDP(network string, laddr, raddr *net.UDPAddr) (transport.UDPConn, error) {
	conn, err := n.Net.DialUDP(network, laddr, raddr)
	if err != nil {
		return nil, err
	}
	tuneUDPSocketBuffers(conn, n.bufBytes)
	return conn, nil
}

func (n *bufferedUDPNet) ListenPacket(network, address string) (net.PacketConn, error) {
	conn, err := n.Net.ListenPacket(network, address)
	if err != nil {
		return nil, err
	}
	tuneUDPSocketBuffers(conn, n.bufBytes)
	return conn, nil
}

func (n *bufferedUDPNet) CreateListenConfig(lc *net.ListenConfig) transport.ListenConfig {
	return bufferedListenConfig{ListenConfig: n.Net.CreateListenConfig(lc), bufBytes: n.bufBytes}
}

func newLANBandwidthEstimator() (cc.BandwidthEstimator, error) {
	return gcc.NewSendSideBWE(
		gcc.SendSideBWEInitialBitrate(lanBWEInitialBitrate),
		gcc.SendSideBWEMinBitrate(lanBWEMinBitrate),
		gcc.SendSideBWEMaxBitrate(lanBWEMaxBitrate),
		gcc.SendSideBWEPacer(gcc.NewNoOpPacer()),
	)
}

func lanPeerConnection() (*webrtc.PeerConnection, error) {
	return lanPeerConnectionWithTCPMux(sharedDefaultTCPMux())
}

func lanPeerConnectionWithTCPMux(tcpMux ice.TCPMux) (*webrtc.PeerConnection, error) {
	var settings webrtc.SettingEngine
	preferPrivate := false
	if ifaces, err := net.Interfaces(); err == nil {
		settings.SetInterfaceFilter(lanInterfaceFilterWithAddrs(ifaces, (*net.Interface).Addrs))
		preferPrivate = hostHasPrivateLAN(ifaces, (*net.Interface).Addrs)
	}
	localFilter := func(ip net.IP) bool {
		address, ok := netip.AddrFromSlice(ip)
		if !ok || !lanIP(address) {
			return false
		}
		address = address.Unmap()
		if preferPrivate && address.IsLinkLocalUnicast() {
			return false
		}
		return true
	}
	remoteFilter := func(ip net.IP) bool {
		address, ok := netip.AddrFromSlice(ip)
		return ok && lanIP(address)
	}
	settings.SetIPFilter(localFilter)
	settings.SetRemoteIPFilter(remoteFilter)
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6, webrtc.NetworkTypeTCP4})
	if netStack, err := newBufferedUDPNet(iceUDPSocketBufBytes); err == nil {
		settings.SetNet(netStack)
	}
	settings.SetSCTPMaxReceiveBufferSize(sctpMaxRecvBufferSize)
	if tcpMux != nil {
		settings.SetICETCPMux(tcpMux)
	}
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	// Give same-subnet host candidates a window to complete checks before any
	// lower-priority host (or router-NAT'd prflx) pair can be nominated.
	settings.SetHostAcceptanceMinWait(iceHostAcceptanceMinWait)
	settings.SetPrflxAcceptanceMinWait(icePrflxAcceptanceMinWait)
	engine := &webrtc.MediaEngine{}
	_ = engine.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: transportCCURI}, webrtc.RTPCodecTypeVideo)
	_ = engine.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: playoutDelayURI}, webrtc.RTPCodecTypeVideo)
	feedback := []webrtc.RTCPFeedback{{Type: "nack"}, {Type: "nack", Parameter: "pli"}, {Type: "ccm", Parameter: "fir"}, {Type: "transport-cc"}}
	for _, codec := range []webrtc.RTPCodecParameters{
		{PayloadType: 116, RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH265, ClockRate: 90000, RTCPFeedback: feedback}},
		{PayloadType: 106, RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f", RTCPFeedback: feedback}},
	} {
		if err := engine.RegisterCodec(codec, webrtc.RTPCodecTypeVideo); err != nil {
			return nil, err
		}
	}
	registry := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(engine, registry); err != nil {
		return nil, err
	}
	twccFactory, err := twcc.NewHeaderExtensionInterceptor()
	if err != nil {
		return nil, err
	}
	ccFactory, err := cc.NewInterceptor(newLANBandwidthEstimator)
	if err != nil {
		return nil, err
	}
	ccFactory.OnNewPeerConnection(func(_ string, estimator cc.BandwidthEstimator) {
		estimator.OnTargetBitrateChange(func(bitrate int) {
			if bitrate > 0 {
				latestBWEBitrate.Store(int64(bitrate))
			}
		})
	})
	registry.Add(ccFactory)
	registry.Add(twccFactory)
	return webrtc.NewAPI(
		webrtc.WithSettingEngine(settings),
		webrtc.WithMediaEngine(engine),
		webrtc.WithInterceptorRegistry(registry),
	).NewPeerConnection(webrtc.Configuration{})
}

type candidateFilterStats struct {
	udp      int
	tcp      int
	filtered int
}

func candidateInfo(raw string) (address string, isTCP bool, ok bool) {
	candidate, err := ice.UnmarshalCandidate(raw)
	if err != nil || candidate.Component() != 1 || candidate.Port() < 1 || candidate.Port() > 65535 {
		return "", false, false
	}
	nt := candidate.NetworkType()
	if !nt.IsUDP() && !nt.IsTCP() {
		return "", false, false
	}
	address = candidate.Address()
	switch candidate.Type() {
	case ice.CandidateTypeHost:
		return address, nt.IsTCP(), lanAddress(address) || isMDNS(address)
	case ice.CandidateTypePeerReflexive:
		return address, nt.IsTCP(), lanAddress(address)
	default:
		return "", false, false
	}
}

func candidateAddress(raw string) (string, bool) {
	address, _, ok := candidateInfo(raw)
	return address, ok
}

func filterOffer(raw string) (string, []webrtc.ICECandidateInit, error) {
	clean, candidates, _, err := filterOfferStats(raw)
	return clean, candidates, err
}

func filterOfferStats(raw string) (string, []webrtc.ICECandidateInit, candidateFilterStats, error) {
	var offer sdp.SessionDescription
	var stats candidateFilterStats
	if err := offer.UnmarshalString(raw); err != nil {
		return "", nil, stats, err
	}
	var applications, videos int
	for _, media := range offer.MediaDescriptions {
		switch media.MediaName.Media {
		case "application":
			applications++
		case "video":
			videos++
			directions := 0
			for _, attribute := range media.Attributes {
				switch attribute.Key {
				case "recvonly":
					directions++
				case "sendrecv", "sendonly", "inactive":
					return "", nil, stats, errors.New("expected receive-only video")
				}
			}
			if directions != 1 {
				return "", nil, stats, errors.New("expected receive-only video")
			}
		default:
			return "", nil, stats, errors.New("unexpected phone media")
		}
	}
	if applications != 1 || videos > 1 {
		return "", nil, stats, errors.New("unexpected phone media count")
	}
	var candidates []webrtc.ICECandidateInit
	strip := func(attributes []sdp.Attribute) []sdp.Attribute {
		filtered := attributes[:0]
		for _, attribute := range attributes {
			switch attribute.Key {
			case "candidate":
				if _, isTCP, ok := candidateInfo(attribute.Value); ok && len(candidates) < 256 {
					if isTCP {
						stats.tcp++
					} else {
						stats.udp++
					}
					candidates = append(candidates, webrtc.ICECandidateInit{Candidate: "candidate:" + attribute.Value})
				} else {
					stats.filtered++
				}
			case "end-of-candidates", "remote-candidates":
			default:
				filtered = append(filtered, attribute)
			}
		}
		return filtered
	}
	offer.Attributes = strip(offer.Attributes)
	for _, media := range offer.MediaDescriptions {
		media.Attributes = strip(media.Attributes)
	}
	clean, err := offer.Marshal()
	return string(clean), candidates, stats, err
}

func selectedLAN(candidate *webrtc.ICECandidate) bool {
	return candidate != nil &&
		(candidate.Protocol == webrtc.ICEProtocolUDP || candidate.Protocol == webrtc.ICEProtocolTCP) &&
		lanAddress(candidate.Address) &&
		(candidate.Typ == webrtc.ICECandidateTypeHost || candidate.Typ == webrtc.ICECandidateTypePrflx)
}

func selectedIPs(pc *webrtc.PeerConnection) (string, string) {
	if pc == nil {
		return "", ""
	}
	sctp := pc.SCTP()
	if sctp == nil || sctp.Transport() == nil || sctp.Transport().ICETransport() == nil {
		return "", ""
	}
	pair, err := sctp.Transport().ICETransport().GetSelectedCandidatePair()
	if err != nil || pair == nil || !selectedLAN(pair.Local) || !selectedLAN(pair.Remote) {
		return "", ""
	}
	return pair.Local.Address, pair.Remote.Address
}

func candidatePairSummary(pc *webrtc.PeerConnection) string {
	if pc == nil {
		return ""
	}
	sctp := pc.SCTP()
	if sctp == nil || sctp.Transport() == nil || sctp.Transport().ICETransport() == nil {
		return ""
	}
	pair, err := sctp.Transport().ICETransport().GetSelectedCandidatePair()
	if err != nil || pair == nil || pair.Local == nil || pair.Remote == nil {
		return ""
	}
	return fmt.Sprintf("local=%s:%d remote=%s:%d pair=%s/%s proto=%s",
		pair.Local.Address, pair.Local.Port,
		pair.Remote.Address, pair.Remote.Port,
		pair.Local.Typ, pair.Remote.Typ, pair.Local.Protocol)
}

func openMDNS() *mdns.Conn {
	var packet4 *ipv4.PacketConn
	var packet6 *ipv6.PacketConn
	if socket, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}); err == nil {
		packet4 = ipv4.NewPacketConn(socket)
	}
	if socket, err := net.ListenUDP("udp6", &net.UDPAddr{IP: net.ParseIP("ff02::fb"), Port: 5353}); err == nil {
		packet6 = ipv6.NewPacketConn(socket)
	}
	if packet4 == nil && packet6 == nil {
		return nil
	}
	resolver, err := mdns.NewServer(packet4, packet6)
	if err != nil {
		if packet4 != nil {
			_ = packet4.Close()
		}
		if packet6 != nil {
			_ = packet6.Close()
		}
		return nil
	}
	return resolver
}

func (p *peer) resolveCandidate(candidate webrtc.ICECandidateInit, name string) {
	select {
	case p.resolving <- struct{}{}:
	default:
		return
	}
	go func() {
		defer func() { <-p.resolving }()
		p.resolveOnce.Do(func() {
			if resolver := openMDNS(); resolver != nil {
				p.resolver = resolver
				context.AfterFunc(p.ctx, func() { _ = resolver.Close() })
			}
		})
		if p.resolver == nil {
			return
		}
		ctx, cancel := context.WithTimeout(p.ctx, 3*time.Second)
		defer cancel()
		_, ip, err := p.resolver.QueryAddr(ctx, strings.ToLower(name))
		if err != nil || !lanIP(ip) || ctx.Err() != nil {
			return
		}
		fields := strings.Fields(candidate.Candidate)
		if len(fields) < 8 || fields[4] != name {
			return
		}
		fields[4] = ip.Unmap().String()
		candidate.Candidate = strings.Join(fields, " ")
		_ = p.pc.AddICECandidate(candidate)
	}()
}
