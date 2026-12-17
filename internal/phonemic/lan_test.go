package phonemic

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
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
	want := []string{"10.1.2.3", "169.254.1.2", "172.31.0.2", "192.168.1.10"}
	if name != "elm.local" || !slices.Equal(ips, want) {
		t.Fatalf("host info = %q %v, want elm.local %v", name, ips, want)
	}
}

func TestLANCandidates(t *testing.T) {
	for _, address := range []string{"10.1.2.3", "172.16.0.1", "172.31.0.1", "192.168.0.1", "169.254.1.2", "127.0.0.1", "::1", "fe80::1", "fc00::1", "fd00::1", "::ffff:10.1.2.3", "phone-01.local"} {
		if _, ok := candidateAddress(candidateLine(address, "host")); !ok {
			t.Errorf("rejected LAN candidate %s", address)
		}
	}
	for _, address := range []string{"172.15.0.1", "172.32.0.1", "8.8.8.8", "2606:4700::1", "::ffff:8.8.8.8", "100.64.0.1", "phone.example", "phone.local.example", "224.0.0.1", "0.0.0.0"} {
		if _, ok := candidateAddress(candidateLine(address, "host")); ok {
			t.Errorf("accepted non-LAN candidate %s", address)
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
