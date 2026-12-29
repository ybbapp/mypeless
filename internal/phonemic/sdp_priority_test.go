package phonemic

import (
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/pion/webrtc/v4"
)

func extractCandidatePriority(t *testing.T, line string) uint32 {
	t.Helper()
	body := strings.TrimPrefix(line, "a=candidate:")
	body = strings.TrimPrefix(body, "candidate:")
	fields := strings.Fields(body)
	if len(fields) < 8 {
		t.Fatalf("malformed candidate line: %q", line)
	}
	v, err := strconv.ParseUint(fields[3], 10, 32)
	if err != nil {
		t.Fatalf("invalid priority in %q: %v", line, err)
	}
	return uint32(v)
}

func testInterfacesForPriority(t *testing.T) ([]net.Interface, func(*net.Interface) ([]net.Addr, error)) {
	t.Helper()
	makeAddrs := func(cidrs ...string) []net.Addr {
		out := make([]net.Addr, 0, len(cidrs))
		for _, cidr := range cidrs {
			ip, network, err := net.ParseCIDR(cidr)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, &net.IPNet{IP: ip, Mask: network.Mask})
		}
		return out
	}
	ifaces := []net.Interface{
		{Name: "en0", Flags: net.FlagUp},
		{Name: "en1", Flags: net.FlagUp},
		{Name: "vlan0", Flags: net.FlagUp},
		{Name: "bridge100", Flags: net.FlagUp},
		{Name: "utun4", Flags: net.FlagUp | net.FlagPointToPoint},
		{Name: "en11", Flags: net.FlagUp},
	}
	addrs := func(iface *net.Interface) ([]net.Addr, error) {
		switch iface.Name {
		case "en0":
			return makeAddrs("10.1.0.99/24"), nil
		case "en1":
			return makeAddrs("192.168.50.50/24"), nil
		case "vlan0":
			return makeAddrs("172.16.10.2/24"), nil
		case "bridge100":
			return makeAddrs("192.168.139.3/24"), nil
		case "utun4":
			return makeAddrs("100.64.0.251/10"), nil
		case "en11":
			return makeAddrs("169.254.60.8/16"), nil
		default:
			return nil, nil
		}
	}
	return ifaces, addrs
}

func TestPrioritizeSDPCandidatesStrictOrderingAndFormula(t *testing.T) {
	ifaces, addrs := testInterfacesForPriority(t)
	p := newCandidatePrioritizerFromInterfaces(
		netip.MustParseAddr("10.1.0.99"),
		netip.MustParseAddr("10.1.0.168"),
		ifaces,
		addrs,
	)

	// Component 1 UDP host candidates from every tier.
	candDirect := "a=candidate:1 1 UDP 2130706431 10.1.0.99 50001 typ host generation 0"
	candSameSubnetPeer := "a=candidate:2 1 UDP 2130706431 10.1.0.168 50002 typ host raddr 0.0.0.0 rport 0 generation 0"
	candOtherLAN := "a=candidate:3 1 UDP 2130706431 192.168.50.50 50003 typ host generation 0"
	candVLAN := "a=candidate:4 1 UDP 2130706431 172.16.10.2 50004 typ host generation 0"
	candBridge := "a=candidate:5 1 UDP 2130706431 192.168.139.3 50005 typ host generation 0"
	candTailscale := "a=candidate:6 1 UDP 2130706431 100.64.0.251 50006 typ host generation 0"
	candLinkLocal := "a=candidate:7 1 UDP 2130706431 169.254.60.8 50007 typ host generation 0"
	candComp2 := "a=candidate:8 2 UDP 2130706430 10.1.0.99 50008 typ host generation 0"
	candTCP := "a=candidate:9 1 TCP 1518280447 100.64.0.251 9 typ host tcptype active"
	candMDNS := "a=candidate:10 1 UDP 2130706431 host.local 50010 typ host"
	candSrflx := "a=candidate:11 1 UDP 1686052607 192.168.50.50 50011 typ srflx raddr 10.1.0.99 rport 50011"
	candMalformed := "a=candidate:broken line"

	sdpIn := strings.Join([]string{
		"v=0",
		"m=application 9 UDP/DTLS/SCTP webrtc-datachannel",
		candTailscale,
		candVLAN,
		candOtherLAN,
		candDirect,
		candSameSubnetPeer,
		candBridge,
		candLinkLocal,
		candComp2,
		candTCP,
		candMDNS,
		candSrflx,
		candMalformed,
		"a=end-of-candidates",
		"",
	}, "\r\n")

	got := prioritizeSDPCandidates(sdpIn, p)
	lines := strings.Split(got, "\r\n")
	if len(lines) != strings.Count(sdpIn, "\r\n")+1 {
		t.Fatalf("line count changed: got %d, want %d (must not drop any line)", len(lines), strings.Count(sdpIn, "\r\n")+1)
	}

	candLines := make([]string, 0)
	for _, line := range lines {
		if strings.HasPrefix(line, "a=candidate:") {
			candLines = append(candLines, line)
		}
	}
	if len(candLines) != 12 {
		t.Fatalf("expected all 12 candidate lines preserved (zero drops), got %d", len(candLines))
	}

	prioTS := extractCandidatePriority(t, candLines[0])
	prioVLAN := extractCandidatePriority(t, candLines[1])
	prioOther := extractCandidatePriority(t, candLines[2])
	prioDirect := extractCandidatePriority(t, candLines[3])
	prioPeerSame := extractCandidatePriority(t, candLines[4])
	prioBridge := extractCandidatePriority(t, candLines[5])
	prioLinkLocal := extractCandidatePriority(t, candLines[6])
	prioComp2 := extractCandidatePriority(t, candLines[7])

	// Strict RFC 8445 priority formula verification:
	// priority = (2^24)*(typePref) + (2^8)*(localPref) + (256 - componentID)
	want := func(localPref, comp uint32) uint32 {
		return (1<<24)*126 + (1<<8)*localPref + (256 - comp)
	}
	if prioDirect != want(65535, 1) {
		t.Fatalf("direct priority = %d, want %d", prioDirect, want(65535, 1))
	}
	if prioPeerSame != want(65535, 1) {
		t.Fatalf("same-subnet peer priority = %d, want %d", prioPeerSame, want(65535, 1))
	}
	if prioOther != want(49152, 1) {
		t.Fatalf("other physical LAN priority = %d, want %d", prioOther, want(49152, 1))
	}
	if prioVLAN != want(32768, 1) || prioBridge != want(32768, 1) {
		t.Fatalf("virtual/VLAN priority = %d / %d, want %d", prioVLAN, prioBridge, want(32768, 1))
	}
	if prioTS != want(16384, 1) || prioLinkLocal != want(16384, 1) {
		t.Fatalf("overlay/link-local priority = %d / %d, want %d", prioTS, prioLinkLocal, want(16384, 1))
	}
	if prioComp2 != want(65535, 2) {
		t.Fatalf("component 2 priority = %d, want %d", prioComp2, want(65535, 2))
	}

	// Strict tier ordering.
	if !(prioDirect > prioOther && prioOther > prioVLAN && prioVLAN > prioTS) {
		t.Fatalf("ordering violated: direct=%d other=%d vlan=%d ts=%d", prioDirect, prioOther, prioVLAN, prioTS)
	}

	// Non-priority fields (raddr/rport/generation) must be preserved verbatim.
	if !strings.HasSuffix(candLines[4], "10.1.0.168 50002 typ host raddr 0.0.0.0 rport 0 generation 0") {
		t.Fatalf("raddr/rport/generation corrupted: %q", candLines[4])
	}
	// TCP, mDNS, srflx, and malformed lines must pass through untouched.
	if candLines[8] != candTCP {
		t.Fatalf("TCP candidate modified: %q", candLines[8])
	}
	if candLines[9] != candMDNS {
		t.Fatalf("mDNS candidate modified: %q", candLines[9])
	}
	if candLines[10] != candSrflx {
		t.Fatalf("srflx candidate modified: %q", candLines[10])
	}
	if candLines[11] != candMalformed {
		t.Fatalf("malformed candidate modified: %q", candLines[11])
	}
}

func TestPrioritizeCandidateInitPreservesPrefixAndZeroDrops(t *testing.T) {
	ifaces, addrs := testInterfacesForPriority(t)
	p := newCandidatePrioritizerFromInterfaces(
		netip.MustParseAddr("10.1.0.99"),
		netip.MustParseAddr("10.1.0.168"),
		ifaces,
		addrs,
	)

	init := webrtc.ICECandidateInit{
		Candidate: "candidate:6 1 UDP 2130706431 100.64.0.251 50006 typ host generation 0",
	}
	got := prioritizeCandidateInit(init, p)
	if !strings.HasPrefix(got.Candidate, "candidate:") {
		t.Fatalf("lost candidate: prefix: %q", got.Candidate)
	}
	if prio := extractCandidatePriority(t, got.Candidate); prio != rfc8445Priority(iceTypePrefHost, iceLocalPrefOverlay, 1) {
		t.Fatalf("unexpected Tailscale candidate priority: %d", prio)
	}
}

func TestParseAddrHelpers(t *testing.T) {
	if ip := parseNetAddrIP(&net.TCPAddr{IP: net.ParseIP("::ffff:10.1.0.99"), Port: 19421}); ip != netip.MustParseAddr("10.1.0.99") {
		t.Fatalf("got %v, want 10.1.0.99", ip)
	}
	if ip := parseHostPortIP("192.168.50.10:54321"); ip != netip.MustParseAddr("192.168.50.10") {
		t.Fatalf("got %v, want 192.168.50.10", ip)
	}
	if ip := parseHostPortIP("[::ffff:10.1.0.168]:54321"); ip != netip.MustParseAddr("10.1.0.168") {
		t.Fatalf("got %v, want 10.1.0.168", ip)
	}
	if ip := parseHostPortIP("not-an-ip"); ip.IsValid() {
		t.Fatalf("expected invalid addr, got %v", ip)
	}
}

func TestDirectLANPrioritizerDoesNotAffectBWEStartup(t *testing.T) {
	bwe, err := newLANBandwidthEstimator()
	if err != nil {
		t.Fatalf("newLANBandwidthEstimator failed: %v", err)
	}
	if got := bwe.GetTargetBitrate(); got != lanBWEInitialBitrate {
		t.Fatalf("initial BWE bitrate = %d, want %d", got, lanBWEInitialBitrate)
	}
}

func eloTestInterfaces(t *testing.T) ([]net.Interface, func(*net.Interface) ([]net.Addr, error)) {
	t.Helper()
	makeAddrs := func(cidrs ...string) []net.Addr {
		out := make([]net.Addr, 0, len(cidrs))
		for _, cidr := range cidrs {
			ip, network, err := net.ParseCIDR(cidr)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, &net.IPNet{IP: ip, Mask: network.Mask})
		}
		return out
	}
	ifaces := []net.Interface{
		{Name: "en0", Flags: net.FlagUp},
		{Name: "en1", Flags: net.FlagUp},
		{Name: "vlan0", Flags: net.FlagUp},
		{Name: "vlan1", Flags: net.FlagUp},
		{Name: "utun4", Flags: net.FlagUp | net.FlagPointToPoint},
	}
	addrs := func(iface *net.Interface) ([]net.Addr, error) {
		switch iface.Name {
		case "en0":
			return makeAddrs("192.168.50.50/23"), nil
		case "en1":
			return makeAddrs("10.1.0.99/16"), nil
		case "vlan0":
			return makeAddrs("192.168.52.75/24"), nil
		case "vlan1":
			return makeAddrs("192.168.53.106/24"), nil
		case "utun4":
			return makeAddrs("100.64.0.251/10"), nil
		default:
			return nil, nil
		}
	}
	return ifaces, addrs
}

func TestPrioritizeEloMultiNICNATDoesNotDemoteDirectL2(t *testing.T) {
	ifaces, addrs := eloTestInterfaces(t)
	p := newCandidatePrioritizerFromInterfaces(
		netip.MustParseAddr("192.168.50.50"),
		netip.MustParseAddr("192.168.53.107"),
		ifaces,
		addrs,
	)

	remoteCandidates := []webrtc.ICECandidateInit{
		{Candidate: "candidate:1 1 UDP 2130706431 10.1.0.209 41718 typ host generation 0"},
		{Candidate: "candidate:2 1 UDP 2130706431 100.64.0.88 41719 typ host generation 0"},
		{Candidate: "candidate:3 1 UDP 2130706431 169.254.10.20 41720 typ host generation 0"},
		{Candidate: "candidate:4 1 UDP 1862270975 192.168.53.107 54564 typ prflx raddr 10.1.0.209 rport 41718"},
	}
	p.observeRemoteCandidates(remoteCandidates)

	// Remote candidate rewriting must preserve highest priority on direct L2 host IP.
	gotRemoteHost := prioritizeRemoteCandidateInit(remoteCandidates[0], p)
	gotRemoteTS := prioritizeRemoteCandidateInit(remoteCandidates[1], p)
	gotRemoteLL := prioritizeRemoteCandidateInit(remoteCandidates[2], p)
	gotRemotePrflx := prioritizeRemoteCandidateInit(remoteCandidates[3], p)

	want := func(localPref uint32) uint32 {
		return rfc8445Priority(iceTypePrefHost, localPref, 1)
	}
	if prio := extractCandidatePriority(t, gotRemoteHost.Candidate); prio != want(iceLocalPrefSameSubnetLAN) {
		t.Fatalf("remote direct L2 host 10.1.0.209 priority = %d, want %d (must not be demoted)", prio, want(iceLocalPrefSameSubnetLAN))
	}
	if prio := extractCandidatePriority(t, gotRemoteTS.Candidate); prio != want(iceLocalPrefOverlay) {
		t.Fatalf("remote Tailscale priority = %d, want %d", prio, want(iceLocalPrefOverlay))
	}
	if prio := extractCandidatePriority(t, gotRemoteLL.Candidate); prio != want(iceLocalPrefOverlay) {
		t.Fatalf("remote link-local priority = %d, want %d", prio, want(iceLocalPrefOverlay))
	}
	if gotRemotePrflx.Candidate != remoteCandidates[3].Candidate {
		t.Fatalf("remote prflx modified: got %q, want %q", gotRemotePrflx.Candidate, remoteCandidates[3].Candidate)
	}

	// Local Mac SDP answer must rank en1 (10.1.0.99, same L2 as remote 10.1.0.209)
	// strictly above NAT signaling NIC en0 (192.168.50.50), vlan1, and Tailscale.
	answerIn := strings.Join([]string{
		"v=0",
		"a=candidate:1 1 UDP 2130706431 192.168.50.50 64732 typ host",
		"a=candidate:2 1 UDP 2130706431 10.1.0.99 63218 typ host",
		"a=candidate:3 1 UDP 2130706431 192.168.53.106 60000 typ host",
		"a=candidate:4 1 UDP 2130706431 100.64.0.251 60001 typ host",
		"",
	}, "\r\n")
	answerOut := prioritizeSDPCandidates(answerIn, p)
	var candLines []string
	for _, line := range strings.Split(answerOut, "\r\n") {
		if strings.HasPrefix(line, "a=candidate:") {
			candLines = append(candLines, line)
		}
	}
	if len(candLines) != 4 {
		t.Fatalf("expected all 4 local candidates preserved, got %d", len(candLines))
	}
	prioEN0 := extractCandidatePriority(t, candLines[0])
	prioEN1 := extractCandidatePriority(t, candLines[1])
	prioVLAN1 := extractCandidatePriority(t, candLines[2])
	prioUTUN := extractCandidatePriority(t, candLines[3])
	if prioEN1 != want(iceLocalPrefSameSubnetLAN) {
		t.Fatalf("Mac en1 10.1.0.99 priority = %d, want %d", prioEN1, want(iceLocalPrefSameSubnetLAN))
	}
	if prioEN0 != want(iceLocalPrefSignalingNAT) {
		t.Fatalf("Mac en0 192.168.50.50 priority = %d, want %d", prioEN0, want(iceLocalPrefSignalingNAT))
	}
	if prioVLAN1 != want(iceLocalPrefVirtual) {
		t.Fatalf("Mac vlan1 priority = %d, want %d", prioVLAN1, want(iceLocalPrefVirtual))
	}
	if prioUTUN != want(iceLocalPrefOverlay) {
		t.Fatalf("Mac utun4 priority = %d, want %d", prioUTUN, want(iceLocalPrefOverlay))
	}
	if !(prioEN1 > prioEN0 && prioEN0 > prioVLAN1 && prioVLAN1 > prioUTUN) {
		t.Fatalf("strict ordering violated: en1=%d en0=%d vlan1=%d utun4=%d", prioEN1, prioEN0, prioVLAN1, prioUTUN)
	}
}

func TestPrioritizeTrickleICETimingAndReset(t *testing.T) {
	ifaces, addrs := eloTestInterfaces(t)
	p := newCandidatePrioritizerFromInterfaces(
		netip.MustParseAddr("192.168.50.50"),
		netip.MustParseAddr("192.168.53.107"),
		ifaces,
		addrs,
	)

	// Before any remote candidate arrives, NAT signaling localIP is 57344 and en1 is 49152.
	if got := p.localPreference(netip.MustParseAddr("192.168.50.50")); got != iceLocalPrefSignalingNAT {
		t.Fatalf("before trickle en0 = %d, want %d", got, iceLocalPrefSignalingNAT)
	}
	if got := p.localPreference(netip.MustParseAddr("10.1.0.99")); got != iceLocalPrefOtherLAN {
		t.Fatalf("before trickle en1 = %d, want %d", got, iceLocalPrefOtherLAN)
	}

	// Trickle remote Tailscale candidate must NOT promote anything to 65535.
	p.observeRemoteCandidateInit(webrtc.ICECandidateInit{
		Candidate: "candidate:1 1 UDP 2130706431 100.64.0.88 41719 typ host",
	})
	if got := p.localPreference(netip.MustParseAddr("10.1.0.99")); got != iceLocalPrefOtherLAN {
		t.Fatalf("Tailscale remote host must not promote en1: got %d", got)
	}

	// Trickle remote LAN host 10.1.0.209 promotes en1 (10.1.0.99) to 65535 immediately.
	p.observeRemoteCandidateInit(webrtc.ICECandidateInit{
		Candidate: "candidate:2 1 UDP 2130706431 10.1.0.209 41718 typ host",
	})
	if got := p.localPreference(netip.MustParseAddr("10.1.0.99")); got != iceLocalPrefSameSubnetLAN {
		t.Fatalf("after trickle en1 = %d, want %d", got, iceLocalPrefSameSubnetLAN)
	}
	if got := p.localPreference(netip.MustParseAddr("192.168.50.50")); got != iceLocalPrefSignalingNAT {
		t.Fatalf("after trickle en0 = %d, want %d", got, iceLocalPrefSignalingNAT)
	}

	// Resetting remote host IPs (on peer replacement) clears stale matches.
	p.resetRemoteHostIPs()
	if got := p.localPreference(netip.MustParseAddr("10.1.0.99")); got != iceLocalPrefOtherLAN {
		t.Fatalf("after reset en1 = %d, want %d", got, iceLocalPrefOtherLAN)
	}
}

func TestPrioritizeSameSubnetDirectSignalingAndRoutedFallback(t *testing.T) {
	ifaces, addrs := eloTestInterfaces(t)

	t.Run("SameSubnetDirect", func(t *testing.T) {
		// Meizu 21 Pro on en0 subnet (192.168.50.50/23 <-> 192.168.51.21).
		p := newCandidatePrioritizerFromInterfaces(
			netip.MustParseAddr("192.168.50.50"),
			netip.MustParseAddr("192.168.51.21"),
			ifaces,
			addrs,
		)
		p.observeRemoteCandidateInit(webrtc.ICECandidateInit{
			Candidate: "candidate:1 1 UDP 2130706431 192.168.51.21 42424 typ host",
		})
		if got := p.localPreference(netip.MustParseAddr("192.168.50.50")); got != iceLocalPrefSameSubnetLAN {
			t.Fatalf("en0 = %d, want %d", got, iceLocalPrefSameSubnetLAN)
		}
		if got := p.localPreference(netip.MustParseAddr("10.1.0.99")); got != iceLocalPrefOtherLAN {
			t.Fatalf("en1 = %d, want %d", got, iceLocalPrefOtherLAN)
		}
		if got := p.remoteLocalPreference(netip.MustParseAddr("192.168.51.21")); got != iceLocalPrefSameSubnetLAN {
			t.Fatalf("remote 192.168.51.21 = %d, want %d", got, iceLocalPrefSameSubnetLAN)
		}
	})

	t.Run("CrossSubnetNoSharedL2AndTailscaleFallback", func(t *testing.T) {
		p := newCandidatePrioritizerFromInterfaces(
			netip.MustParseAddr("192.168.50.50"),
			netip.MustParseAddr("192.168.53.107"),
			ifaces,
			addrs,
		)
		p.observeRemoteCandidates([]webrtc.ICECandidateInit{
			{Candidate: "candidate:1 1 UDP 2130706431 172.20.10.5 40001 typ host"},
			{Candidate: "candidate:2 1 UDP 2130706431 100.64.0.99 40002 typ host"},
		})
		en0 := p.localPreference(netip.MustParseAddr("192.168.50.50"))
		en1 := p.localPreference(netip.MustParseAddr("10.1.0.99"))
		vlan1 := p.localPreference(netip.MustParseAddr("192.168.53.106"))
		utun := p.localPreference(netip.MustParseAddr("100.64.0.251"))
		if !(en0 == iceLocalPrefSignalingNAT && en0 > en1 && en1 > vlan1 && vlan1 > utun) {
			t.Fatalf("unexpected routed ordering: en0=%d en1=%d vlan1=%d utun=%d", en0, en1, vlan1, utun)
		}
		if got := p.remoteLocalPreference(netip.MustParseAddr("172.20.10.5")); got != iceLocalPrefOtherLAN {
			t.Fatalf("remote routed private IP = %d, want %d", got, iceLocalPrefOtherLAN)
		}
		if got := p.remoteLocalPreference(netip.MustParseAddr("100.64.0.99")); got != iceLocalPrefOverlay {
			t.Fatalf("remote Tailscale IP = %d, want %d", got, iceLocalPrefOverlay)
		}
	})

	t.Run("MultipleRemoteCandidates", func(t *testing.T) {
		p := newCandidatePrioritizerFromInterfaces(
			netip.MustParseAddr("192.168.50.50"),
			netip.MustParseAddr("192.168.53.107"),
			ifaces,
			addrs,
		)
		same := p.remoteLocalPreference(netip.MustParseAddr("10.1.0.209"))
		other := p.remoteLocalPreference(netip.MustParseAddr("192.168.99.5"))
		virt := p.remoteLocalPreference(netip.MustParseAddr("192.168.53.107"))
		overlay := p.remoteLocalPreference(netip.MustParseAddr("100.64.0.88"))
		if !(same == iceLocalPrefSameSubnetLAN && other == iceLocalPrefOtherLAN && virt == iceLocalPrefVirtual && overlay == iceLocalPrefOverlay) {
			t.Fatalf("unexpected multi-remote tiers: same=%d other=%d virt=%d overlay=%d", same, other, virt, overlay)
		}
	})
}

func TestPrioritizerConcurrentObserveAndScore(t *testing.T) {
	ifaces, addrs := eloTestInterfaces(t)
	p := newCandidatePrioritizerFromInterfaces(
		netip.MustParseAddr("192.168.50.50"),
		netip.MustParseAddr("192.168.53.107"),
		ifaces,
		addrs,
	)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				p.observeRemoteCandidateInit(webrtc.ICECandidateInit{
					Candidate: "candidate:1 1 UDP 2130706431 10.1.0.209 41718 typ host",
				})
				if j%50 == 0 {
					p.resetRemoteHostIPs()
				}
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				_ = p.localPreference(netip.MustParseAddr("10.1.0.99"))
				_ = p.localPreference(netip.MustParseAddr("192.168.50.50"))
				_ = p.remoteLocalPreference(netip.MustParseAddr("10.1.0.209"))
			}
		}()
	}
	wg.Wait()
}

func TestShouldDeferLocalCandidateEloDualNIC(t *testing.T) {
	ifaces, addrs := eloTestInterfaces(t)
	candEN0 := "candidate:1 1 UDP 2130706431 192.168.50.50 64200 typ host"
	candEN1 := "candidate:2 1 UDP 2130706431 10.1.0.99 50505 typ host"
	candVLAN := "candidate:3 1 UDP 2130706431 192.168.52.75 60000 typ host"
	candUTUN := "candidate:4 1 UDP 2130706431 100.64.0.251 60001 typ host"

	t.Run("DirectSameSubnetSignalingDefersOtherNICs", func(t *testing.T) {
		// Signaling connected over 10.1.0.99 <-> 10.1.0.209 before remote candidates arrive.
		p := newCandidatePrioritizerFromInterfaces(
			netip.MustParseAddr("10.1.0.99"),
			netip.MustParseAddr("10.1.0.209"),
			ifaces,
			addrs,
		)
		if p.shouldDeferLocalCandidate(candEN1) {
			t.Fatal("same-subnet en1 (10.1.0.99) must NOT be deferred")
		}
		if !p.shouldDeferLocalCandidate(candEN0) {
			t.Fatal("cross-subnet en0 (192.168.50.50) MUST be deferred when same-subnet en1 exists")
		}
		if !p.shouldDeferLocalCandidate(candVLAN) {
			t.Fatal("vlan0 MUST be deferred when same-subnet en1 exists")
		}
		if !p.shouldDeferLocalCandidate(candUTUN) {
			t.Fatal("utun4 MUST be deferred when same-subnet en1 exists")
		}
	})

	t.Run("NATSignalingWithSameSubnetOfferCandidateDefersEN0", func(t *testing.T) {
		p := newCandidatePrioritizerFromInterfaces(
			netip.MustParseAddr("192.168.50.50"),
			netip.MustParseAddr("192.168.53.107"),
			ifaces,
			addrs,
		)
		// Before observing remote 10.1.0.209, nothing is deferred.
		if p.shouldDeferLocalCandidate(candEN0) || p.shouldDeferLocalCandidate(candEN1) {
			t.Fatal("before remote match, no candidate should be deferred")
		}
		p.observeRemoteCandidateInit(webrtc.ICECandidateInit{
			Candidate: "candidate:1 1 UDP 2130706431 10.1.0.209 39835 typ host",
		})
		if p.shouldDeferLocalCandidate(candEN1) {
			t.Fatal("en1 (10.1.0.99) must NOT be deferred once remote 10.1.0.209 is observed")
		}
		if !p.shouldDeferLocalCandidate(candEN0) {
			t.Fatal("en0 (192.168.50.50) MUST be deferred once remote 10.1.0.209 is observed")
		}
		p.resetRemoteHostIPs()
		if p.shouldDeferLocalCandidate(candEN0) {
			t.Fatal("after resetRemoteHostIPs with NAT signaling, en0 must NOT be deferred")
		}
	})

	t.Run("NoSameSubnetMatchNeverDefersFallback", func(t *testing.T) {
		p := newCandidatePrioritizerFromInterfaces(
			netip.MustParseAddr("192.168.50.50"),
			netip.MustParseAddr("192.168.53.107"),
			ifaces,
			addrs,
		)
		p.observeRemoteCandidates([]webrtc.ICECandidateInit{
			{Candidate: "candidate:1 1 UDP 2130706431 172.20.10.5 40001 typ host"},
			{Candidate: "candidate:2 1 UDP 2130706431 100.64.0.88 40002 typ host"},
		})
		for _, c := range []string{candEN0, candEN1, candVLAN, candUTUN} {
			if p.shouldDeferLocalCandidate(c) {
				t.Fatalf("candidate %q must NOT be deferred when no same-subnet NIC exists", c)
			}
		}
	})
}
