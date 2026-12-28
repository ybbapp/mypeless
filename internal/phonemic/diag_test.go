package phonemic

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestSpeedtestHTTPDownAuthGuardsAndCaps(t *testing.T) {
	service := NewService()
	room := &pairing{ctx: t.Context()}
	service.room = room
	service.state.DeviceID = testCode
	service.state.HostName = "desk"
	service.access.list = []Device{{DeviceID: "blocked-dev", Status: Blocked}}
	handler := service.computeHandler(room, &testCompute{})
	bearer := fmt.Sprintf("Bearer %x", sha256.Sum256([]byte("mypeless-compute-v1:"+testCode)))

	// 1. Auth & blocked device enforcement.
	for _, tc := range []struct {
		auth, dev string
		want      int
	}{
		{"", "phone", http.StatusUnauthorized},
		{"Bearer wrong", "phone", http.StatusUnauthorized},
		{bearer, "blocked-dev", http.StatusForbidden},
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/compute/speedtest/down?seconds=1", nil)
		req.Header.Set("Authorization", tc.auth)
		req.Header.Set("X-Mypeless-Device-ID", tc.dev)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("auth=%q dev=%q: got %d, want %d (%s)", tc.auth, tc.dev, rec.Code, tc.want, rec.Body.String())
		}
	}

	// 2. Method guard (POST rejected with 405).
	postReq := httptest.NewRequest(http.MethodPost, "/api/compute/speedtest/down?seconds=1", nil)
	postReq.Header.Set("Authorization", bearer)
	postReq.Header.Set("X-Mypeless-Device-ID", "phone")
	postRec := httptest.NewRecorder()
	handler.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST expected 405, got %d", postRec.Code)
	}

	// 3. Active screen share guard returns 409 Conflict.
	service.mu.Lock()
	service.state.ScreenSharing = true
	service.mu.Unlock()
	req409 := httptest.NewRequest(http.MethodGet, "/api/compute/speedtest/down?seconds=1", nil)
	req409.Header.Set("Authorization", bearer)
	req409.Header.Set("X-Mypeless-Device-ID", "phone")
	rec409 := httptest.NewRecorder()
	handler.ServeHTTP(rec409, req409)
	if rec409.Code != http.StatusConflict {
		t.Fatalf("expected 409 while screen sharing, got %d (%s)", rec409.Code, rec409.Body.String())
	}
	var errBody map[string]any
	if err := json.Unmarshal(rec409.Body.Bytes(), &errBody); err != nil || errBody["error"] != "screen_active" {
		t.Fatalf("expected screen_active body, got %s", rec409.Body.String())
	}
	service.mu.Lock()
	service.state.ScreenSharing = false
	service.mu.Unlock()

	// 4. Hard byte ceiling (tested with 256 KiB override so test is fast & deterministic)
	// and duration clamping check.
	if got := normalizeDiagDuration(0); got != diagDefaultDuration {
		t.Fatalf("normalizeDiagDuration(0) = %d, want %d", got, diagDefaultDuration)
	}
	if got := normalizeDiagDuration(99); got != diagMaxDurationSec {
		t.Fatalf("normalizeDiagDuration(99) = %d, want %d", got, diagMaxDurationSec)
	}
	origCap := diagHTTPMaxBytesHook
	diagHTTPMaxBytesHook = 256 << 10
	t.Cleanup(func() { diagHTTPMaxBytesHook = origCap })

	reqOK := httptest.NewRequest(http.MethodGet, "/api/compute/speedtest/down?seconds=99", nil)
	reqOK.Header.Set("Authorization", bearer)
	reqOK.Header.Set("X-Mypeless-Device-ID", "phone")
	recOK := httptest.NewRecorder()
	handler.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d (%s)", recOK.Code, recOK.Body.String())
	}
	if ct := recOK.Header().Get("Content-Type"); ct != "application/octet-stream" {
		t.Fatalf("unexpected Content-Type %q", ct)
	}
	if int64(recOK.Body.Len()) != 256<<10 {
		t.Fatalf("expected hard-capped %d bytes, got %d", 256<<10, recOK.Body.Len())
	}

	// 5. Single-concurrency mutex guard returns 429 Too Many Requests when slot is occupied.
	slot, ok := service.acquireDiagSlot("busy-test", func() {})
	if !ok {
		t.Fatal("failed to acquire diag slot")
	}
	defer service.releaseDiagSlot(slot)
	req429 := httptest.NewRequest(http.MethodGet, "/api/compute/speedtest/down?seconds=1", nil)
	req429.Header.Set("Authorization", bearer)
	req429.Header.Set("X-Mypeless-Device-ID", "phone")
	rec429 := httptest.NewRecorder()
	handler.ServeHTTP(rec429, req429)
	if rec429.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 when concurrent speedtest active, got %d (%s)", rec429.Code, rec429.Body.String())
	}
}

func TestDiagDataChannelLadderAndGuards(t *testing.T) {
	loop := newLoopback(t)
	phone := newSender(t)
	loop.send(t, signalMessage{Type: "ready"})
	loop.negotiate(t, phone)

	// Open unreliable unordered "diag" DataChannel dynamically on connected PC.
	diagDC, err := phone.pc.CreateDataChannel("diag", &webrtc.DataChannelInit{
		Ordered:        new(false),
		MaxRetransmits: new(uint16(0)),
	})
	if err != nil {
		t.Fatal(err)
	}
	opened := make(chan struct{})
	diagDC.OnOpen(func() { close(opened) })
	var (
		mu          sync.Mutex
		probes      int
		stepSeen    = map[byte]int{}
		maxSeq      uint32
		badHeader   bool
		pongCh      = make(chan []byte, 4)
		doneCh      = make(chan diagDoneMsg, 4)
		errCodeCh   = make(chan string, 4)
	)
	diagDC.OnMessage(func(msg webrtc.DataChannelMessage) {
		if !msg.IsString {
			if len(msg.Data) == 16 && msg.Data[0] == diagMagicProbe0 && msg.Data[1] == diagMagicPing1 {
				cp := append([]byte(nil), msg.Data...)
				select {
				case pongCh <- cp:
				default:
				}
				return
			}
			mu.Lock()
			if len(msg.Data) != diagPacketSize || msg.Data[0] != diagMagicProbe0 || msg.Data[1] != diagMagicProbe1 {
				badHeader = true
			} else {
				probes++
				stepSeen[msg.Data[2]]++
				seq := binary.BigEndian.Uint32(msg.Data[4:8])
				if seq > maxSeq {
					maxSeq = seq
				}
			}
			mu.Unlock()
			return
		}
		var peek struct {
			Type string `json:"type"`
			Code string `json:"code"`
		}
		if json.Unmarshal(msg.Data, &peek) != nil {
			return
		}
		switch peek.Type {
		case "speedtest-done":
			var done diagDoneMsg
			if json.Unmarshal(msg.Data, &done) == nil {
				doneCh <- done
			}
		case "diag-error":
			errCodeCh <- peek.Code
		}
	})
	select {
	case <-opened:
	case <-time.After(5 * time.Second):
		t.Fatal("diag datachannel did not open")
	}

	// 1. RTT echo ping/pong ("MR").
	ping := make([]byte, 16)
	ping[0], ping[1] = diagMagicProbe0, diagMagicPing1
	binary.BigEndian.PutUint32(ping[4:8], 42)
	binary.BigEndian.PutUint64(ping[8:16], uint64(time.Now().UnixNano()))
	if err := diagDC.Send(ping); err != nil {
		t.Fatal(err)
	}
	select {
	case pong := <-pongCh:
		if string(pong) != string(ping) {
			t.Fatalf("pong mismatch: got %x want %x", pong, ping)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for MR RTT pong")
	}

	// 2. Reject speedtest-start while screen sharing is active.
	loop.svc.mu.Lock()
	loop.svc.state.ScreenSharing = true
	loop.svc.mu.Unlock()
	if err := diagDC.SendText(`{"type":"speedtest-start","id":"st-blocked","durationSec":1,"stepsMbps":[10,20]}`); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-errCodeCh:
		if code != "screen_active" {
			t.Fatalf("expected screen_active error, got %q", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for screen_active diag-error")
	}
	loop.svc.mu.Lock()
	loop.svc.state.ScreenSharing = false
	loop.svc.mu.Unlock()

	// 3. Run 1s 2-step ladder (10 / 20 Mbps) and verify probe packets + done summary.
	if err := diagDC.SendText(`{"type":"speedtest-start","id":"st-1","mode":"ladder","durationSec":1,"stepsMbps":[10,20]}`); err != nil {
		t.Fatal(err)
	}
	// Concurrent second start must be rejected with "busy".
	time.Sleep(40 * time.Millisecond)
	if err := diagDC.SendText(`{"type":"speedtest-start","id":"st-dup","mode":"ladder","durationSec":1,"stepsMbps":[10]}`); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-errCodeCh:
		if code != "busy" {
			t.Fatalf("expected busy on concurrent start, got %q", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected busy diag-error on concurrent start")
	}

	select {
	case done := <-doneCh:
		if done.ID != "st-1" || done.SentPackets == 0 || done.SentBytes == 0 || len(done.Steps) != 2 {
			t.Fatalf("unexpected speedtest-done: %+v", done)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for speedtest-done")
	}

	mu.Lock()
	gotProbes := probes
	gotBad := badHeader
	gotMaxSeq := maxSeq
	gotStep0 := stepSeen[0]
	gotStep1 := stepSeen[1]
	mu.Unlock()
	if gotBad || gotProbes < 20 || gotMaxSeq == 0 || gotStep0 == 0 || gotStep1 == 0 {
		t.Fatalf("unexpected probe stats: probes=%d bad=%v maxSeq=%d step0=%d step1=%d", gotProbes, gotBad, gotMaxSeq, gotStep0, gotStep1)
	}
}

type diagScreenStreamer struct {
	*fakeScreen
	maxEdge atomic.Int32
}

func (d *diagScreenStreamer) SetQualityMode(maxEdge int, manual bool) {
	d.maxEdge.Store(int32(maxEdge))
}

func TestScreenDiagSentOnStats(t *testing.T) {
	loop := newLoopback(t)
	fake := &fakeScreen{keys: make(chan bool, 4)}
	fake.permission.Store(true)
	ds := &diagScreenStreamer{fakeScreen: fake}
	loop.svc.SetScreenStreamer(ds)
	loop.svc.SetRemoteState(true, false)

	phone := newSender(t)
	if _, err := phone.pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}

	diagCh := make(chan screenDiagMessage, 8)
	readyStateCh := make(chan bool, 8)
	activeStateCh := make(chan bool, 8)
	phone.control.OnMessage(func(data webrtc.DataChannelMessage) {
		var peek struct {
			Type   string `json:"type"`
			Active bool   `json:"active"`
		}
		if json.Unmarshal(data.Data, &peek) != nil {
			return
		}
		if peek.Type == "screen-state" {
			if peek.Active {
				activeStateCh <- true
			} else {
				readyStateCh <- true
			}
		}
		if peek.Type == "screen-diag" {
			var msg screenDiagMessage
			if json.Unmarshal(data.Data, &msg) == nil {
				diagCh <- msg
			}
		}
	})

	loop.send(t, signalMessage{Type: "ready"})
	loop.negotiate(t, phone)

	// Wait for initial screen-state confirming control DC is open and synced.
	select {
	case <-readyStateCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial screen-state")
	}

	// Start screen with 2560px auto cap (Tier 4 ceiling).
	if err := phone.control.SendText(`{"type":"screen","action":"start","zoom":1,"follow":false,"maxEdge":2560,"manualQuality":false}`); err != nil {
		t.Fatal(err)
	}
	select {
	case <-activeStateCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for screen active")
	}

	// Simulate GCC BWE measurement on Mac and send 1Hz screen-stats from mobile.
	latestBWEBitrate.Store(24_500_000)
	t.Cleanup(resetLatestBWEBitrate)
	if err := phone.control.SendText(`{"type":"screen-stats","fps":60,"dropped":0,"rttMs":4,"width":1920,"height":1200}`); err != nil {
		t.Fatal(err)
	}

	select {
	case diag := <-diagCh:
		if diag.BWEBitrateBps != 24_500_000 {
			t.Fatalf("expected bweBitrateBps=24500000, got %+v", diag)
		}
		if diag.MaxEdge != 2560 || diag.CeilingTier != 4 || diag.Tier != 2 {
			t.Fatalf("unexpected diag caps/tier: %+v", diag)
		}
		if diag.TargetBitrateBps <= 0 || diag.BitrateScale <= 0 {
			t.Fatalf("expected positive target bitrate and scale: %+v", diag)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for screen-diag")
	}
	_ = context.Background()
}
