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
		{`{"type":"screen","action":"start","zoom":1,"follow":false,"cursorSep":true,"maxEdge":1920,"transport":"udp_fec"}`, "start", "udp_fec"},
		{`{"type":"screen","action":"transport","transport":"webrtc"}`, "transport", "webrtc"},
		{`{"type":"screen","action":"transport","transport":"udp_fec"}`, "transport", "udp_fec"},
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
