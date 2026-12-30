package phonemic

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
)

type fakeScreen struct {
	noHEVC, failOnce bool
	permission       atomic.Bool
	starts, stops    atomic.Int32
	status           domain.ScreenStreamStatus
	notify           func(domain.ScreenStreamStatus)
	keys             chan bool
}

func (fake *fakeScreen) SupportsCodec(codec domain.ScreenCodec) bool {
	return codec != domain.ScreenCodecHEVC || !fake.noHEVC
}

func (fake *fakeScreen) HasPermission() bool { return fake.permission.Load() }
func (*fakeScreen) RequestPermission() bool  { panic("unexpected permission prompt") }
func (fake *fakeScreen) Start(ctx context.Context, codec domain.ScreenCodec, sample func(domain.ScreenSample), notify func(domain.ScreenStreamStatus)) error {
	if fake.starts.Add(1) == 1 && fake.failOnce {
		return domain.ErrBusy
	}
	fake.status = domain.ScreenStreamStatus{Active: true, Codec: codec, Width: 1280, Height: 800, FPS: 24, Tier: 2, Zoom: fake.status.Zoom, FollowCursor: fake.status.FollowCursor}
	fake.notify = notify
	notify(fake.status)
	data := []byte{0, 0, 0, 1, 0x65, 1, 2, 3}
	if codec == domain.ScreenCodecHEVC {
		data[4] = 38
	}
	for _, duration := range []time.Duration{40 * time.Millisecond, 10 * time.Second, 40 * time.Millisecond} {
		sample(domain.ScreenSample{Data: data, Duration: duration, Keyframe: true})
	}
	return nil
}
func (fake *fakeScreen) Stop() error {
	fake.stops.Add(1)
	fake.status = domain.ScreenStreamStatus{}
	if fake.notify != nil {
		fake.notify(fake.status)
	}
	return nil
}
func (fake *fakeScreen) Status() domain.ScreenStreamStatus { return fake.status }
func (fake *fakeScreen) RequestKeyframe()                  { fake.keys <- true }
func (fake *fakeScreen) UpdateStats(stats domain.ScreenClientStats) {
	if stats == (domain.ScreenClientStats{FPS: 12, Dropped: 1, RTTMs: 91, Width: 1280, Height: 800}) {
		fake.status.Tier = 1
		fake.status.FPS = 18
		fake.notify(fake.status)
	}
}

type negotiatedScreen struct {
	*fakeScreen
	level atomic.Int32
}

func (fake *negotiatedScreen) SetZoom(zoom float64, follow bool) {
	fake.status.Zoom, fake.status.FollowCursor = zoom, follow
	if fake.status.Active {
		fake.notify(fake.status)
	}
}

func (fake *negotiatedScreen) StartWithLevel(ctx context.Context, codec domain.ScreenCodec, level int, sample func(domain.ScreenSample), notify func(domain.ScreenStreamStatus)) error {
	fake.level.Store(int32(level))
	return fake.Start(ctx, codec, sample, notify)
}

func TestScreenLoopback(t *testing.T) {
	for _, scenario := range []string{"hevc", "h264", "legacy", "fallback"} {
		t.Run(scenario, func(t *testing.T) {
			codec := scenario
			if scenario == "fallback" {
				codec = "h264"
			}
			loop := newLoopback(t)
			fake := &fakeScreen{keys: make(chan bool, 10), noHEVC: scenario == "fallback", failOnce: scenario == "fallback"}
			negotiated := &negotiatedScreen{fakeScreen: fake}
			loop.svc.SetScreenStreamer(negotiated)
			var wantLevel int32
			phone := newSender(t)
			tracks := make(chan *webrtc.TrackRemote, 1)
			phone.pc.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) { tracks <- track })
			if codec != "legacy" {
				transceiver, err := phone.pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly})
				if err != nil {
					t.Fatal(err)
				}
				offered := transceiver.Receiver().GetParameters().Codecs
				if len(offered) != 2 {
					t.Fatal(offered)
				}
				preferences := []webrtc.RTPCodecParameters{offered[1]}
				if scenario == "h264" {
					preferences[0].SDPFmtpLine = strings.Replace(preferences[0].SDPFmtpLine, "42e01f", "42e028", 1)
					wantLevel = 40
				} else if scenario == "fallback" {
					wantLevel = 31
				}
				if codec == "hevc" || scenario == "fallback" {
					preferences = append(preferences, offered[0])
				}
				if err := transceiver.SetCodecPreferences(preferences); err != nil {
					t.Fatal(err)
				}
			}
			type packet struct {
				Type, Code, Codec             string
				Active, Permission, Available bool
				Width, Height, FPS, Tier      int
				Zoom                          float64
				Follow                        *bool
			}
			messages := make(chan packet, 32)
			phone.control.OnMessage(func(data webrtc.DataChannelMessage) {
				var msg packet
				if json.Unmarshal(data.Data, &msg) == nil && (msg.Type == "screen-state" || msg.Type == "remote-error") {
					messages <- msg
				}
			})
			send := func(action string) {
				t.Helper()
				if err := phone.control.SendText(`{"type":"screen","action":"` + action + `"}`); err != nil {
					t.Fatal(err)
				}
			}
			next := func() packet { t.Helper(); return receive(t, loop.ctx, messages) }
			loop.send(t, signalMessage{Type: "ready"})
			loop.negotiate(t, phone)
			if msg := next(); msg.Type != "screen-state" || msg.Active || msg.Available != (codec != "legacy") || fake.starts.Load() != 0 || msg.Zoom != 1 || msg.Follow == nil || *msg.Follow {
				t.Fatal(msg)
			}
			send("start")
			if msg := next(); msg.Code != "disabled" {
				t.Fatal(msg)
			}
			loop.svc.SetRemoteState(true, false)
			send("start")
			if codec == "legacy" {
				if msg := next(); msg.Code != "screen_unavailable" {
					t.Fatal(msg)
				}
				return
			}
			if msg := next(); msg.Code != "screen_permission_required" {
				t.Fatal(msg)
			}
			if msg := next(); msg.Permission || fake.starts.Load() != 0 {
				t.Fatal(msg)
			}
			fake.permission.Store(true)
			loop.svc.SetScreenPermission(true)
			if msg := next(); !msg.Permission || msg.Active {
				t.Fatal(msg)
			}
			start := func() {
				t.Helper()
				send("start")
				if msg := next(); !msg.Active || msg.Codec != codec || msg.Tier != 2 || msg.Width != 1280 || msg.Height != 800 || msg.FPS != 24 || !loop.svc.Snapshot().ScreenSharing {
					t.Fatal(msg)
				}
			}
			var failedStops int32
			if fake.failOnce {
				send("start")
				if msg := next(); msg.Code != "screen_unavailable" {
					t.Fatal(msg)
				}
				failedStops++
			}
			if err := phone.control.SendText(`{"type":"screen","action":"start","zoom":2.2,"follow":false}`); err != nil {
				t.Fatal(err)
			}
			if msg := next(); !msg.Active || msg.Zoom != 2.2 || msg.Follow == nil || *msg.Follow {
				t.Fatal(msg)
			}
			if got := negotiated.level.Load(); got != wantLevel {
				t.Fatalf("negotiated level %d, want %d", got, wantLevel)
			}
			track := receive(t, loop.ctx, tracks)
			if err := track.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			var previous uint32
			for _, ticks := range []uint32{0, 3600, 18000} {
				packet, _, err := track.ReadRTP()
				if err != nil {
					t.Fatal(err)
				}
				if ticks != 0 && packet.Timestamp-previous != ticks {
					t.Fatalf("RTP gap %d, want %d", packet.Timestamp-previous, ticks)
				}
				previous = packet.Timestamp
			}
			if track.ID() != "screen" || track.StreamID() != "mypeless-screen" || (track.Codec().MimeType == webrtc.MimeTypeH265) != (codec == "hevc") {
				t.Fatal(track.Codec())
			}
			if err := phone.pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: uint32(track.SSRC())}}); err != nil {
				t.Fatal(err)
			}
			receive(t, loop.ctx, fake.keys)
			send("keyframe")
			receive(t, loop.ctx, fake.keys)
			if err := phone.control.SendText(`{"type":"screen","action":"zoom","zoom":3}`); err != nil {
				t.Fatal(err)
			}
			if msg := next(); !msg.Active || msg.Zoom != 3 || msg.Follow == nil || !*msg.Follow || msg.Width != 1280 || msg.Height != 800 {
				t.Fatal(msg)
			}
			if err := phone.control.SendText(`{"type":"screen-stats","fps":12,"dropped":1,"rttMs":91,"width":1280,"height":800}`); err != nil {
				t.Fatal(err)
			}
			if msg := next(); msg.Tier != 1 || loop.svc.Snapshot().ScreenFPS != 18 || msg.Zoom != 3 || msg.Follow == nil || !*msg.Follow {
				t.Fatal(msg)
			}
			for index, stop := range []func(){func() { send("stop") }, loop.svc.StopScreenShare, func() { loop.svc.SetRemoteState(false, false) }} {
				if index > 0 {
					start()
				}
				stop()
				if msg := next(); msg.Active || loop.svc.Snapshot().ScreenSharing || fake.stops.Load() != failedStops+int32(index+1) {
					t.Fatal(msg)
				}
			}
			loop.svc.SetRemoteState(true, false)
			start()
			loop.svc.Close()
			if fake.stops.Load() != failedStops+4 || loop.svc.Snapshot().ScreenSharing {
				t.Fatal("capture survived close")
			}
		})
	}
}

type delayedScreen struct {
	fakeScreen
	starting chan struct{}
}

func (fake *delayedScreen) Start(ctx context.Context, _ domain.ScreenCodec, _ func(domain.ScreenSample), _ func(domain.ScreenStreamStatus)) error {
	fake.starting <- struct{}{}
	<-ctx.Done()
	return ctx.Err()
}

func (fake *delayedScreen) Stop() error {
	fake.stops.Add(1)
	return nil
}

func TestDisableDuringScreenStartup(t *testing.T) {
	loop := newLoopback(t)
	fake := &delayedScreen{starting: make(chan struct{}, 1)}
	fake.permission.Store(true)
	loop.svc.SetScreenStreamer(fake)
	loop.svc.SetRemoteState(true, true)
	phone := newSender(t)
	if _, err := phone.pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	loop.send(t, signalMessage{Type: "ready"})
	loop.negotiate(t, phone)
	waitState(t, loop.ctx, loop.svc, func(state domain.PhoneMicState) bool { return state.Control })
	if err := phone.control.SendText(`{"type":"screen","action":"start"}`); err != nil {
		t.Fatal(err)
	}
	receive(t, loop.ctx, fake.starting)
	loop.svc.SetRemoteState(false, true)
	if fake.stops.Load() != 1 || loop.svc.Snapshot().ScreenSharing {
		t.Fatal("startup was not canceled")
	}
}

func TestScreenValidation(t *testing.T) {
	if h264Level("packetization-mode=1; profile-level-id=42e01f") != 31 || h264Level("PROFILE-LEVEL-ID=42E028") != 40 || h264Level("") != 31 {
		t.Fatal("profile level")
	}
	if msg, ok := parseControl([]byte(`{"type":"screen-stats","fps":-1,"dropped":0,"width":1,"height":1,"rttMs":0}`)); !ok || msg.Stats.FPS != -1 {
		t.Fatal("unknown FPS")
	}
	for _, tc := range []struct {
		raw       string
		wantAct   string
		wantTrans string
	}{
		{`{"type":"screen","action":"start","zoom":1,"follow":false,"cursorSep":true,"maxEdge":1920,"transport":"webrtc"}`, "start", "webrtc"},
		{`{"type":"screen","action":"start","zoom":1,"follow":false,"cursorSep":true,"maxEdge":1920,"transport":"udp_fec"}`, "start", "webrtc"},
		{`{"type":"screen","action":"transport","transport":"webrtc"}`, "transport", "webrtc"},
		{`{"type":"screen","action":"transport","transport":"udp_fec"}`, "transport", "webrtc"},
	} {
		msg, ok := parseControl([]byte(tc.raw))
		if !ok || msg.Type != "screen" || msg.Action != tc.wantAct || msg.Transport != tc.wantTrans {
			t.Fatalf("parseControl(%s) = (%+v, %v), want action=%q transport=%q", tc.raw, msg, ok, tc.wantAct, tc.wantTrans)
		}
	}
	for _, data := range []string{`{"type":"screen","action":"open"}`, `{"type":"screen","action":"start","x":0}`, `{"type":"screen","action":"start","transport":"bogus"}`, `{"type":"screen","action":"transport"}`, `{"type":"screen","action":"transport","transport":"bogus"}`, `{"type":"screen-stats","fps":-2,"dropped":0,"width":1,"height":1,"rttMs":0}`, `{"type":"screen-stats","fps":1,"dropped":0,"width":1,"height":1,"rttMs":999999}`} {
		if _, ok := parseControl([]byte(data)); ok {
			t.Fatal(data)
		}
	}
	phone := newSender(t)
	offer, err := phone.pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	video := "m=video 9 UDP/TLS/RTP/SAVPF 116\r\na=recvonly\r\n"
	for _, extra := range []string{video + video, strings.Replace(video, "video", "audio", 1), strings.Replace(video, "recvonly", "sendrecv", 1), video + "a=sendonly\r\n"} {
		if _, _, err := filterOffer(offer.SDP + extra); err == nil {
			t.Fatal(extra)
		}
	}
	clean, candidates, err := filterOffer(offer.SDP + video + "a=candidate:" + candidateLine("8.8.8.8", "host") + "\r\na=candidate:" + candidateLine("10.0.0.2", "host") + "\r\n")
	if err != nil || len(candidates) != 1 || strings.Contains(clean, "candidate:") || !strings.Contains(candidates[0].Candidate, "10.0.0.2") {
		t.Fatal(err, candidates)
	}
}

func TestScreenLegacyUDPFECFallsBackToWebRTC(t *testing.T) {
	loop := newLoopback(t)
	fake := &fakeScreen{keys: make(chan bool, 4)}
	fake.permission.Store(true)
	loop.svc.SetScreenStreamer(fake)
	loop.svc.SetRemoteState(true, false)

	phone := newSender(t)
	tracks := make(chan *webrtc.TrackRemote, 1)
	phone.pc.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) { tracks <- track })
	if _, err := phone.pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}

	messages := make(chan map[string]any, 16)
	phone.control.OnMessage(func(data webrtc.DataChannelMessage) {
		var msg map[string]any
		if json.Unmarshal(data.Data, &msg) == nil && msg["type"] == "screen-state" {
			messages <- msg
		}
	})
	next := func() map[string]any { t.Helper(); return receive(t, loop.ctx, messages) }
	assertNoUDP := func(msg map[string]any) {
		t.Helper()
		if _, has := msg["udpPort"]; has {
			t.Fatalf("unexpected udpPort in screen-state: %+v", msg)
		}
		if _, has := msg["udpKey"]; has {
			t.Fatalf("unexpected udpKey in screen-state: %+v", msg)
		}
		if tr, has := msg["transport"]; has && tr == "udp_fec" {
			t.Fatalf("unexpected udp_fec transport in screen-state: %+v", msg)
		}
	}

	loop.send(t, signalMessage{Type: "ready"})
	loop.negotiate(t, phone)
	assertNoUDP(next())

	if err := phone.control.SendText(`{"type":"screen","action":"transport","transport":"udp_fec"}`); err != nil {
		t.Fatal(err)
	}
	assertNoUDP(next())

	if err := phone.control.SendText(`{"type":"screen","action":"start","zoom":1,"follow":false,"transport":"udp_fec"}`); err != nil {
		t.Fatal(err)
	}
	started := next()
	assertNoUDP(started)
	if active, _ := started["active"].(bool); !active {
		t.Fatalf("expected legacy udp_fec start to activate WebRTC screen stream, got %+v", started)
	}
	track := receive(t, loop.ctx, tracks)
	if err := track.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := track.ReadRTP(); err != nil {
		t.Fatalf("expected WebRTC RTP video frame after legacy udp_fec start: %v", err)
	}
}

type blockingStatsScreen struct {
	fakeScreen
	started  chan struct{}
	sampleMu sync.Mutex
	onSample func(domain.ScreenSample)
}

func (f *blockingStatsScreen) Start(_ context.Context, _ domain.ScreenCodec, onSample func(domain.ScreenSample), onStatus func(domain.ScreenStreamStatus)) error {
	f.sampleMu.Lock()
	f.onSample = onSample
	f.sampleMu.Unlock()
	onStatus(domain.ScreenStreamStatus{Active: true, Codec: domain.ScreenCodecH264, Width: 640, Height: 360, FPS: 30, Tier: 1})
	select {
	case f.started <- struct{}{}:
	default:
	}
	return nil
}

func (f *blockingStatsScreen) UpdateStats(domain.ScreenClientStats) {
	f.sampleMu.Lock()
	fn := f.onSample
	f.sampleMu.Unlock()
	if fn != nil {
		// Mimic crash.log goroutine 4076 <-> 7710: UpdateStats runs under
		// Service.remote.mu while waiting for an in-flight onSample call.
		done := make(chan struct{})
		go func() {
			fn(domain.ScreenSample{Data: []byte{0, 0, 0, 1, 0x65}, Duration: 33 * time.Millisecond})
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			panic("deadlock: onSample blocked on Service.remote.mu during UpdateStats")
		}
	}
}

func TestScreenOnSampleDoesNotBlockOnRemoteMu(t *testing.T) {
	loop := newLoopback(t)
	fake := &blockingStatsScreen{started: make(chan struct{}, 1)}
	fake.permission.Store(true)
	loop.svc.SetScreenStreamer(fake)
	loop.svc.SetRemoteState(true, true)

	phone := newSender(t)
	if _, err := phone.pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	loop.send(t, signalMessage{Type: "ready"})
	loop.negotiate(t, phone)
	waitState(t, loop.ctx, loop.svc, func(state domain.PhoneMicState) bool { return state.Control })

	if err := phone.control.SendText(`{"type":"screen","action":"start"}`); err != nil {
		t.Fatal(err)
	}
	receive(t, loop.ctx, fake.started)

	done := make(chan struct{})
	go func() {
		defer close(done)
		loop.svc.remote.mu.Lock()
		fake.UpdateStats(domain.ScreenClientStats{FPS: 30, Width: 640, Height: 360})
		loop.svc.remote.mu.Unlock()
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("UpdateStats holding remote.mu deadlocked with onSample")
	}
}

type startupRaceScreen struct {
	fakeScreen
	mu             sync.Mutex
	starting       chan struct{}
	releaseStart   chan struct{}
	qualities      []int
	zooms          []struct {
		zoom   float64
		follow bool
	}
	cursorSeps     []bool
	capsHistory    []domain.ScreenClientStats
	updateCalls    atomic.Int32
	bweCalls       []int
	onSample       func(domain.ScreenSample)
}

func (f *startupRaceScreen) Start(_ context.Context, codec domain.ScreenCodec, onSample func(domain.ScreenSample), onStatus func(domain.ScreenStreamStatus)) error {
	f.mu.Lock()
	f.onSample = onSample
	f.mu.Unlock()
	if f.starting != nil {
		select {
		case f.starting <- struct{}{}:
		default:
		}
	}
	if f.releaseStart != nil {
		<-f.releaseStart
	}
	f.status = domain.ScreenStreamStatus{Active: true, Codec: codec, Width: 1280, Height: 720, FPS: 30, Tier: 2}
	f.notify = onStatus
	onStatus(f.status)
	return nil
}

func (f *startupRaceScreen) Stop() error {
	f.stops.Add(1)
	f.status = domain.ScreenStreamStatus{}
	if f.notify != nil {
		f.notify(f.status)
	}
	return nil
}

func (f *startupRaceScreen) SetQuality(maxEdge int) {
	f.mu.Lock()
	f.qualities = append(f.qualities, maxEdge)
	f.mu.Unlock()
}

func (f *startupRaceScreen) SetZoom(zoom float64, follow bool) {
	f.mu.Lock()
	f.zooms = append(f.zooms, struct {
		zoom   float64
		follow bool
	}{zoom, follow})
	f.status.Zoom, f.status.FollowCursor = zoom, follow
	notify := f.notify
	st := f.status
	f.mu.Unlock()
	if st.Active && notify != nil {
		notify(st)
	}
}

func (f *startupRaceScreen) SetCursorSeparation(enabled bool) {
	f.mu.Lock()
	f.cursorSeps = append(f.cursorSeps, enabled)
	f.status.CursorSep = enabled
	f.mu.Unlock()
}

func (f *startupRaceScreen) SetCursorCallback(func(domain.ScreenCursorState)) {}

func (f *startupRaceScreen) SetClientCaps(stats domain.ScreenClientStats) {
	f.mu.Lock()
	f.capsHistory = append(f.capsHistory, stats)
	f.mu.Unlock()
}

func (f *startupRaceScreen) UpdateStats(domain.ScreenClientStats) {
	f.updateCalls.Add(1)
}

func (f *startupRaceScreen) ApplyBWE(bps int) {
	f.mu.Lock()
	f.bweCalls = append(f.bweCalls, bps)
	f.mu.Unlock()
}

func setupScreenPeer(t *testing.T, streamer domain.ScreenStreamer) (*loopback, *sender) {
	t.Helper()
	loop := newLoopback(t)
	loop.svc.SetScreenStreamer(streamer)
	loop.svc.SetRemoteState(true, true)
	phone := newSender(t)
	if _, err := phone.pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	loop.send(t, signalMessage{Type: "ready"})
	loop.negotiate(t, phone)
	waitState(t, loop.ctx, loop.svc, func(state domain.PhoneMicState) bool { return state.Control })
	return loop, phone
}

func TestZoomQualityCachedDuringStartup(t *testing.T) {
	fake := &startupRaceScreen{
		starting:     make(chan struct{}, 1),
		releaseStart: make(chan struct{}),
	}
	fake.permission.Store(true)
	loop, phone := setupScreenPeer(t, fake)

	// Send start, wait until Start() is executing (screen.cancel != nil && !screen.running()).
	if err := phone.control.SendText(`{"type":"screen","action":"start","zoom":1,"follow":false,"maxEdge":1920}`); err != nil {
		t.Fatal(err)
	}
	receive(t, loop.ctx, fake.starting)

	// Send zoom+maxEdge AND screen-stats during startup initialization window.
	if err := phone.control.SendText(`{"type":"screen","action":"zoom","zoom":2.2,"follow":true,"cursorSep":true,"maxEdge":2560}`); err != nil {
		t.Fatal(err)
	}
	if err := phone.control.SendText(`{"type":"screen-stats","fps":0,"dropped":0,"rttMs":0,"width":0,"height":0,"zeroCopy":true,"maxRefreshHz":120,"hevcMain10":true}`); err != nil {
		t.Fatal(err)
	}
	// Wait until dispatchScreen has processed both messages.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		loop.svc.remote.mu.Lock()
		cached := loop.svc.remote.screen.pendingQuality == 2560 && loop.svc.remote.screen.lastCaps.HEVCMain10
		loop.svc.remote.mu.Unlock()
		if cached {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if fake.updateCalls.Load() != 0 {
		t.Fatalf("UpdateStats must not run before screen.running(), got %d", fake.updateCalls.Load())
	}

	// Complete startup and verify pending quality/zoom/cursorSep are all applied.
	close(fake.releaseStart)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		fake.mu.Lock()
		done := len(fake.qualities) >= 2 && fake.qualities[len(fake.qualities)-1] == 2560 &&
			len(fake.zooms) >= 2 && fake.zooms[len(fake.zooms)-1].zoom == 2.2 && fake.zooms[len(fake.zooms)-1].follow &&
			len(fake.cursorSeps) >= 2 && fake.cursorSeps[len(fake.cursorSeps)-1]
		fake.mu.Unlock()
		if done {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	t.Fatalf("pending zoom/quality/cursorSep dropped during startup: qualities=%v zooms=%v cursorSeps=%v",
		fake.qualities, fake.zooms, fake.cursorSeps)
}

func TestZoomQualityAndCapsBeforeStart(t *testing.T) {
	fake := &startupRaceScreen{}
	fake.permission.Store(true)
	loop, phone := setupScreenPeer(t, fake)

	// Client sends caps and zoom+maxEdge BEFORE start arrives (out-of-order race).
	if err := phone.control.SendText(`{"type":"screen-stats","fps":0,"dropped":0,"rttMs":0,"width":0,"height":0,"zeroCopy":true,"maxRefreshHz":120,"hevcMain10":true}`); err != nil {
		t.Fatal(err)
	}
	if err := phone.control.SendText(`{"type":"screen","action":"zoom","zoom":2.0,"follow":true,"maxEdge":3200}`); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		loop.svc.remote.mu.Lock()
		cached := loop.svc.remote.screen.pendingQuality == 3200 && loop.svc.remote.screen.lastCaps.HEVCMain10
		loop.svc.remote.mu.Unlock()
		if cached {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if fake.updateCalls.Load() != 0 {
		t.Fatalf("UpdateStats must not run before start, got %d", fake.updateCalls.Load())
	}

	// Stale in-flight start arrives with older maxEdge/zoom.
	if err := phone.control.SendText(`{"type":"screen","action":"start","zoom":1,"follow":false,"maxEdge":1920}`); err != nil {
		t.Fatal(err)
	}
	waitState(t, loop.ctx, loop.svc, func(state domain.PhoneMicState) bool { return state.ScreenSharing })

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.qualities) == 0 || fake.qualities[len(fake.qualities)-1] != 3200 {
		t.Fatalf("expected pre-start quality 3200 to win over stale start, got %v", fake.qualities)
	}
	if len(fake.zooms) == 0 || fake.zooms[len(fake.zooms)-1].zoom != 2.0 || !fake.zooms[len(fake.zooms)-1].follow {
		t.Fatalf("expected pre-start zoom (2.0, true) to win over stale start, got %v", fake.zooms)
	}
	gotCaps := false
	for _, c := range fake.capsHistory {
		if c.HEVCMain10 && c.ZeroCopy && c.MaxRefreshHz == 120 {
			gotCaps = true
		}
	}
	if !gotCaps {
		t.Fatalf("expected pre-start client caps cached on streamer, got %+v", fake.capsHistory)
	}
}

func TestClearScreenResetsGlobalBWE(t *testing.T) {
	fake := &startupRaceScreen{}
	fake.permission.Store(true)
	loop, phone := setupScreenPeer(t, fake)

	// Poison global BWE from a simulated prior session/lock-screen.
	latestBWEBitrate.Store(900_000)

	if err := phone.control.SendText(`{"type":"screen","action":"start"}`); err != nil {
		t.Fatal(err)
	}
	waitState(t, loop.ctx, loop.svc, func(state domain.PhoneMicState) bool { return state.ScreenSharing })
	if got := latestBWEBitrate.Load(); got != 0 {
		t.Fatalf("expected new session start to clear stale global BWE, got %d", got)
	}
	// First sample of the new session must not receive the stale 900kbps value.
	fake.mu.Lock()
	sampleFn := fake.onSample
	fake.mu.Unlock()
	if sampleFn != nil {
		sampleFn(domain.ScreenSample{Data: []byte{0, 0, 0, 1, 0x65}, Duration: 33 * time.Millisecond, Keyframe: true})
	}
	fake.mu.Lock()
	bweCount := len(fake.bweCalls)
	fake.mu.Unlock()
	if bweCount != 0 {
		t.Fatalf("expected no stale ApplyBWE call on new session first frame, got %v", fake.bweCalls)
	}

	// Simulate mid-session BWE update, then stop/clear and verify global BWE is cleared.
	latestBWEBitrate.Store(1_100_000)
	loop.svc.StopScreenShare()
	if got := latestBWEBitrate.Load(); got != 0 {
		t.Fatalf("expected clearScreenLocked to reset global BWE to 0, got %d", got)
	}
}

func TestDispatchScreenRejectsNonReadyPeerWithError(t *testing.T) {
	fake := &startupRaceScreen{}
	fake.permission.Store(true)
	loop, phone := setupScreenPeer(t, fake)

	errCodes := make(chan string, 4)
	phone.control.OnMessage(func(data webrtc.DataChannelMessage) {
		var msg struct {
			Type string `json:"type"`
			Code string `json:"code"`
		}
		if json.Unmarshal(data.Data, &msg) == nil && msg.Type == "remote-error" {
			errCodes <- msg.Code
		}
	})

	// Simulate takeover/state race where room.controller is temporarily nil.
	loop.svc.mu.Lock()
	origController := loop.svc.room.controller
	loop.svc.room.controller = nil
	loop.svc.mu.Unlock()
	defer func() {
		loop.svc.mu.Lock()
		loop.svc.room.controller = origController
		loop.svc.mu.Unlock()
	}()

	loop.svc.dispatchScreen(loop.svc.room, origController, origController.control, remoteCommand{
		Type:   "screen",
		Action: "start",
	})

	select {
	case code := <-errCodes:
		if code != "screen_not_ready" {
			t.Fatalf("expected screen_not_ready, got %q", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected structured screen_not_ready remote-error instead of silent drop")
	}
}

func TestWakeDisplayInputThrottling(t *testing.T) {
	base := &fakeScreen{keys: make(chan bool, 4)}
	base.permission.Store(true)
	fake := &cursorWakeFakeScreen{fakeScreen: base}
	remote := remoteSession{}
	remote.screen.streamer = fake

	t0 := time.Unix(10000, 0)
	for range 20 {
		remote.maybeWakeDisplay(t0)
		t0 = t0.Add(10 * time.Millisecond)
	}
	time.Sleep(30 * time.Millisecond)
	if got := fake.wakeCount.Load(); got != 1 {
		t.Fatalf("expected rapid input to trigger at most 1 WakeDisplay within 2s, got %d", got)
	}

	remote.maybeWakeDisplay(t0.Add(wakeDisplayThrottle))
	time.Sleep(30 * time.Millisecond)
	if got := fake.wakeCount.Load(); got != 2 {
		t.Fatalf("expected WakeDisplay allowed again after throttle window, got %d", got)
	}
}

func TestParseControlManualQuality(t *testing.T) {
	msg, ok := parseControl([]byte(`{"type":"screen","action":"start","maxEdge":2560,"manualQuality":false}`))
	if !ok || !msg.HasManualQuality || msg.ManualQuality {
		t.Fatalf("expected manualQuality=false parsed, got ok=%v msg=%+v", ok, msg)
	}
	msg, ok = parseControl([]byte(`{"type":"screen","action":"zoom","zoom":2,"maxEdge":2560,"manualQuality":true}`))
	if !ok || !msg.HasManualQuality || !msg.ManualQuality {
		t.Fatalf("expected manualQuality=true parsed, got ok=%v msg=%+v", ok, msg)
	}
	msg, ok = parseControl([]byte(`{"type":"screen","action":"start","maxEdge":2560}`))
	if !ok || msg.HasManualQuality {
		t.Fatalf("expected omitted manualQuality to keep HasManualQuality=false, got ok=%v msg=%+v", ok, msg)
	}
	if _, ok := parseControl([]byte(`{"type":"screen","action":"start","manualQuality":"yes"}`)); ok {
		t.Fatal("expected non-bool manualQuality to be rejected")
	}
}

type controlledScreen struct {
	fakeScreen
	mu       sync.Mutex
	onSample func(domain.ScreenSample)
}

func (f *controlledScreen) Start(_ context.Context, codec domain.ScreenCodec, onSample func(domain.ScreenSample), onStatus func(domain.ScreenStreamStatus)) error {
	f.mu.Lock()
	f.onSample = onSample
	f.status = domain.ScreenStreamStatus{Active: true, Codec: codec, Width: 1280, Height: 720, FPS: 60, Tier: 2}
	f.notify = onStatus
	st := f.status
	f.mu.Unlock()
	onStatus(st)
	return nil
}

func (f *controlledScreen) Stop() error {
	f.stops.Add(1)
	f.mu.Lock()
	f.onSample = nil
	f.status = domain.ScreenStreamStatus{}
	notify := f.notify
	st := f.status
	f.mu.Unlock()
	if notify != nil {
		notify(st)
	}
	return nil
}

func (f *controlledScreen) emit(sample domain.ScreenSample) {
	f.mu.Lock()
	fn := f.onSample
	f.mu.Unlock()
	if fn != nil {
		fn(sample)
	}
}

func TestScreenLoopbackResumeSRTP(t *testing.T) {
	fake := &controlledScreen{fakeScreen: fakeScreen{keys: make(chan bool, 4)}}
	fake.permission.Store(true)
	loop, phone := setupScreenPeer(t, fake)

	tracks := make(chan *webrtc.TrackRemote, 1)
	phone.pc.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		tracks <- track
	})

	states := make(chan bool, 32)
	phone.control.OnMessage(func(data webrtc.DataChannelMessage) {
		var msg struct {
			Type   string `json:"type"`
			Active bool   `json:"active"`
		}
		if json.Unmarshal(data.Data, &msg) == nil && msg.Type == "screen-state" {
			states <- msg.Active
		}
	})
	waitActive := func(want bool) {
		t.Helper()
		for {
			if got := receive(t, loop.ctx, states); got == want {
				return
			}
		}
	}

	const (
		rounds          = 8
		packetsPerRound = 80
		frameDuration   = 16 * time.Millisecond
		frameTicks      = uint32(1440) // 16ms * 90000Hz
	)
	// Single small H.265 NAL (< MTU) produces exactly 1 RTP packet per sample.
	nal := make([]byte, 128)
	copy(nal, []byte{0, 0, 0, 1, 0x02, 0x01})

	var (
		track          *webrtc.TrackRemote
		havePrev       bool
		prevSeq        uint16
		prevTS         uint32
		initialSSRC    webrtc.SSRC
		gotFirstPacket bool
	)

	for round := 1; round <= rounds; round++ {
		if err := phone.control.SendText(`{"type":"screen","action":"start"}`); err != nil {
			t.Fatal(err)
		}
		waitActive(true)

		// Emit frames after start so the first round also triggers OnTrack.
		sendDone := make(chan struct{})
		go func() {
			defer close(sendDone)
			for i := 0; i < packetsPerRound; i++ {
				fake.emit(domain.ScreenSample{
					Data:     nal,
					Duration: frameDuration,
					Keyframe: i == 0,
				})
				time.Sleep(250 * time.Microsecond)
			}
		}()

		if track == nil {
			track = receive(t, loop.ctx, tracks)
			initialSSRC = track.SSRC()
		} else if track.SSRC() != initialSSRC {
			t.Fatalf("round %d: expected same SSRC %d, got %d", round, initialSSRC, track.SSRC())
		}

		if err := track.SetReadDeadline(time.Now().Add(1500 * time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		received := 0
		var readErr error
		for received < packetsPerRound {
			pkt, _, err := track.ReadRTP()
			if err != nil {
				readErr = err
				break
			}
			received++
			if !gotFirstPacket {
				gotFirstPacket = true
				prevSeq = pkt.SequenceNumber
				prevTS = pkt.Timestamp
				havePrev = true
				continue
			}
			if havePrev {
				wantSeq := prevSeq + 1
				if pkt.SequenceNumber != wantSeq {
					t.Errorf("round %d pkt %d: RTP SequenceNumber jump: got %d, want %d (prev=%d)",
						round, received, pkt.SequenceNumber, wantSeq, prevSeq)
				}
				tsDelta := pkt.Timestamp - prevTS
				if tsDelta != frameTicks {
					t.Errorf("round %d pkt %d: RTP Timestamp delta=%d, want %d (prev=%d cur=%d)",
						round, received, tsDelta, frameTicks, prevTS, pkt.Timestamp)
				}
			}
			prevSeq = pkt.SequenceNumber
			prevTS = pkt.Timestamp
		}
		<-sendDone

		if received != packetsPerRound {
			t.Fatalf("round %d: received %d/%d RTP packets (readErr=%v)", round, received, packetsPerRound, readErr)
		}

		if err := phone.control.SendText(`{"type":"screen","action":"stop"}`); err != nil {
			t.Fatal(err)
		}
		waitActive(false)
	}
}
