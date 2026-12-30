package phonemic

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
)

func TestScreenPacerDeliversSmallAndLargeFrames(t *testing.T) {
	track, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH265, ClockRate: 90000},
		"screen", "mypeless-screen",
	)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var overflows atomic.Int32
	pacer := newScreenPacer(ctx, track, domain.ScreenCodecHEVC, nil, nil, func() {
		overflows.Add(1)
	})
	defer pacer.Close()
	pacer.SetBitrate(20_000_000)

	// Small delta frame takes fast direct path.
	pacer.Send(domain.ScreenSample{
		Data:     []byte{0, 0, 0, 1, 0x02, 0x01, 0xaa, 0xbb},
		Duration: 16 * time.Millisecond,
	})

	// Large synthetic 60 KB keyframe takes paced path cleanly without overflowing.
	big := make([]byte, 60*1024)
	copy(big, []byte{0, 0, 0, 1, 0x26, 0x01})
	start := time.Now()
	pacer.Send(domain.ScreenSample{
		Data:     big,
		Duration: 16 * time.Millisecond,
		Keyframe: true,
	})
	// Closing drains queued packets cleanly.
	pacer.Close()
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("pacer took too long to drain 60KB frame: %s", elapsed)
	}
	if overflows.Load() != 0 {
		t.Fatalf("unexpected overflow count: %d", overflows.Load())
	}
}

func TestScreenPacerFastPathInjectsPlayoutDelayZero(t *testing.T) {
	newAPI := func() *webrtc.API {
		engine := &webrtc.MediaEngine{}
		if err := engine.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: playoutDelayURI}, webrtc.RTPCodecTypeVideo); err != nil {
			t.Fatal(err)
		}
		if err := engine.RegisterCodec(webrtc.RTPCodecParameters{
			PayloadType:        116,
			RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH265, ClockRate: 90000},
		}, webrtc.RTPCodecTypeVideo); err != nil {
			t.Fatal(err)
		}
		var settings webrtc.SettingEngine
		settings.SetIncludeLoopbackCandidate(true)
		settings.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
		settings.SetRemoteIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
		return webrtc.NewAPI(webrtc.WithSettingEngine(settings), webrtc.WithMediaEngine(engine))
	}

	track, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH265, ClockRate: 90000},
		"screen", "mypeless-screen",
	)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pacer := newScreenPacer(ctx, track, domain.ScreenCodecHEVC, nil, nil, nil)
	defer pacer.Close()

	sample := domain.ScreenSample{
		Data:     []byte{0, 0, 0, 1, 0x02, 0x01, 0xaa, 0xbb},
		Duration: 16 * time.Millisecond,
	}
	pc1, err := newAPI().NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc1.Close()
	pc2, err := newAPI().NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc2.Close()
	sender, err := pc1.AddTrack(track)
	if err != nil {
		t.Fatal(err)
	}
	pc2Connected := make(chan struct{})
	pc2.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateConnected {
			select {
			case <-pc2Connected:
			default:
				close(pc2Connected)
			}
		}
	})
	var extID atomic.Uint32
	gotExt := make(chan []byte, 4)
	pc2.OnTrack(func(remote *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		pkt, _, err := remote.ReadRTP()
		if err == nil {
			gotExt <- pkt.Header.GetExtension(uint8(extID.Load()))
		}
	})
	offer, err := pc1.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := pc1.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-webrtc.GatheringCompletePromise(pc1)
	if err := pc2.SetRemoteDescription(*pc1.LocalDescription()); err != nil {
		t.Fatal(err)
	}
	answer, err := pc2.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := pc2.SetLocalDescription(answer); err != nil {
		t.Fatal(err)
	}
	<-webrtc.GatheringCompletePromise(pc2)
	if err := pc1.SetRemoteDescription(*pc2.LocalDescription()); err != nil {
		t.Fatal(err)
	}
	var negotiatedID uint8
	for _, ext := range sender.GetParameters().HeaderExtensions {
		if ext.URI == playoutDelayURI {
			negotiatedID = uint8(ext.ID)
			break
		}
	}
	if negotiatedID == 0 {
		t.Fatal("failed to negotiate playout-delay RTP header extension")
	}
	extID.Store(uint32(negotiatedID))
	pacer.SetPlayoutDelayExtensionID(negotiatedID)

	select {
	case <-pc2Connected:
	case <-time.After(3 * time.Second):
		t.Fatalf("peer connection did not reach connected (pc1=%s pc2=%s)", pc1.ConnectionState(), pc2.ConnectionState())
	}
	// Periodically send small fast-path samples until pc2 receives one.
	sendDone := make(chan struct{})
	defer close(sendDone)
	go func() {
		ticker := time.NewTicker(15 * time.Millisecond)
		defer ticker.Stop()
		for {
			pacer.Send(sample)
			select {
			case <-sendDone:
				return
			case <-ticker.C:
			}
		}
	}()
	select {
	case val := <-gotExt:
		if len(val) != 3 || val[0] != 0 || val[1] != 0 || val[2] != 0 {
			t.Fatalf("fast path RTP packet missing playout-delay=0 header: %v", val)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for fast-path RTP packet")
	}
}

func TestScreenPacerSpreadAndChunksScaling(t *testing.T) {
	// Medium frames (<=32KB) keep the original 4ms cap and 4-chunk cap.
	spreadMed, chunkMed := screenPacerSpreadAndChunks(30*1024, 30, false, 32_000_000)
	if spreadMed != 4*time.Millisecond {
		t.Fatalf("medium frame spread = %s, want 4ms", spreadMed)
	}
	if chunkMed != 24 {
		t.Fatalf("medium frame chunkSize = %d, want 24", chunkMed)
	}

	// Large keyframes (>32KB) smoothly widen up to 10ms without exceeding it.
	spread64, _ := screenPacerSpreadAndChunks(64*1024, 60, true, 32_000_000)
	if spread64 <= 4*time.Millisecond || spread64 > 10*time.Millisecond {
		t.Fatalf("64KB keyframe spread = %s, want in (4ms, 10ms]", spread64)
	}
	spread240, chunk240 := screenPacerSpreadAndChunks(240*1024, 210, true, 32_000_000)
	if spread240 != 10*time.Millisecond {
		t.Fatalf("240KB keyframe spread = %s, want 10ms", spread240)
	}
	if chunk240 > 27 {
		t.Fatalf("240KB keyframe chunkSize = %d, expected finer chunks (<=27)", chunk240)
	}
	// Large non-key delta frames cap modestly at 6ms.
	spreadDelta, _ := screenPacerSpreadAndChunks(240*1024, 210, false, 32_000_000)
	if spreadDelta != 6*time.Millisecond {
		t.Fatalf("240KB delta spread = %s, want 6ms", spreadDelta)
	}
}

func TestScreenPacerSRTPWraparoundAndZeroDuration(t *testing.T) {
	newAPI := func() *webrtc.API {
		engine := &webrtc.MediaEngine{}
		if err := engine.RegisterCodec(webrtc.RTPCodecParameters{
			PayloadType:        116,
			RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH265, ClockRate: 90000},
		}, webrtc.RTPCodecTypeVideo); err != nil {
			t.Fatal(err)
		}
		var settings webrtc.SettingEngine
		settings.SetIncludeLoopbackCandidate(true)
		settings.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
		settings.SetRemoteIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
		return webrtc.NewAPI(webrtc.WithSettingEngine(settings), webrtc.WithMediaEngine(engine))
	}

	track, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH265, ClockRate: 90000},
		"screen", "mypeless-screen",
	)
	if err != nil {
		t.Fatal(err)
	}
	pc1, err := newAPI().NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc1.Close()
	pc2, err := newAPI().NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc2.Close()
	if _, err := pc1.AddTrack(track); err != nil {
		t.Fatal(err)
	}
	pc2Connected := make(chan struct{})
	pc2.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateConnected {
			select {
			case <-pc2Connected:
			default:
				close(pc2Connected)
			}
		}
	})
	tracks := make(chan *webrtc.TrackRemote, 1)
	pc2.OnTrack(func(remote *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		tracks <- remote
	})
	offer, err := pc1.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := pc1.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-webrtc.GatheringCompletePromise(pc1)
	if err := pc2.SetRemoteDescription(*pc1.LocalDescription()); err != nil {
		t.Fatal(err)
	}
	answer, err := pc2.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := pc2.SetLocalDescription(answer); err != nil {
		t.Fatal(err)
	}
	<-webrtc.GatheringCompletePromise(pc2)
	if err := pc1.SetRemoteDescription(*pc2.LocalDescription()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-pc2Connected:
	case <-time.After(3 * time.Second):
		t.Fatalf("peer connection did not reach connected (pc1=%s pc2=%s)", pc1.ConnectionState(), pc2.ConnectionState())
	}

	// Start near uint16 max so round 1 crosses 65535 -> 0 wraparound, then keep
	// restarting pacers across multiple stop -> start cycles on the same SSRC.
	sequencer := rtp.NewFixedSequencer(65530)
	rtpClock := newScreenRTPClock()
	nal := make([]byte, 128)
	copy(nal, []byte{0, 0, 0, 1, 0x02, 0x01})

	roundDurations := [][]time.Duration{
		{16 * time.Millisecond, 16 * time.Millisecond, 16 * time.Millisecond, 16 * time.Millisecond, 16 * time.Millisecond, 16 * time.Millisecond, 16 * time.Millisecond, 16 * time.Millisecond, 16 * time.Millisecond, 0},
		{16 * time.Millisecond, 16 * time.Millisecond, 16 * time.Millisecond, 16 * time.Millisecond, 16 * time.Millisecond},
		{33 * time.Millisecond, 33 * time.Millisecond, 33 * time.Millisecond, 33 * time.Millisecond, 33 * time.Millisecond},
		{16 * time.Millisecond, 16 * time.Millisecond, 16 * time.Millisecond, 16 * time.Millisecond, 16 * time.Millisecond},
	}

	var (
		remote     *webrtc.TrackRemote
		havePrev   bool
		prevSeq    uint16
		prevTS     uint32
		sawWrap    bool
		prevDur    time.Duration
	)
	for round, durs := range roundDurations {
		ctx, cancel := context.WithCancel(context.Background())
		pacer := newScreenPacer(ctx, track, domain.ScreenCodecHEVC, sequencer, rtpClock, nil)

		sendDone := make(chan struct{})
		go func() {
			defer close(sendDone)
			for i, d := range durs {
				pacer.Send(domain.ScreenSample{Data: nal, Duration: d, Keyframe: i == 0})
				time.Sleep(250 * time.Microsecond)
			}
		}()

		if remote == nil {
			select {
			case remote = <-tracks:
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for remote track")
			}
		}
		if err := remote.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Fatal(err)
		}
		for i, d := range durs {
			pkt, _, err := remote.ReadRTP()
			if err != nil {
				t.Fatalf("round %d pkt %d: ReadRTP failed: %v", round+1, i+1, err)
			}
			if !havePrev {
				if pkt.SequenceNumber != 65530 {
					t.Fatalf("initial seq = %d, want 65530", pkt.SequenceNumber)
				}
				havePrev = true
			} else {
				wantSeq := prevSeq + 1
				if pkt.SequenceNumber != wantSeq {
					t.Fatalf("round %d pkt %d: seq = %d, want %d (prev=%d)", round+1, i+1, pkt.SequenceNumber, wantSeq, prevSeq)
				}
				if prevSeq == 65535 && pkt.SequenceNumber == 0 {
					sawWrap = true
				}
				tsDelta := pkt.Timestamp - prevTS
				wantDelta := uint32(prevDur.Seconds() * screenRTPClockRate)
				if i == 0 && prevDur == 0 {
					wantDelta = 1
				}
				if tsDelta != wantDelta {
					t.Fatalf("round %d pkt %d: timestamp delta = %d, want %d (prev=%d cur=%d)", round+1, i+1, tsDelta, wantDelta, prevTS, pkt.Timestamp)
				}
			}
			prevSeq = pkt.SequenceNumber
			prevTS = pkt.Timestamp
			prevDur = d
		}
		<-sendDone
		cancel()
		pacer.Close()
	}
	if !sawWrap {
		t.Fatal("expected test to exercise 65535 -> 0 uint16 RTP sequence wraparound")
	}
}
