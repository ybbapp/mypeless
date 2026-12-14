package phonemic

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/mdns/v2"
	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

var mdnsName = regexp.MustCompile(`(?i)^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.local$`)

func localHostInfo() (hostName string, ips []string) {
	return readHostInfo(os.Hostname, net.Interfaces, (*net.Interface).Addrs)
}

func readHostInfo(hostname func() (string, error), interfaces func() ([]net.Interface, error), addrs func(*net.Interface) ([]net.Addr, error)) (string, []string) {
	name, err := hostname()
	if err != nil {
		name = ""
	}
	ips := []string{}
	seen := make(map[netip.Addr]struct{})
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
			for _, address := range addresses {
				text, _, _ := strings.Cut(address.String(), "/")
				ip, err := netip.ParseAddr(text)
				ip = ip.Unmap()
				if err != nil || !ip.Is4() || !(ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
					continue
				}
				if _, exists := seen[ip]; !exists {
					seen[ip] = struct{}{}
					ips = append(ips, ip.String())
				}
			}
		}
	}
	slices.Sort(ips)
	return strings.TrimSpace(name), ips
}

func isMDNS(address string) bool { return mdnsName.MatchString(address) }

func lanIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLoopback()
}

func lanAddress(address string) bool {
	ip, err := netip.ParseAddr(address)
	return err == nil && lanIP(ip)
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

func lanPeerConnection() (*webrtc.PeerConnection, error) {
	var settings webrtc.SettingEngine
	filter := func(ip net.IP) bool {
		address, ok := netip.AddrFromSlice(ip)
		return ok && lanIP(address)
	}
	settings.SetIPFilter(filter)
	settings.SetRemoteIPFilter(filter)
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	engine := &webrtc.MediaEngine{}
	feedback := []webrtc.RTCPFeedback{{Type: "nack"}, {Type: "nack", Parameter: "pli"}, {Type: "ccm", Parameter: "fir"}}
	for _, codec := range []webrtc.RTPCodecParameters{
		{PayloadType: 116, RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH265, ClockRate: 90000, RTCPFeedback: feedback}},
		{PayloadType: 106, RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f", RTCPFeedback: feedback}},
	} {
		if err := engine.RegisterCodec(codec, webrtc.RTPCodecTypeVideo); err != nil {
			return nil, err
		}
	}
	return webrtc.NewAPI(webrtc.WithSettingEngine(settings), webrtc.WithMediaEngine(engine)).NewPeerConnection(webrtc.Configuration{})
}

func candidateAddress(raw string) (string, bool) {
	candidate, err := ice.UnmarshalCandidate(raw)
	if err != nil || !candidate.NetworkType().IsUDP() || candidate.Component() != 1 ||
		candidate.Port() < 1 || candidate.Port() > 65535 {
		return "", false
	}
	address := candidate.Address()
	switch candidate.Type() {
	case ice.CandidateTypeHost:
		return address, lanAddress(address) || isMDNS(address)
	case ice.CandidateTypePeerReflexive:
		return address, lanAddress(address)
	default:
		return "", false
	}
}

func filterOffer(raw string) (string, []webrtc.ICECandidateInit, error) {
	var offer sdp.SessionDescription
	if err := offer.UnmarshalString(raw); err != nil {
		return "", nil, err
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
					return "", nil, errors.New("expected receive-only video")
				}
			}
			if directions != 1 {
				return "", nil, errors.New("expected receive-only video")
			}
		default:
			return "", nil, errors.New("unexpected phone media")
		}
	}
	if applications != 1 || videos > 1 {
		return "", nil, errors.New("unexpected phone media count")
	}
	var candidates []webrtc.ICECandidateInit
	strip := func(attributes []sdp.Attribute) []sdp.Attribute {
		filtered := attributes[:0]
		for _, attribute := range attributes {
			switch attribute.Key {
			case "candidate":
				if _, ok := candidateAddress(attribute.Value); ok && len(candidates) < 256 {
					candidates = append(candidates, webrtc.ICECandidateInit{Candidate: "candidate:" + attribute.Value})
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
	return string(clean), candidates, err
}

func selectedLAN(candidate *webrtc.ICECandidate) bool {
	return candidate != nil && candidate.Protocol == webrtc.ICEProtocolUDP && lanAddress(candidate.Address) &&
		(candidate.Typ == webrtc.ICECandidateTypeHost || candidate.Typ == webrtc.ICECandidateTypePrflx)
}

func selectedIPs(pc *webrtc.PeerConnection) (string, string) {
	pair, err := pc.SCTP().Transport().ICETransport().GetSelectedCandidatePair()
	if err != nil || pair == nil || !selectedLAN(pair.Local) || !selectedLAN(pair.Remote) {
		return "", ""
	}
	return pair.Local.Address, pair.Remote.Address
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
