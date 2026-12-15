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
