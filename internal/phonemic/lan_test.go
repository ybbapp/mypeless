package phonemic

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestLocalHostInfo(t *testing.T) {
	hostname := func() (string, error) { return " \telm.local\n", nil }
	interfaces := func() ([]net.Interface, error) {
		return []net.Interface{
			{Name: "wifi", Flags: net.FlagUp},
			{Name: "ethernet", Flags: net.FlagUp},
			{Name: "inactive"},
			{Name: "loopback", Flags: net.FlagUp | net.FlagLoopback},
			{Name: "unavailable", Flags: net.FlagUp},
		}, nil
	}
	addrs := func(iface *net.Interface) ([]net.Addr, error) {
		var addresses []string
		switch iface.Name {
		case "wifi":
			addresses = []string{"192.168.1.10/24", "10.1.2.3/8", "8.8.8.8/24", "127.0.0.2/8", "fd00::1/64"}
		case "ethernet":
			addresses = []string{"172.31.0.2/24", "192.168.1.10/24", "169.254.1.2/16", "100.64.0.1/24"}
		case "unavailable":
			return nil, errors.New("no addresses")
		default:
			t.Fatalf("queried addresses on excluded interface %s", iface.Name)
		}
		result := make([]net.Addr, 0, len(addresses))
		for _, address := range addresses {
			ip, network, err := net.ParseCIDR(address)
			if err != nil {
				t.Fatal(err)
			}
			result = append(result, &net.IPNet{IP: ip, Mask: network.Mask})
		}
		return result, nil
	}
	name, ips := readHostInfo(hostname, interfaces, addrs)
	// Preferred Tier 0 private IPv4s sorted by interface name ("ethernet" < "wifi") then IP;
	// APIPA (169.254.1.2) and CGNAT (100.64.0.1) are excluded when real private NICs exist.
	want := []string{"172.31.0.2", "192.168.1.10", "10.1.2.3"}
	if name != "elm.local" || !slices.Equal(ips, want) {
		t.Fatalf("host info = %q %v, want elm.local %v", name, ips, want)
	}
}

func TestVirtualInterfaceAndIPFiltering(t *testing.T) {
	virtualNames := []string{
		"bridge100", "bridge105", "utun4", "utun11", "awdl0", "llw0", "anpi0", "ap1",
		"feth123", "vmenet0", "vmnet8", "vlan0", "vlan1", "gif0", "stf0", "lo0", "lo", "pktap0", "iptap0", "xhc20",
		"docker0", "br-a1b2c3d4", "veth1234", "virbr0", "cni0", "flannel.1", "kube-ipvs0",
		"podman0", "tailscale0", "wg0", "tun0", "tap0", "zt0",
		"vEthernet (WSL)", "vEthernet (Default Switch)", "VMware Network Adapter VMnet8",
		"VirtualBox Host-Only Ethernet Adapter", "Clash Meta TUN", "sing-box tun",
		"Tailscale", "ZeroTier One", "Wintun Userspace Tunnel", "WireGuard Tunnel",
		"TAP-Windows Adapter V9", "Npcap Loopback Adapter", "Teredo Tunneling Pseudo-Interface",
		"Microsoft ISATAP Adapter", "Loopback Pseudo-Interface 1",
	}
	for _, name := range virtualNames {
		if !isVirtualInterfaceName(name) {
			t.Errorf("expected virtual interface %q to be filtered", name)
		}
	}

	realNames := []string{
		"en0", "en1", "en11", "eth0", "wlan0",
		"Wi-Fi", "Ethernet", "Local Area Connection", "Apple USB Ethernet",
	}
	for _, name := range realNames {
		if isVirtualInterfaceName(name) {
			t.Errorf("expected physical interface %q not to be marked virtual", name)
		}
	}

	// Simulate real macOS host with dual NICs on same /23 subnet (en0/en1), separate physical subnet (en2),
	// virtual VLANs (vlan0/vlan1), OrbStack bridges, Clash Fake-IP, Tailscale CGNAT, and APIPA.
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

	hostname := func() (string, error) { return "elo", nil }
	ifaces := func() ([]net.Interface, error) {
		return []net.Interface{
			{Name: "vlan0", Flags: net.FlagUp},
			{Name: "vlan1", Flags: net.FlagUp},
			{Name: "en1", Flags: net.FlagUp},
			{Name: "en0", Flags: net.FlagUp},
			{Name: "en2", Flags: net.FlagUp},
			{Name: "en11", Flags: net.FlagUp},
			{Name: "bridge100", Flags: net.FlagUp},
			{Name: "bridge101", Flags: net.FlagUp},
			{Name: "bridge102", Flags: net.FlagUp},
			{Name: "utun11", Flags: net.FlagUp | net.FlagPointToPoint},
			{Name: "utun4", Flags: net.FlagUp | net.FlagPointToPoint},
			{Name: "awdl0", Flags: net.FlagUp},
		}, nil
	}
	addrs := func(iface *net.Interface) ([]net.Addr, error) {
		switch iface.Name {
		case "en0":
			return makeAddrs("192.168.50.50/23", "192.168.50.50/23", "fe80::1/64"), nil
		case "en1":
			return makeAddrs("192.168.50.81/23"), nil
		case "en2":
			return makeAddrs("10.20.30.4/24"), nil
		case "vlan0":
			return makeAddrs("192.168.52.253/24"), nil
		case "vlan1":
			return makeAddrs("192.168.53.105/24"), nil
		case "en11":
			return makeAddrs("169.254.60.8/16"), nil
		case "bridge100":
			return makeAddrs("192.168.139.3/24"), nil
		case "bridge101":
			return makeAddrs("192.168.215.0/24"), nil
		case "bridge102":
			return makeAddrs("172.23.0.0/16"), nil
		case "utun11":
			return makeAddrs("198.18.0.1/16"), nil
		case "utun4":
			return makeAddrs("100.64.0.251/10"), nil
		case "awdl0":
			return makeAddrs("192.168.99.1/24"), nil
		default:
			return nil, nil
		}
	}
	// Without default-route override: each unique subnet's primary IP comes first (en0, en2),
	// followed by same-subnet backup IPs (en1). Exact duplicates and vlan0/vlan1 are excluded.
	name, ips := readHostInfo(hostname, ifaces, addrs)
	want := []string{"192.168.50.50", "10.20.30.4", "192.168.50.81"}
	if name != "elo" || !slices.Equal(ips, want) {
		t.Fatalf("elo host info = %q %v, want elo %v", name, ips, want)
	}

	// With default-route pointing to en1 (192.168.50.81): en1 leads, distinct subnet en2 follows,
	// and same-subnet secondary en0 is retained as a backup at the end.
	primaryIP := netip.MustParseAddr("192.168.50.81")
	name, ips = readHostInfoWithPrimary(hostname, ifaces, addrs, primaryIP)
	wantPrimary := []string{"192.168.50.81", "10.20.30.4", "192.168.50.50"}
	if name != "elo" || !slices.Equal(ips, wantPrimary) {
		t.Fatalf("elo host info (primary en1) = %q %v, want elo %v", name, ips, wantPrimary)
	}

	// Dual NICs on the same /23 subnet only (plus vlan0/vlan1): primary IP first, backup IP second.
	dualIfaces := func() ([]net.Interface, error) {
		return []net.Interface{
			{Name: "vlan0", Flags: net.FlagUp},
			{Name: "vlan1", Flags: net.FlagUp},
			{Name: "en1", Flags: net.FlagUp},
			{Name: "en0", Flags: net.FlagUp},
		}, nil
	}
	_, dualIPs := readHostInfo(hostname, dualIfaces, addrs)
	wantDual := []string{"192.168.50.50", "192.168.50.81"}
	if !slices.Equal(dualIPs, wantDual) {
		t.Fatalf("dual NIC host info = %v, want %v", dualIPs, wantDual)
	}
	_, dualPrimaryIPs := readHostInfoWithPrimary(hostname, dualIfaces, addrs, primaryIP)
	wantDualPrimary := []string{"192.168.50.81", "192.168.50.50"}
	if !slices.Equal(dualPrimaryIPs, wantDualPrimary) {
		t.Fatalf("dual NIC host info (primary en1) = %v, want %v", dualPrimaryIPs, wantDualPrimary)
	}

	// Tier 1 fallback: only virtual/bridge/vlan private IPv4 + Fake-IP + APIPA + network-zero.
	tier1Ifaces := func() ([]net.Interface, error) {
		return []net.Interface{
			{Name: "bridge100", Flags: net.FlagUp},
			{Name: "bridge101", Flags: net.FlagUp},
			{Name: "utun11", Flags: net.FlagUp | net.FlagPointToPoint},
			{Name: "utun4", Flags: net.FlagUp | net.FlagPointToPoint},
			{Name: "en11", Flags: net.FlagUp},
		}, nil
	}
	_, tier1IPs := readHostInfo(hostname, tier1Ifaces, addrs)
	if !slices.Equal(tier1IPs, []string{"192.168.139.3"}) {
		t.Fatalf("tier 1 fallback = %v, want [192.168.139.3]", tier1IPs)
	}

	// Tier 2 fallback: only APIPA + Fake-IP + CGNAT -> falls back to APIPA, still excludes Fake-IP & CGNAT.
	tier2Ifaces := func() ([]net.Interface, error) {
		return []net.Interface{
			{Name: "utun11", Flags: net.FlagUp | net.FlagPointToPoint},
			{Name: "utun4", Flags: net.FlagUp | net.FlagPointToPoint},
			{Name: "en11", Flags: net.FlagUp},
		}, nil
	}
	_, tier2IPs := readHostInfo(hostname, tier2Ifaces, addrs)
	if !slices.Equal(tier2IPs, []string{"169.254.60.8"}) {
		t.Fatalf("tier 2 fallback = %v, want [169.254.60.8]", tier2IPs)
	}
}

func TestLANInterfaceFilter(t *testing.T) {
	// Normal host with physical + virtual + loopback: allows loopback and physical, blocks virtual.
	filter := lanInterfaceFilter([]net.Interface{
		{Name: "lo0", Flags: net.FlagUp | net.FlagLoopback},
		{Name: "en0", Flags: net.FlagUp},
		{Name: "bridge100", Flags: net.FlagUp},
		{Name: "vlan0", Flags: net.FlagUp},
		{Name: "utun11", Flags: net.FlagUp | net.FlagPointToPoint},
	})
	if !filter("lo0") || !filter("lo") || !filter("en0") || !filter("en1") {
		t.Fatal("filter must allow loopback and physical interfaces")
	}
	if filter("bridge100") || filter("utun11") || filter("awdl0") || filter("docker0") || filter("vlan0") || filter("vlan1") {
		t.Fatal("filter must exclude virtual interfaces (including vlan) when physical NIC exists")
	}

	// Container/VM with zero physical NICs: falls back to allowing interfaces instead of blocking ICE.
	fallback := lanInterfaceFilter([]net.Interface{
		{Name: "lo", Flags: net.FlagUp | net.FlagLoopback},
		{Name: "docker0", Flags: net.FlagUp},
		{Name: "utun0", Flags: net.FlagUp | net.FlagPointToPoint},
	})
	if !fallback("lo") || !fallback("docker0") || !fallback("utun0") {
		t.Fatal("fallback filter must not block interfaces when no physical NIC is present")
	}

	// Tailscale/overlay interfaces carrying 100.64.0.0/10 are allowed; proxy Fake-IP utun5 stays blocked.
	makeAddr := func(cidr string) []net.Addr {
		ip, network, err := net.ParseCIDR(cidr)
		if err != nil {
			t.Fatal(err)
		}
		return []net.Addr{&net.IPNet{IP: ip, Mask: network.Mask}}
	}
	overlayFilter := lanInterfaceFilterWithAddrs([]net.Interface{
		{Name: "lo0", Flags: net.FlagUp | net.FlagLoopback},
		{Name: "en0", Flags: net.FlagUp},
		{Name: "utun4", Flags: net.FlagUp | net.FlagPointToPoint},
		{Name: "tailscale0", Flags: net.FlagUp | net.FlagPointToPoint},
		{Name: "utun5", Flags: net.FlagUp | net.FlagPointToPoint},
		{Name: "bridge100", Flags: net.FlagUp},
	}, func(iface *net.Interface) ([]net.Addr, error) {
		switch iface.Name {
		case "en0":
			return makeAddr("192.168.50.50/23"), nil
		case "utun4":
			return makeAddr("100.64.0.251/32"), nil
		case "tailscale0":
			return makeAddr("100.64.0.10/32"), nil
		case "utun5":
			return makeAddr("198.18.0.1/30"), nil
		default:
			return nil, nil
		}
	})
	if !overlayFilter("en0") || !overlayFilter("utun4") || !overlayFilter("tailscale0") {
		t.Fatal("filter must allow physical NIC and Tailscale CGNAT overlay interfaces")
	}
	if overlayFilter("utun5") || overlayFilter("bridge100") || overlayFilter("awdl0") {
		t.Fatal("filter must still block fake-IP utun5 and non-overlay virtual interfaces")
	}
}

func TestLANCandidates(t *testing.T) {
	for _, address := range []string{"10.1.2.3", "172.16.0.1", "172.31.0.1", "192.168.0.1", "169.254.1.2", "127.0.0.1", "::1", "fc00::1", "fd00::1", "::ffff:10.1.2.3", "100.64.0.1", "100.64.0.251", "phone-01.local"} {
		if _, ok := candidateAddress(candidateLine(address, "host")); !ok {
			t.Errorf("rejected LAN candidate %s", address)
		}
	}
	for _, address := range []string{"172.15.0.1", "172.32.0.1", "8.8.8.8", "198.18.0.1", "198.19.255.254", "fe80::1", "2606:4700::1", "::ffff:8.8.8.8", "phone.example", "phone.local.example", "224.0.0.1", "0.0.0.0"} {
		if _, ok := candidateAddress(candidateLine(address, "host")); ok {
			t.Errorf("accepted non-LAN candidate %s", address)
		}
	}
	for _, tcpCand := range []string{
		"1 1 TCP 1518280447 192.168.1.2 9 typ host tcptype active",
		"1 1 TCP 1518280447 100.64.0.251 54321 typ host tcptype passive",
		"1 1 TCP 1518280447 100.64.0.251 54322 typ prflx raddr 100.64.0.1 rport 5000 tcptype passive",
	} {
		if _, isTCP, ok := candidateInfo(tcpCand); !ok || !isTCP {
			t.Errorf("rejected valid TCP candidate %q (ok=%v isTCP=%v)", tcpCand, ok, isTCP)
		}
	}
	for _, badTCP := range []string{
		"1 1 TCP 1518280447 8.8.8.8 9 typ host tcptype active",
		"1 1 TCP 1518280447 198.18.0.1 54321 typ host tcptype passive",
	} {
		if _, _, ok := candidateInfo(badTCP); ok {
			t.Errorf("accepted invalid TCP candidate %q", badTCP)
		}
	}
	for _, kind := range []string{"relay", "srflx"} {
		if _, ok := candidateAddress(candidateLine("192.168.1.2", kind) + " raddr 10.0.0.1 rport 5001"); ok {
			t.Errorf("accepted %s candidate", kind)
		}
	}
	prflx := &webrtc.ICECandidate{Address: "192.168.1.2", Typ: webrtc.ICECandidateTypePrflx, Protocol: webrtc.ICEProtocolUDP}
	if !selectedLAN(prflx) {
		t.Fatal("private peer-reflexive pair is LAN")
	}
	prflx.Address = "100.64.0.251"
	prflx.Protocol = webrtc.ICEProtocolTCP
	if !selectedLAN(prflx) {
		t.Fatal("Tailscale CGNAT TCP peer-reflexive pair should be accepted")
	}
	prflx.Address = "8.8.8.8"
	if selectedLAN(prflx) {
		t.Fatal("accepted public peer-reflexive pair")
	}
}

func candidateLine(address, kind string) string {
	return fmt.Sprintf("1 1 UDP 2122260223 %s 5000 typ %s", address, kind)
}

func TestSDPAndTrickleUseSameLANPolicy(t *testing.T) {
	phone := newSender(t)
	offer, err := phone.pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	allowed := candidateLine("192.168.1.2", "host")
	public := candidateLine("8.8.8.8", "host")
	mediaStart := strings.Index(offer.SDP, "m=application")
	if mediaStart < 0 {
		t.Fatal("missing data channel SDP")
	}
	raw := offer.SDP[:mediaStart] + "a=candidate:" + public + "\r\n" + offer.SDP[mediaStart:] +
		"a=candidate:" + public + "\r\na=candidate:" + allowed + "\r\na=end-of-candidates\r\n"
	clean, candidates, err := filterOffer(raw)
	if err != nil || strings.Contains(clean, "a=candidate:") || strings.Contains(clean, "end-of-candidates") ||
		len(candidates) != 1 || candidates[0].Candidate != "candidate:"+allowed {
		t.Fatalf("incorrect SDP candidate filtering (%d candidates, %v)", len(candidates), err)
	}
	p := &peer{pc: phone.pc}
	p.addCandidate(webrtc.ICECandidateInit{Candidate: "candidate:" + public})
	p.addCandidate(webrtc.ICECandidateInit{Candidate: "candidate:" + allowed})
	if len(p.pending) != 1 || p.pending[0] != candidates[0] {
		t.Fatal("trickle and SDP accepted different candidates")
	}
}

func TestFilterOfferAllowsTCPAndCGNAT(t *testing.T) {
	phone := newSender(t)
	offer, err := phone.pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	udpLAN := candidateLine("192.168.50.101", "host")
	tcpPassiveTS := "2 1 TCP 1518280447 100.64.0.251 54321 typ host tcptype passive"
	tcpActiveLAN := "3 1 TCP 1518280447 192.168.50.101 9 typ host tcptype active"
	fakeIP := candidateLine("198.18.0.1", "host")
	publicIP := candidateLine("8.8.8.8", "host")
	raw := offer.SDP +
		"a=candidate:" + udpLAN + "\r\n" +
		"a=candidate:" + tcpPassiveTS + "\r\n" +
		"a=candidate:" + tcpActiveLAN + "\r\n" +
		"a=candidate:" + fakeIP + "\r\n" +
		"a=candidate:" + publicIP + "\r\n"
	clean, candidates, stats, err := filterOfferStats(raw)
	if err != nil {
		t.Fatalf("filterOfferStats failed: %v", err)
	}
	if strings.Contains(clean, "a=candidate:") {
		t.Fatal("filtered SDP should strip raw candidate lines")
	}
	if len(candidates) != 3 || stats.udp != 1 || stats.tcp != 2 || stats.filtered != 2 {
		t.Fatalf("unexpected filter stats: candidates=%d stats=%+v", len(candidates), stats)
	}
}

func TestICETCPLoopbackDataChannel(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	mux := webrtc.NewICETCPMux(nil, ln, 8)
	t.Cleanup(func() {
		_ = mux.Close()
		_ = ln.Close()
	})

	var hostSettings webrtc.SettingEngine
	hostSettings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeTCP4})
	hostSettings.SetIncludeLoopbackCandidate(true)
	hostSettings.SetICETCPMux(mux)
	hostSettings.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	hostSettings.SetRemoteIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	hostPC, err := webrtc.NewAPI(webrtc.WithSettingEngine(hostSettings)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hostPC.Close() })

	var clientSettings webrtc.SettingEngine
	clientSettings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeTCP4})
	clientSettings.SetIncludeLoopbackCandidate(true)
	clientSettings.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	clientSettings.SetRemoteIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	clientPC, err := webrtc.NewAPI(webrtc.WithSettingEngine(clientSettings)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = clientPC.Close() })

	received := make(chan string, 1)
	hostPC.OnDataChannel(func(dc *webrtc.DataChannel) {
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			received <- string(msg.Data)
		})
	})

	dc, err := clientPC.CreateDataChannel("control", nil)
	if err != nil {
		t.Fatal(err)
	}
	opened := make(chan struct{}, 1)
	dc.OnOpen(func() {
		_ = dc.SendText("ice-tcp-ok")
		select {
		case opened <- struct{}{}:
		default:
		}
	})

	clientGather := webrtc.GatheringCompletePromise(clientPC)
	offer, err := clientPC.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := clientPC.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-clientGather

	cleanSDP, embedded, stats, err := filterOfferStats(clientPC.LocalDescription().SDP)
	if err != nil {
		t.Fatalf("filterOfferStats failed: %v", err)
	}
	if stats.udp != 0 {
		t.Fatalf("expected 0 UDP candidates in TCP-only test, got %+v", stats)
	}

	if err := hostPC.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: cleanSDP}); err != nil {
		t.Fatal(err)
	}
	for _, cand := range embedded {
		_ = hostPC.AddICECandidate(cand)
	}
	hostGather := webrtc.GatheringCompletePromise(hostPC)
	answer, err := hostPC.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := hostPC.SetLocalDescription(answer); err != nil {
		t.Fatal(err)
	}
	<-hostGather

	if err := clientPC.SetRemoteDescription(*hostPC.LocalDescription()); err != nil {
		t.Fatal(err)
	}

	select {
	case <-opened:
	case <-time.After(10 * time.Second):
		t.Fatalf("ICE-TCP DataChannel did not open (host=%s client=%s)", hostPC.ConnectionState(), clientPC.ConnectionState())
	}
	select {
	case msg := <-received:
		if msg != "ice-tcp-ok" {
			t.Fatalf("unexpected message %q", msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not receive message over ICE-TCP DataChannel")
	}
	pair, err := hostPC.SCTP().Transport().ICETransport().GetSelectedCandidatePair()
	if err != nil || pair == nil || pair.Local == nil || pair.Remote == nil {
		t.Fatalf("missing selected candidate pair: pair=%v err=%v", pair, err)
	}
	if pair.Local.Protocol != webrtc.ICEProtocolTCP || pair.Remote.Protocol != webrtc.ICEProtocolTCP {
		t.Fatalf("expected TCP selected candidate pair, got local=%s remote=%s", pair.Local.Protocol, pair.Remote.Protocol)
	}
}

func TestGatheringUsesNoSTUNOrTURNServer(t *testing.T) {
	phone := newSender(t)
	if len(phone.pc.GetConfiguration().ICEServers) != 0 {
		t.Fatal("ICE gathering is configured to dial a server")
	}
	offer, err := phone.pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	done := webrtc.GatheringCompletePromise(phone.pc)
	if err := phone.pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ICE gathering did not complete")
	}
	if len(phone.candidates) == 0 {
		t.Fatal("no host candidates gathered")
	}
	for len(phone.candidates) > 0 {
		raw := (<-phone.candidates).Candidate
		address, ok := candidateAddress(raw)
		if !ok || !lanAddress(address) || !strings.Contains(raw, " typ host") {
			t.Errorf("non-LAN host ICE candidate gathered: %q", raw)
		}
	}
}

const testUUID = "12345678-1234-abcd-abcd-123456789abc"

func testMachineID() (string, error) { return " " + testUUID + "\n", nil }

type testSecretStore map[string][]byte

func (store testSecretStore) Get(_ context.Context, key string) ([]byte, error) {
	if value, ok := store[key]; ok {
		return slices.Clone(value), nil
	}
	return nil, domain.ErrNotFound
}

func (store testSecretStore) Set(_ context.Context, key string, value []byte) error {
	store[key] = slices.Clone(value)
	return nil
}

func (store testSecretStore) Delete(_ context.Context, key string) error {
	delete(store, key)
	return nil
}

func TestMachineToken(t *testing.T) {
	derive := func(store testSecretStore, machineID func() (string, error)) string {
		t.Helper()
		svc := NewService(WithMachineID(machineID), WithSecretStore(store))
		t.Cleanup(svc.Close)
		token, err := svc.machineToken()
		if _, decodeErr := hex.DecodeString(token); err != nil || decodeErr != nil || len(token) != 32 ||
			token != strings.ToLower(token) || strings.Contains(token, strings.ReplaceAll(testUUID, "-", "")) {
			t.Fatal("invalid derived machine token")
		}
		return token
	}
	store := testSecretStore{}
	token := derive(store, testMachineID)
	if secret, err := hex.DecodeString(string(store[machineSecretKey])); err != nil || len(secret) != 32 {
		t.Fatal("first use did not save a 256-bit secret")
	}
	if derive(store, func() (string, error) { return strings.ToUpper(testUUID), nil }) != token {
		t.Fatal("same normalized UUID and persisted secret should restore the token")
	}
	if derive(testSecretStore{}, testMachineID) == token {
		t.Fatal("changing the secret should change the token")
	}
	if derive(store, func() (string, error) { return "22345678-1234-ABCD-ABCD-123456789ABC", nil }) == token {
		t.Fatal("changing the UUID should change the token")
	}
}

func TestRotateReplacesRoom(t *testing.T) {
	store := testSecretStore{}
	fixture := newLoopbackWithKeepalive(t, 25*time.Second, WithSecretStore(store))
	oldRoom, oldState := fixture.svc.room, fixture.svc.Snapshot()
	oldSecret := string(store[machineSecretKey])
	if err := fixture.svc.Rotate(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-oldRoom.done:
	default:
		t.Fatal("rotation returned before the old receiver shut down")
	}
	conn := receive(t, fixture.ctx, fixture.sockets).conn
	t.Cleanup(func() { _ = conn.CloseNow() })
	state := waitState(t, fixture.ctx, fixture.svc, func(state domain.PhoneMicState) bool { return state.Waiting })
	if state.Invite == oldState.Invite || state.DeviceID == oldState.DeviceID || string(store[machineSecretKey]) == oldSecret {
		t.Fatal("rotation did not replace the secret and invite")
	}
	restarted := NewService(WithMachineID(testMachineID), WithSecretStore(store))
	t.Cleanup(restarted.Close)
	if token, err := restarted.machineToken(); err != nil || token != state.DeviceID {
		t.Fatal("a fresh service did not restore the rotated token")
	}
}

func TestIdleHostInfo(t *testing.T) {
	hostName, ips := "initial.local", []string{"192.168.1.10"}
	svc := NewService(func(svc *Service) {
		svc.hostInfo = func() (string, []string) { return hostName, ips }
	})
	t.Cleanup(svc.Close)
	check := func() {
		t.Helper()
		state := svc.Snapshot()
		if state.HostName != hostName || !slices.Equal(state.LocalIPs, ips) ||
			state.DeviceID != "" || state.Invite != "" || len(state.QR) != 0 {
			t.Fatal("idle state should retain only the current host information")
		}
	}
	check()
	hostName, ips = "updated.local", []string{"10.0.0.2"}
	svc.Disconnect()
	check()
}

func TestStatelessCodeReopensSameRoom(t *testing.T) {
	fixture := newLoopback(t)
	saved := fixture.svc.Snapshot()
	if len(saved.DeviceID) != 32 || saved.Invite == "" || len(saved.QR) == 0 {
		t.Fatal("missing generated pairing information")
	}
	room := fixture.svc.room
	if err := fixture.svc.Connect(saved.DeviceID); err != nil || fixture.svc.room != room {
		t.Fatal("reusing the current code replaced an active room")
	}
	fixture.svc.Disconnect()
	if state := fixture.svc.Snapshot(); state.DeviceID != "" || state.Invite != "" || len(state.QR) != 0 ||
		state.HostName != saved.HostName || !slices.Equal(state.LocalIPs, saved.LocalIPs) {
		t.Fatal("disconnect did not clear pairing information while retaining host information")
	}
	if err := fixture.svc.Connect(""); err != nil {
		t.Fatal(err)
	}
	conn := receive(t, fixture.ctx, fixture.sockets).conn
	t.Cleanup(func() { _ = conn.CloseNow() })
	if fixture.svc.Snapshot().Invite != saved.Invite {
		t.Fatal("reconnect changed bookmarked invite")
	}
	fixture.svc.Close()
	restarted := NewService(WithBaseURL(fixture.svc.base), WithMachineID(testMachineID))
	t.Cleanup(restarted.Close)
	if err := restarted.Connect(""); err != nil {
		t.Fatal(err)
	}
	conn = receive(t, fixture.ctx, fixture.sockets).conn
	t.Cleanup(func() { _ = conn.CloseNow() })
	if reopened := waitState(t, fixture.ctx, restarted, func(state domain.PhoneMicState) bool { return state.Waiting }); reopened.Invite != saved.Invite {
		t.Fatal("a new service changed the machine-derived invite")
	}
}

func TestRefreshInterfaces(t *testing.T) {
	svc := NewService()
	room := &pairing{}
	svc.room = room
	svc.hostInfo = func() (string, []string) { return "desk", []string{"10.1.2.3", "192.168.1.3"} }
	svc.refreshInterfaces(room)
	if svc.state.HostName != "desk" || len(svc.state.LocalIPs) != 2 {
		t.Fatal(svc.state.LocalIPs)
	}
	svc.hostInfo = func() (string, []string) { return "desk", []string{"10.1.2.4"} }
	svc.refreshInterfaces(room)
	if len(svc.state.LocalIPs) != 1 || svc.state.LocalIPs[0] != "10.1.2.4" {
		t.Fatal(svc.state.LocalIPs)
	}
	svc.room = nil
	svc.Close()
}
