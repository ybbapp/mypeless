package phonemic

import (
	"net"
	"net/netip"
	"strconv"
	"strings"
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
