package phonemic

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/pion/webrtc/v4"
)

func TestDirectLANSignalAuthAndWebRTCHandshake(t *testing.T) {
	service := NewService()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	room := &pairing{ctx: ctx, cancel: cancel, peers: make(map[string]*peer), kicks: make(chan *peer, 4)}
	service.room = room
	service.state.DeviceID = testCode
	service.state.HostName = "desk-lan"
	service.SetHostVersion("0.2.3", 2)

	srv := httptest.NewServer(service.computeHandler(room, nil))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/lan/ws"

	// 1. Unauthorized direct LAN signal is rejected with 401.
	if _, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{Subprotocols: []string{signalProtocol}}); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer token, got err=%v resp=%v", err, resp)
	}

	// 2. Authorized direct LAN signal completes full Ed25519 WebRTC handshake with zero cloud server.
	bearer := fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("mypeless-compute-v1:"+testCode)))
	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{signalProtocol},
		HTTPHeader:   http.Header{"Authorization": []string{bearer}},
	})
	if err != nil {
		t.Fatalf("direct LAN websocket dial failed: %v", err)
	}
	defer ws.CloseNow()

	phone := newSender(t)
	opened := make(chan struct{})
	phone.control.OnOpen(func() { close(opened) })

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	deviceID := hex.EncodeToString(pub[:16])

	// Pre-create offer while server sends "ready".
	offer, err := phone.pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(phone.pc)
	if err := phone.pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}

	var first signalMessage
	if err := wsjson.Read(ctx, ws, &first); err != nil || first.Type != "ready" {
		t.Fatalf("expected ready, got %+v err=%v", first, err)
	}
	if err := wsjson.Write(ctx, ws, signalMessage{Type: "hello"}); err != nil {
		t.Fatal(err)
	}
	var chal signalMessage
	if err := wsjson.Read(ctx, ws, &chal); err != nil || chal.Type != "challenge" || chal.Challenge == "" {
		t.Fatalf("expected challenge, got %+v err=%v", chal, err)
	}
	<-gathered
	sdp := phone.pc.LocalDescription().SDP
	payload := strings.Join([]string{signalProtocol, chal.Challenge, deviceID, "Test iPhone", sdp}, "\n")
	if err := wsjson.Write(ctx, ws, signalMessage{
		Type:       "offer",
		SDP:        sdp,
		DeviceID:   deviceID,
		DeviceName: "Test iPhone",
		PublicKey:  base64.StdEncoding.EncodeToString(pub),
		Signature:  base64.StdEncoding.EncodeToString(ed25519.Sign(priv, []byte(payload))),
	}); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		for {
			var msg signalMessage
			if err := wsjson.Read(ctx, ws, &msg); err != nil {
				done <- err
				return
			}
			switch msg.Type {
			case "answer":
				if err := phone.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: msg.SDP}); err != nil {
					done <- err
					return
				}
			case "candidate":
				if msg.Candidate != nil {
					_ = phone.pc.AddICECandidate(*msg.Candidate)
				}
			}
		}
	}()

	select {
	case <-opened:
	case err := <-done:
		t.Fatalf("signaling ended before DataChannel opened: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for direct LAN WebRTC DataChannel to open")
	}
}

func makeSignedOffer(t *testing.T, challenge, deviceName string) (deviceID string, msg signalMessage, phone *sender) {
	t.Helper()
	phone = newSender(t)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	deviceID = hex.EncodeToString(pub[:16])
	offer, err := phone.pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := phone.pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	sdp := phone.pc.LocalDescription().SDP
	payload := strings.Join([]string{signalProtocol, challenge, deviceID, deviceName, sdp}, "\n")
	msg = signalMessage{
		Type:       "offer",
		SDP:        sdp,
		DeviceID:   deviceID,
		DeviceName: deviceName,
		PublicKey:  base64.StdEncoding.EncodeToString(pub),
		Signature:  base64.StdEncoding.EncodeToString(ed25519.Sign(priv, []byte(payload))),
	}
	return deviceID, msg, phone
}

func dialDirectTestWS(t *testing.T, ctx context.Context, srvURL string) *websocket.Conn {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(srvURL, "http") + "/api/lan/ws"
	bearer := fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("mypeless-compute-v1:"+testCode)))
	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{signalProtocol},
		HTTPHeader:   http.Header{"Authorization": []string{bearer}},
	})
	if err != nil {
		t.Fatalf("direct LAN websocket dial failed: %v", err)
	}
	return ws
}

func waitPeerCount(t *testing.T, s *Service, room *pairing, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		got := len(room.peers)
		s.mu.Unlock()
		if got == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.mu.Lock()
	got := len(room.peers)
	s.mu.Unlock()
	t.Fatalf("room.peers count = %d, want %d", got, want)
}

func newDirectTestRoom(t *testing.T, s *Service) (context.Context, context.CancelFunc, *pairing) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	close(done)
	room := &pairing{ctx: ctx, cancel: cancel, done: done, peers: make(map[string]*peer), kicks: make(chan *peer, 8)}
	s.room = room
	s.state.DeviceID = testCode
	s.state.HostName = "desk-lan"
	return ctx, cancel, room
}

func TestConnectedPeerCleansUpUnconnectedSameDevicePeer(t *testing.T) {
	service := NewService()
	defer service.Close()
	ctx, cancel, room := newDirectTestRoom(t, service)

	// 1. Seed a half-open (connecting, connected=false) cloud peer for device "phone-same".
	candidates := make(chan localCandidate, 32)
	stalePeer, err := service.newPeerWithRoute(room, "cloud-stale", routeCloud, candidates)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	stalePeer.deviceID = "phone-same"
	stalePeer.deviceName = "Test Phone"
	if err := service.access.save(Device{DeviceID: "phone-same", DeviceName: "Test Phone", Status: Approved}); err != nil {
		cancel()
		t.Fatal(err)
	}

	// 2. Establish a real WebRTC peer for the same device via direct LAN signaling.
	srv := httptest.NewServer(service.computeHandler(room, nil))
	defer srv.Close()
	defer cancel()
	ws := dialDirectTestWS(t, ctx, srv.URL)
	defer ws.CloseNow()

	phone := newSender(t)
	opened := make(chan struct{})
	phone.pcm.OnOpen(func() { close(opened) })
	offer, err := phone.pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(phone.pc)
	if err := phone.pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}

	var first signalMessage
	if err := wsjson.Read(ctx, ws, &first); err != nil || first.Type != "ready" {
		t.Fatalf("expected ready, got %+v err=%v", first, err)
	}
	<-gathered
	if err := wsjson.Write(ctx, ws, signalMessage{
		Type:       "offer",
		SDP:        phone.pc.LocalDescription().SDP,
		DeviceID:   "phone-same",
		DeviceName: "Test Phone",
	}); err != nil {
		t.Fatal(err)
	}

	go func() {
		for {
			var msg signalMessage
			if err := wsjson.Read(ctx, ws, &msg); err != nil {
				return
			}
			switch msg.Type {
			case "answer":
				_ = phone.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: msg.SDP})
			case "candidate":
				if msg.Candidate != nil {
					_ = phone.pc.AddICECandidate(*msg.Candidate)
				}
			}
		}
	}()

	select {
	case <-opened:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for new peer pcm16 open")
	}

	// 3. The unconnected stale peer for the same device must be evicted and closed immediately.
	waitPeerCount(t, service, room, 1)
	service.mu.Lock()
	_, stillPresent := room.peers["cloud-stale"]
	service.mu.Unlock()
	if stillPresent {
		t.Fatal("unconnected stale peer for same device was not removed from room.peers")
	}
	select {
	case <-stalePeer.ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("unconnected stale peer context was not canceled")
	}
}

func TestDirectLANSignalDisconnectCleansUpUnconnectedPeer(t *testing.T) {
	service := NewService()
	defer service.Close()
	ctx, cancel, room := newDirectTestRoom(t, service)

	srv := httptest.NewServer(service.computeHandler(room, nil))
	defer srv.Close()
	defer cancel()
	ws := dialDirectTestWS(t, ctx, srv.URL)
	defer ws.CloseNow()

	var first signalMessage
	if err := wsjson.Read(ctx, ws, &first); err != nil || first.Type != "ready" {
		t.Fatalf("expected ready, got %+v err=%v", first, err)
	}
	if err := wsjson.Write(ctx, ws, signalMessage{Type: "hello"}); err != nil {
		t.Fatal(err)
	}
	var chal signalMessage
	if err := wsjson.Read(ctx, ws, &chal); err != nil || chal.Type != "challenge" {
		t.Fatalf("expected challenge, got %+v err=%v", chal, err)
	}

	_, offerMsg, _ := makeSignedOffer(t, chal.Challenge, "Early Disconnect")
	if err := wsjson.Write(ctx, ws, offerMsg); err != nil {
		t.Fatal(err)
	}
	var answer signalMessage
	if err := wsjson.Read(ctx, ws, &answer); err != nil || answer.Type != "answer" {
		t.Fatalf("expected answer, got %+v err=%v", answer, err)
	}
	waitPeerCount(t, service, room, 1)

	service.mu.Lock()
	var created *peer
	for _, p := range room.peers {
		created = p
	}
	service.mu.Unlock()
	if created == nil || created.connected {
		t.Fatalf("expected unconnected peer, got %+v", created)
	}

	// Drop the direct WS before ICE finishes connecting; defer must immediately clean up the peer.
	_ = ws.Close(websocket.StatusNormalClosure, "gone")
	waitPeerCount(t, service, room, 0)
	select {
	case <-created.ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("unconnected peer was not closed when direct WS exited")
	}
}

func TestDirectLANSignalNotifiesOnFailedPeerRefresh(t *testing.T) {
	service := NewService()
	defer service.Close()
	ctx, cancel, room := newDirectTestRoom(t, service)

	srv := httptest.NewServer(service.computeHandler(room, nil))
	defer srv.Close()
	defer cancel()
	ws := dialDirectTestWS(t, ctx, srv.URL)
	defer ws.CloseNow()

	var first signalMessage
	if err := wsjson.Read(ctx, ws, &first); err != nil || first.Type != "ready" {
		t.Fatalf("expected ready, got %+v err=%v", first, err)
	}
	if err := wsjson.Write(ctx, ws, signalMessage{Type: "hello"}); err != nil {
		t.Fatal(err)
	}
	var chal signalMessage
	if err := wsjson.Read(ctx, ws, &chal); err != nil || chal.Type != "challenge" {
		t.Fatalf("expected challenge, got %+v err=%v", chal, err)
	}
	_, offerMsg, _ := makeSignedOffer(t, chal.Challenge, "Fail Test")
	if err := wsjson.Write(ctx, ws, offerMsg); err != nil {
		t.Fatal(err)
	}
	var answer signalMessage
	if err := wsjson.Read(ctx, ws, &answer); err != nil || answer.Type != "answer" {
		t.Fatalf("expected answer, got %+v err=%v", answer, err)
	}
	waitPeerCount(t, service, room, 1)

	service.mu.Lock()
	var created *peer
	for _, p := range room.peers {
		created = p
	}
	service.mu.Unlock()
	// Close the PC so refreshMedia observes Closed state and notifies the direct WS.
	_ = created.pc.Close()
	service.refreshMedia(room, time.Now())

	readCtx, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	for {
		var msg signalMessage
		if err := wsjson.Read(readCtx, ws, &msg); err != nil {
			t.Fatalf("expected left message before WS close, got err=%v", err)
		}
		if msg.Type == "left" {
			return
		}
	}
}

func TestPerPeerKickIsolationAcrossCloudAndDirectLAN(t *testing.T) {
	service := NewService()
	defer service.Close()
	ctx, cancel, room := newDirectTestRoom(t, service)

	// Cloud signaling server sharing the same room.
	cloudUpgrader := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{signalProtocol}})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		_ = service.serveSignals(room, ws, make(chan localCandidate, 32))
	}))
	defer cloudUpgrader.Close()
	// Two direct LAN signaling clients sharing the same room.
	lanSrv := httptest.NewServer(service.computeHandler(room, nil))
	defer lanSrv.Close()
	defer cancel()

	cloudWSURL := "ws" + strings.TrimPrefix(cloudUpgrader.URL, "http")
	cloudWS, _, err := websocket.Dial(ctx, cloudWSURL, &websocket.DialOptions{Subprotocols: []string{signalProtocol}})
	if err != nil {
		t.Fatal(err)
	}
	defer cloudWS.CloseNow()

	lanWS1 := dialDirectTestWS(t, ctx, lanSrv.URL)
	defer lanWS1.CloseNow()
	lanWS2 := dialDirectTestWS(t, ctx, lanSrv.URL)
	defer lanWS2.CloseNow()

	negotiateDirect := func(ws *websocket.Conn, name string) string {
		t.Helper()
		var ready signalMessage
		if err := wsjson.Read(ctx, ws, &ready); err != nil || ready.Type != "ready" {
			t.Fatalf("expected ready for %s, got %+v err=%v", name, ready, err)
		}
		if err := wsjson.Write(ctx, ws, signalMessage{Type: "hello"}); err != nil {
			t.Fatal(err)
		}
		var chal signalMessage
		if err := wsjson.Read(ctx, ws, &chal); err != nil || chal.Type != "challenge" {
			t.Fatalf("expected challenge for %s, got %+v err=%v", name, chal, err)
		}
		devID, offerMsg, _ := makeSignedOffer(t, chal.Challenge, name)
		if err := wsjson.Write(ctx, ws, offerMsg); err != nil {
			t.Fatal(err)
		}
		var answer signalMessage
		if err := wsjson.Read(ctx, ws, &answer); err != nil || answer.Type != "answer" {
			t.Fatalf("expected answer for %s, got %+v err=%v", name, answer, err)
		}
		return devID
	}

	// Register one cloud peer as well.
	if err := wsjson.Write(ctx, cloudWS, signalMessage{ClientID: "cloud-1", Type: "hello"}); err != nil {
		t.Fatal(err)
	}
	var cloudChal signalMessage
	if err := wsjson.Read(ctx, cloudWS, &cloudChal); err != nil || cloudChal.Type != "challenge" {
		t.Fatalf("expected cloud challenge, got %+v err=%v", cloudChal, err)
	}
	cloudDevID, cloudOffer, _ := makeSignedOffer(t, cloudChal.Challenge, "Cloud Phone")
	cloudOffer.ClientID = "cloud-1"
	if err := wsjson.Write(ctx, cloudWS, cloudOffer); err != nil {
		t.Fatal(err)
	}
	var cloudAns signalMessage
	if err := wsjson.Read(ctx, cloudWS, &cloudAns); err != nil || cloudAns.Type != "answer" {
		t.Fatalf("expected cloud answer, got %+v err=%v", cloudAns, err)
	}

	lanDev1 := negotiateDirect(lanWS1, "LAN One")
	lanDev2 := negotiateDirect(lanWS2, "LAN Two")
	waitPeerCount(t, service, room, 3)

	// Drain any queued messages into channels for assertions.
	readLoop := func(ws *websocket.Conn) <-chan signalMessage {
		ch := make(chan signalMessage, 32)
		go func() {
			defer close(ch)
			for {
				var msg signalMessage
				if err := wsjson.Read(ctx, ws, &msg); err != nil {
					return
				}
				ch <- msg
			}
		}()
		return ch
	}
	cloudCh := readLoop(cloudWS)
	lan1Ch := readLoop(lanWS1)
	lan2Ch := readLoop(lanWS2)

	// Kick LAN One only.
	if err := service.KickDevice(lanDev1); err != nil {
		t.Fatalf("KickDevice(%s) failed: %v", lanDev1, err)
	}

	// LAN One must receive access:kicked promptly.
	gotKicked := false
	deadline := time.After(2 * time.Second)
	for !gotKicked {
		select {
		case msg, ok := <-lan1Ch:
			if !ok {
				t.Fatal("LAN One WS closed without receiving access:kicked")
			}
			if msg.Type == "access" && msg.Action == "kicked" {
				gotKicked = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for LAN One to receive access:kicked")
		}
	}

	// Ensure neither cloud nor LAN Two received a kick and both peers remain active.
	wait := time.NewTimer(150 * time.Millisecond)
	defer wait.Stop()
checkOthers:
	for {
		select {
		case msg, ok := <-cloudCh:
			if !ok {
				t.Fatal("cloud WS closed unexpectedly")
			}
			if msg.Type == "access" {
				t.Fatalf("cloud WS unexpectedly received access message: %+v", msg)
			}
		case msg, ok := <-lan2Ch:
			if !ok {
				t.Fatal("LAN Two WS closed unexpectedly")
			}
			if msg.Type == "access" {
				t.Fatalf("LAN Two WS unexpectedly received access message: %+v", msg)
			}
		case <-wait.C:
			break checkOthers
		}
	}

	waitPeerCount(t, service, room, 2)
	service.mu.Lock()
	var remaining []string
	for _, p := range room.peers {
		remaining = append(remaining, p.deviceID)
	}
	service.mu.Unlock()
	hasCloud := false
	hasLan2 := false
	for _, id := range remaining {
		if id == cloudDevID {
			hasCloud = true
		}
		if id == lanDev2 {
			hasLan2 = true
		}
		if id == lanDev1 {
			t.Fatal("kicked LAN One still present in room.peers")
		}
	}
	if !hasCloud || !hasLan2 {
		t.Fatalf("remaining devices = %v, want %s and %s", remaining, cloudDevID, lanDev2)
	}
	// Ensure room.kicks channel was not polluted by the direct LAN kick.
	select {
	case leftover := <-room.kicks:
		t.Fatalf("room.kicks unexpectedly received direct LAN kick: %+v", leftover)
	default:
	}
}

func TestCandidatePairSummaryAndPeerLogFieldsSafe(t *testing.T) {
	if got := candidatePairSummary(nil); got != "" {
		t.Fatalf("candidatePairSummary(nil) = %q, want empty", got)
	}
	pc, err := lanPeerConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	if got := candidatePairSummary(pc); got != "" {
		t.Fatalf("candidatePairSummary(unconnected) = %q, want empty", got)
	}
	p := &peer{clientID: "lan-abc", deviceID: "dev-1", deviceName: "Pocket", route: routeLAN}
	want := `client=lan-abc, device=dev-1, name="Pocket", route=lan`
	if got := p.logFields(); got != want {
		t.Fatalf("logFields() = %q, want %q", got, want)
	}
}
