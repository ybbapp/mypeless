package mobileapp

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/native"
	"github.com/egoist/mygo/ui"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

func TestScreenOffer(t *testing.T) {
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	if err := new(client).reserveScreen(pc); err != nil {
		t.Fatal(err)
	}
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	s := offer.SDP
	if !strings.Contains(s, "m=video") || !strings.Contains(s, "a=recvonly") || strings.Index(s, "H265/") < 0 || strings.Index(s, "H264/") < strings.Index(s, "H265/") || strings.Contains(s, "VP8/") {
		t.Fatal(s)
	}
}

func TestScreenControls(t *testing.T) {
	for _, test := range []struct {
		msg  command
		want string
	}{
		{command{Type: "screen", Action: "keyframe"}, `{"type":"screen","action":"keyframe"}`},
		{command{Type: "screen", Action: "stop"}, `{"type":"screen","action":"stop"}`},
		{command{Type: "screen-stats", screenStats: &screenStats{FPS: 12, Width: 720}}, `{"fps":12,"dropped":0,"rttMs":0,"width":720,"height":0,"type":"screen-stats"}`},
	} {
		ch, data := test.msg.encode()
		if ch != "control" || string(data) != test.want {
			t.Fatal(ch, string(data))
		}
	}
}

const availableScreen = `{"type":"screen-state","active":false,"available":true,"permission":true,"zoom":1}`

func TestScreenSplit(t *testing.T) {
	v := render(t, nil)
	if _, ok := v.Find("进入桌面模式"); ok {
		t.Fatal("unsupported host")
	}
	v.bounds("触控板")
	// Receiving availableScreen auto-opens pure screen mode directly (no half-screen preview).
	v.message(availableScreen)
	if !v.remote.desktop.open {
		t.Fatal("expected availableScreen to auto-open pure screen mode")
	}
	if msg := v.last(); msg.Action != "start" || msg.Zoom != 1 || msg.Follow == nil || *msg.Follow {
		t.Fatal(msg)
	}
	v.bounds("桌面画面")
	if _, ok := v.Find("触控板"); ok {
		t.Fatal("pure screen mode must not show fixed traditional trackpad")
	}
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":1280,"height":720,"fps":24,"tier":2,"codec":"hevc","zoom":2.2,"follow":true}`)
	if state := v.remote.desktop.state; !state.Active || state.Codec != "hevc" || state.Width != 1280 || state.Height != 720 || state.FPS != 24 || state.Tier != 2 || state.Zoom != 2.2 || !state.Follow {
		t.Fatal(state)
	}
	v.messages = nil
	// Phone auto-entered comfort fit zoom when 1280x720 frame arrived.
	for _, z := range []string{"适应", "1.6×", "2.2×", "3×", "4×"} {
		v.click(z)
	}
	wantFit := v.remote.desktop.fitScreenZoomLevel()
	if v.remote.desktop.viewScale != wantFit || !v.remote.desktop.viewFitMode || v.remote.prefs.ScreenZoomCustom || !v.remote.desktop.followCursor || v.remote.desktop.zoom > 1.01 || len(v.messages) != 0 {
		t.Fatalf("expected full cycle back to fit (%g) without remote zoom: scale=%g fitMode=%v custom=%v follow=%v zoom=%g msgs=%+v", wantFit, v.remote.desktop.viewScale, v.remote.desktop.viewFitMode, v.remote.prefs.ScreenZoomCustom, v.remote.desktop.followCursor, v.remote.desktop.zoom, v.messages)
	}
	v.click("适应")
	if v.remote.desktop.viewScale != 1.6 || !v.remote.prefs.ScreenZoomCustom || !v.remote.desktop.followCursor || v.remote.desktop.zoom > 1.01 || len(v.messages) != 0 {
		t.Fatalf("expected local cycle to 1.6x without remote zoom: scale=%g custom=%v follow=%v zoom=%g msgs=%+v", v.remote.desktop.viewScale, v.remote.prefs.ScreenZoomCustom, v.remote.desktop.followCursor, v.remote.desktop.zoom, v.messages)
	}
	v.click("还原")
	if v.remote.desktop.viewScale != 1 || v.remote.desktop.followCursor || len(v.messages) != 0 {
		t.Fatalf("expected local toggle off to 1x without remote zoom: scale=%g follow=%v msgs=%+v", v.remote.desktop.viewScale, v.remote.desktop.followCursor, v.messages)
	}
	v.click("缩放")
	if v.remote.desktop.viewScale != 1.6 || !v.remote.desktop.followCursor || len(v.messages) != 0 {
		t.Fatalf("expected local toggle on to 1.6x without remote zoom: scale=%g follow=%v msgs=%+v", v.remote.desktop.viewScale, v.remote.desktop.followCursor, v.messages)
	}
	v.message(`{"type":"caption","phase":"listening","partialText":"实时字幕"}`)
	v.Advance(200 * time.Millisecond)
	v.bounds("取消听写")
	v.click("停止听写")
	if v.last().Action != "stop" {
		t.Fatal(v.last())
	}
	v.message(`{"type":"caption","phase":"idle"}`)
	v.click("回车")
	if v.last().Key != "enter" {
		t.Fatal(v.last())
	}
	v.click("展开键盘")
	v.bounds("文字")
	// Single-click `<` exits straight back to pure trackpad home (stopping video stream).
	v.click("返回触控板")
	if v.last().Action != "stop" || v.remote.desktop.open {
		t.Fatal(v.last(), v.remote.desktop.open)
	}
	v.bounds("触控板")
	if _, ok := v.Find("桌面画面"); ok {
		t.Fatal("half-screen preview must not remain after exit")
	}
}

func TestScreenErrorRetry(t *testing.T) {
	v := render(t, nil)
	v.message(availableScreen)

	// 1. Permission error gives full Mac Settings path and explicit action button.
	v.message(`{"type":"remote-error","code":"screen_permission_required"}`)
	if !strings.Contains(v.remote.desktop.notice, "系统设置 → 隐私与安全性 → 屏幕录制") || v.remote.status != "" {
		t.Fatalf("expected full Mac screen recording settings path, got %q", v.remote.desktop.notice)
	}
	v.click("我已开启，重试")
	if v.last().Action != "start" || v.remote.desktop.notice != "" {
		t.Fatal(v.last())
	}

	// 2. General unavailable error uses unified "桌面画面" terminology and does not blame lock screen.
	// With fake timer scheduling enabled, the first failure auto-retries once after ~1.2s,
	// and the second failure surfaces the error notice.
	var retryFn func()
	var retryDelay time.Duration
	v.remote.after = func(d time.Duration, fn func()) func() {
		retryDelay = d
		retryFn = fn
		return func() { retryFn = nil }
	}
	startCountBefore := 0
	for _, m := range v.messages {
		if m.Type == "screen" && m.Action == "start" {
			startCountBefore++
		}
	}
	v.message(`{"type":"remote-error","code":"screen_unavailable"}`)
	if v.remote.desktop.notice != "" || retryFn == nil || retryDelay != screenStartRetryBackoff {
		t.Fatalf("expected 1st screen_unavailable to schedule 1.2s auto retry without showing notice, got notice=%q delay=%s hasRetry=%v", v.remote.desktop.notice, retryDelay, retryFn != nil)
	}
	retryFn()
	startCountAfter := 0
	for _, m := range v.messages {
		if m.Type == "screen" && m.Action == "start" {
			startCountAfter++
		}
	}
	if startCountAfter != startCountBefore+1 {
		t.Fatalf("expected auto retry to resend screen.start once, before=%d after=%d", startCountBefore, startCountAfter)
	}
	v.message(`{"type":"remote-error","code":"screen_unavailable"}`)
	if !strings.Contains(v.remote.desktop.notice, "桌面画面") || strings.Contains(v.remote.desktop.notice, "桌面直播") || strings.Contains(v.remote.desktop.notice, "未锁屏") {
		t.Fatalf("expected unified 桌面画面 copy without blaming lock screen, got %q", v.remote.desktop.notice)
	}
	v.remote.after = nil
	v.click("重试")
	if v.last().Action != "start" || v.remote.desktop.notice != "" {
		t.Fatal(v.last())
	}

	// 3. Decoder failure avoids "解码" jargon and offers "切流畅模式重试".
	v.remote.prefs.ScreenQuality = screenQualityUltra
	v.remote.screenFailure("decoder")
	v.Frame()
	if strings.Contains(v.remote.desktop.notice, "解码") {
		t.Fatalf("decoder error must avoid engineering jargon, got %q", v.remote.desktop.notice)
	}
	v.click("切流畅模式重试")
	if v.remote.prefs.ScreenQuality != screenQualitySmooth {
		t.Fatalf("expected smooth quality preset, got %q", v.remote.prefs.ScreenQuality)
	}
	if v.last().Action != "start" || v.last().MaxEdge != 1600 || v.remote.desktop.notice != "" {
		t.Fatalf("expected smooth retry start command (maxEdge=1600), got %+v", v.last())
	}
}

func TestScreenTransportRetiredAndLegacyPrefFallsBackToWebRTC(t *testing.T) {
	// Persisted "udp_fec" from older installs must silently upgrade to "webrtc".
	decoded := decodePreferences([]byte(`{"screenTransport":"udp_fec"}`))
	if decoded.ScreenTransport != screenTransportWebRTC {
		t.Fatalf("expected legacy udp_fec preference to fall back to webrtc, got %q", decoded.ScreenTransport)
	}
	if got := normalizeScreenTransport(screenTransportUDPFEC); got != screenTransportWebRTC {
		t.Fatalf("normalizeScreenTransport(udp_fec) = %q, want webrtc", got)
	}

	v := render(t, nil)
	v.remote.loadPreferences([]byte(`{"screenTransport":"udp_fec"}`))
	if v.remote.prefs.ScreenTransport != screenTransportWebRTC {
		t.Fatalf("loadPreferences did not force udp_fec -> webrtc, got %q", v.remote.prefs.ScreenTransport)
	}
	v.message(availableScreen)
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":1280,"height":800,"fps":60,"tier":3,"codec":"hevc","zoom":2.2,"follow":true}`)

	// 1. Narrow landscape pure screen (1-col wing): NO engineering transport or quality button in HUD,
	// while BOTH zoom buttons ("还原" + "适应" on phone auto-comfort) remain preserved.
	v.Resize(667, 375)
	v.Frame()
	for _, forbidden := range []string{"WebRTC", "UDP·FEC", "屏幕传输", "桌面传输", "画质档位", "切换左右手", "收起或展开浮控"} {
		if _, ok := v.Find(forbidden); ok {
			t.Fatalf("fullscreen HUD must not expose %q", forbidden)
		}
	}
	v.bounds("还原")
	v.bounds("适应")

	// 2. Settings exposes Desktop Quality & Left-handed Desktop Controls, but NOT retired Desktop Transport.
	v.click("返回触控板")
	v.Resize(390, 1500)
	v.Frame()
	v.click("设置")
	if !v.HasText("桌面画质 · 自动") {
		t.Fatalf("expected settings to show 桌面画质 · 自动, got %v", v.Texts())
	}
	v.click("桌面画质")
	if v.remote.prefs.ScreenQuality != screenQualityHD || !v.HasText("桌面画质 · 超清") {
		t.Fatalf("expected ScreenQuality=hd after click, got pref=%q texts=%v", v.remote.prefs.ScreenQuality, v.Texts())
	}
	for _, forbidden := range []string{"桌面传输", "极速直连"} {
		if v.HasText(forbidden) {
			t.Fatalf("settings must not expose retired %q", forbidden)
		}
	}
	v.bounds("桌面左手模式 · 关")
	v.click("桌面左手模式 · 关")
	if !v.remote.prefs.FullscreenMirrorHand {
		t.Fatal("expected FullscreenMirrorHand toggled true in Settings")
	}
	v.bounds("桌面左手模式 · 开")

	// 3. Even if corrupted at runtime or server advertises udp_fec, starting desktop always requests webrtc.
	v.remote.prefs.ScreenTransport = screenTransportUDPFEC
	v.click("返回")
	v.messages = nil
	v.click("进入桌面模式")
	if msg := v.last(); msg.Type != "screen" || msg.Action != "start" || msg.Transport != screenTransportWebRTC {
		t.Fatalf("expected screen start to force transport=webrtc, got %+v", msg)
	}
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":1280,"height":800,"fps":60,"tier":3,"codec":"hevc","zoom":2.2,"follow":true,"transport":"udp_fec","udpPort":54321,"udpKey":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}`)
	v.Frame()
	if v.remote.desktop.feed != nil && v.remote.desktop.feed.udpActive.Load() {
		t.Fatal("udpActive must remain false when legacy udp_fec state is received")
	}
}

func TestScreenCleanup(t *testing.T) {
	for _, end := range []func(*app){
		(*app).disconnect,
		(*app).hideWithScreen,
		func(a *app) { a.receive(event{Type: "cluster-switch", ToHostID: "b"}) },
		func(a *app) { a.receive(event{Type: "control-state"}) },
	} {
		record := new(recorder)
		a := newApp(record, record.send)
		var msg event
		if err := json.Unmarshal([]byte(availableScreen), &msg); err != nil {
			t.Fatal(err)
		}
		a.receive(msg)
		a.startScreen()
		peer := new(client)
		a.peer = peer
		feed := newScreenFeed()
		peer.video.Store(feed)
		a.desktop.feed = feed
		end(a)
		if peer.video.Load() != nil || a.desktop.open || len(record.messages) < 2 || record.messages[1].Action != "stop" {
			t.Fatal(record.messages)
		}
		select {
		case <-feed.done:
		default:
			t.Fatal("decoder still running")
		}
	}
}

type mockDecoder struct {
	decoded chan accessUnit
	closed  chan struct{}
}

func (d mockDecoder) decode(u accessUnit) (*ui.YUVImage, error) {
	d.decoded <- u
	return &ui.YUVImage{Width: 2, Height: 2, Strides: [3]int{2, 2}, Planes: [3][]byte{{235, 235, 235, 235}, {128, 128}}}, nil
}

func (d mockDecoder) close() { close(d.closed) }

func TestScreenFrames(t *testing.T) {
	for _, hevc := range []bool{false, true} {
		f := newScreenFeed()
		f.builder = screenBuilder(hevc)
		data := []byte{0x65, 1, 2, 3}
		if hevc {
			data = []byte{0x26, 1, 2, 3}
		}
		for i := 1; i <= 2; i++ {
			f.push(&rtp.Packet{Header: rtp.Header{SequenceNumber: uint16(i), Timestamp: uint32(3000 * i), Marker: true}, Payload: data}, hevc)
		}
		d := mockDecoder{make(chan accessUnit, 1), make(chan struct{})}
		ready := make(chan struct{})
		go f.run(d, func(command) bool { return true }, func() int { return 0 }, func() { close(ready) }, func() { t.Error("decoder failure") })
		select {
		case <-ready:
			u := <-d.decoded
			if u.hevc != hevc || !bytes.Equal(u.data, append([]byte{0, 0, 0, 1}, data...)) || f.latest.Load().Width != 2 {
				t.Fatal(u)
			}
			view := render(t, nil)
			view.message(availableScreen)
			view.remote.desktop.present(f.latest.Swap(nil))
			view.Frame()
			rect := view.bounds("桌面画面")
			if px := view.Image().RGBAAt(int(rect.X+rect.W/2), int(rect.Y+rect.H/2)); px.R < 220 {
				t.Fatal("frame missing from viewport", px)
			}
		case <-time.After(time.Second):
			close(f.done)
			t.Fatal("missing frame")
		}
		close(f.done)
		<-d.closed
	}
}
func TestScreenStallRequestsKeyframe(t *testing.T) {
	feed := newScreenFeed()
	decoder := mockDecoder{closed: make(chan struct{})}
	sent := make(chan command, 4)
	go feed.run(decoder, func(msg command) bool {
		sent <- msg
		return true
	}, func() int { return 14 }, func() { t.Error("unexpected frame") }, func() { t.Error("unexpected failure") })
	defer func() { close(feed.done); <-decoder.closed }()
	for _, kind := range []string{"screen-stats", "screen"} {
		select {
		case msg := <-sent:
			if msg.Type != kind {
				t.Fatal(msg)
			}
			if kind == "screen-stats" && (msg.screenStats == nil || msg.RTT != 14 || msg.FPS != 0) {
				t.Fatal(msg)
			}
			if kind == "screen" && msg.Action != "keyframe" {
				t.Fatal(msg)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("no feedback", kind)
		}
	}
}

func TestScreenFeedKeyframeGatingOnDrop(t *testing.T) {
	// Verify isKeyframeAccessUnit detects H.264 IDR (type 5) and HEVC IRAP (16..21)
	// and rejects non-keyframe P-frames.
	h264IDR := []byte{0, 0, 0, 1, 0x67, 1, 0, 0, 0, 1, 0x65, 2}
	h264P := []byte{0, 0, 0, 1, 0x41, 2}
	hevcIDR := []byte{0, 0, 0, 1, 0x40, 1, 0, 0, 0, 1, 0x26, 1, 2}
	hevcP := []byte{0, 0, 0, 1, 0x02, 1, 2}
	if !isKeyframeAccessUnit(h264IDR, false) || isKeyframeAccessUnit(h264P, false) {
		t.Fatal("H.264 keyframe detection failed")
	}
	if !isKeyframeAccessUnit(hevcIDR, true) || isKeyframeAccessUnit(hevcP, true) {
		t.Fatal("HEVC keyframe detection failed")
	}

	// Simulate packet gap (seq 1 -> seq 3) with timestamp advancing past the
	// 35ms (3150 ticks) reorder window: feed must drop the broken P-frame, set
	// needKey, signal immediate keyframe request, and only resume pushing once
	// a clean IDR arrives.
	f := newScreenFeed()
	f.builder = screenBuilder(false, f.onRTPDrop)
	f.push(&rtp.Packet{Header: rtp.Header{SequenceNumber: 1, Timestamp: 3000, Marker: true}, Payload: []byte{0x65, 1}}, false)
	f.push(&rtp.Packet{Header: rtp.Header{SequenceNumber: 3, Timestamp: 6000, Marker: true}, Payload: []byte{0x41, 2}}, false)
	f.push(&rtp.Packet{Header: rtp.Header{SequenceNumber: 4, Timestamp: 20000, Marker: true}, Payload: []byte{0x41, 3}}, false)
	if !f.needKey.Load() {
		t.Fatal("expected needKey set after RTP drop on P-frame")
	}
	select {
	case <-f.keyReq:
	default:
		t.Fatal("expected immediate keyReq signal on drop")
	}
	// Drain initial IDR; the two corrupted/post-drop P-frames must NOT be queued.
	if len(f.frames) != 1 {
		t.Fatalf("expected only initial IDR queued (broken P-frames dropped), got %d", len(f.frames))
	}
	<-f.frames
	// Push fresh IDR alone (zero-wait assembler emits immediately on Marker=1
	// without waiting for the next frame's first packet!).
	f.push(&rtp.Packet{Header: rtp.Header{SequenceNumber: 5, Timestamp: 23000, Marker: true}, Payload: []byte{0x65, 4}}, false)
	if f.needKey.Load() || len(f.frames) != 1 {
		t.Fatalf("expected immediate zero-wait recovery on IDR: needKey=%v queued=%d", f.needKey.Load(), len(f.frames))
	}
}

type failingScreenTexture struct {
	calls atomic.Int32
}

func (t *failingScreenTexture) Decode(_ *native.Texture, _ *native.Buffer, _ int, _ bool, _, _ int) int64 {
	t.calls.Add(1)
	return -1
}

type scriptedDecoder struct {
	closed chan struct{}
	calls  atomic.Int32
	failN  int32
}

func (d *scriptedDecoder) decode(unit accessUnit) (*ui.YUVImage, error) {
	if d.calls.Add(1) <= d.failN {
		return nil, errors.New("decode failed")
	}
	return &ui.YUVImage{Format: ui.NV12, Width: 2, Height: 2}, nil
}

func (d *scriptedDecoder) close() { close(d.closed) }

func TestScreenTextureFailureDowngradesMain10AndFallsBackToNV12(t *testing.T) {
	f := newScreenFeed()
	f.caps = mobileVideoCaps{ZeroCopy: true, MaxRefreshHz: 120, HEVCMain10: true}
	texDec := &failingScreenTexture{}
	f.textureDecoder = texDec
	f.texture = native.NewTexture()
	f.texturePool = make(chan *native.Buffer, 2)
	f.texturePool <- native.NewBuffer(64)
	f.texturePool <- native.NewBuffer(64)

	var texVisible atomic.Bool
	texVisible.Store(true)
	f.setTextureVisible = func(visible bool) { texVisible.Store(visible) }

	dec := &scriptedDecoder{closed: make(chan struct{}), failN: 1}
	sent := make(chan command, 16)
	woke := make(chan struct{}, 4)
	failed := make(chan struct{}, 1)
	go f.run(dec, func(c command) bool {
		sent <- c
		return true
	}, func() int { return 10 }, func() {
		select {
		case woke <- struct{}{}:
		default:
		}
	}, func() {
		select {
		case failed <- struct{}{}:
		default:
		}
	})
	defer func() { close(f.done); <-dec.closed }()

	hevcIDR := []byte{0, 0, 0, 1, 0x40, 1, 0, 0, 0, 1, 0x26, 1, 2}
	for range 4 {
		f.frames <- accessUnit{data: hevcIDR, hevc: true, width: 1280, height: 720}
	}

	deadline := time.After(2 * time.Second)
	gotWake := false
	for !gotWake {
		select {
		case <-failed:
			t.Fatal("expected fallback to NV12 decoder instead of hard failure")
		case <-woke:
			gotWake = true
		case <-deadline:
			t.Fatal("timed out waiting for NV12 fallback frame")
		}
	}

	sawMain10Off := false
	sawZeroCopyOff := false
	for !sawMain10Off || !sawZeroCopyOff {
		select {
		case msg := <-sent:
			if msg.Type == "screen-stats" && msg.screenStats != nil {
				if !msg.HEVCMain10 {
					sawMain10Off = true
				}
				if !msg.ZeroCopy {
					sawZeroCopyOff = true
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for screen-stats updates: main10Off=%v zeroCopyOff=%v", sawMain10Off, sawZeroCopyOff)
		}
	}
	if texVisible.Load() {
		t.Fatal("expected texture overlay to be hidden after fallback to NV12 bitmap")
	}
	if texDec.calls.Load() != 3 {
		t.Fatalf("expected zero-copy texture disabled after 3 hard failures, got %d calls", texDec.calls.Load())
	}
}

func TestStartScreenSeedsFeedDimensions(t *testing.T) {
	f := newScreenFeed()
	f.seedDimensions(screenState{Width: 1600, Height: 900, Active: false})
	got := f.dimensions.Load()
	if got == nil || got.Width != 1600 || got.Height != 900 {
		t.Fatalf("expected seeded dimensions 1600x900, got %+v", got)
	}
	empty := newScreenFeed()
	empty.seedDimensions(screenState{Width: 0, Height: 0})
	if empty.dimensions.Load() != nil {
		t.Fatalf("expected zero dimensions not to seed feed, got %+v", empty.dimensions.Load())
	}
}

func TestScreenStreamKotlinHardeningInvariants(t *testing.T) {
	srcBytes, err := os.ReadFile("android/ScreenStream.kt")
	if err != nil {
		t.Fatalf("read ScreenStream.kt: %v", err)
	}
	src := string(srcBytes)
	required := []string{
		"HEVCProfileMain10",
		"Build.VERSION_CODES.R",
		"configuration = byteArrayOf()",
		"configuredWidth = 0",
		"configuredHeight = 0",
		"INFO_OUTPUT_BUFFERS_CHANGED",
		"MediaCodec.CodecException",
		"diagnosticInfo",
		"codec == null && (w !in 1..MAX_DIM || h !in 1..MAX_DIM)",
		"ScreenStreamColor.candidateColorFormats",
		"ScreenStreamColor.copyRawBufferToNV12",
		"ScreenStreamColor.sampleNV12",
		"ScreenStreamColor.chooseFallbackDecoderName",
		"ScreenStream: first frame",
		"UV_ZERO_FALLBACK_FRAMES",
		"DECODE_DROPPED = -1L",
		"DRAIN_WAIT_US",
		"INPUT_RETRY_TIMEOUT_US",
		"drainOutput(decoder, info, 0L, output)",
		"if (codec !== decoder) return 0L",
		"INPUT_DROP_LOG_INTERVAL_NS",
		"return DECODE_DROPPED",
		"hintNV12 = outputColorFormat == ScreenStreamColor.COLOR_FORMAT_YUV420_SEMI_PLANAR",
	}
	for _, needle := range required {
		if !strings.Contains(src, needle) {
			t.Errorf("ScreenStream.kt missing required hardening guard %q", needle)
		}
	}
}

type dropInjectingDecoder struct {
	closed    chan struct{}
	dropNext  atomic.Bool
	dropAll   atomic.Bool
	decodedCh chan []byte
}

func (d *dropInjectingDecoder) decode(unit accessUnit) (*ui.YUVImage, error) {
	if d.dropAll.Load() || d.dropNext.CompareAndSwap(true, false) {
		return nil, errFrameDropped
	}
	cp := append([]byte(nil), unit.data...)
	select {
	case d.decodedCh <- cp:
	default:
	}
	return &ui.YUVImage{Format: ui.NV12, Width: 2, Height: 2}, nil
}

func (d *dropInjectingDecoder) close() { close(d.closed) }

func TestScreenFeedErrFrameDroppedGatesUntilKeyframeWithoutFatalFailure(t *testing.T) {
	f := newScreenFeed()
	f.tickInterval = 500 * time.Millisecond
	dec := &dropInjectingDecoder{
		closed:    make(chan struct{}),
		decodedCh: make(chan []byte, 8),
	}
	keyReqs := make(chan struct{}, 8)
	woke := make(chan struct{}, 8)
	failed := make(chan struct{}, 1)
	go f.run(dec, func(c command) bool {
		if c.Type == "screen" && c.Action == "keyframe" {
			select {
			case keyReqs <- struct{}{}:
			default:
			}
		}
		return true
	}, func() int { return 5 }, func() {
		select {
		case woke <- struct{}{}:
		default:
		}
	}, func() {
		select {
		case failed <- struct{}{}:
		default:
		}
	})
	defer func() { close(f.done); <-dec.closed }()

	pFrame := []byte{0, 0, 0, 1, 0x02, 0x01} // HEVC non-IRAP P-frame
	idrFrame := []byte{0, 0, 0, 1, 0x40, 0x01, 0, 0, 0, 1, 0x26, 0x01}

	// Trigger input-side drop on P-frame.
	dec.dropNext.Store(true)
	f.frames <- accessUnit{data: pFrame, hevc: true, width: 1920, height: 1080}

	select {
	case <-keyReqs:
	case <-time.After(time.Second):
		t.Fatal("expected immediate PLI keyframe request on errFrameDropped")
	}
	if !f.needKey.Load() {
		t.Fatal("expected needKey=true after errFrameDropped")
	}
	if got := f.dropped.Load(); got != 1 {
		t.Fatalf("dropped = %d, want 1", got)
	}

	// Subsequent P-frames must be gated before reaching decoder.decode.
	for range 3 {
		f.frames <- accessUnit{data: pFrame, hevc: true, width: 1920, height: 1080}
	}
	// Send fresh IDR to clear gate and resume decoding.
	f.frames <- accessUnit{data: idrFrame, hevc: true, width: 1920, height: 1080}

	select {
	case got := <-dec.decodedCh:
		if !isKeyframeAccessUnit(got, true) {
			t.Fatalf("expected only IDR to reach decoder after drop, got %x", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for IDR to resume decoding")
	}
	select {
	case <-woke:
	case <-time.After(time.Second):
		t.Fatal("expected wake after IDR decoded")
	}
	if f.needKey.Load() {
		t.Fatal("expected needKey=false after IDR resumed decoding")
	}
	if got := f.needKeyGated.Load(); got != 3 {
		t.Fatalf("needKeyGated = %d, want 3", got)
	}

	// Repeated errFrameDropped (>10 fatal threshold) must NOT trigger fatal failure.
	dec.dropAll.Store(true)
	for range 12 {
		f.frames <- accessUnit{data: idrFrame, hevc: true, width: 1920, height: 1080}
	}
	time.Sleep(30 * time.Millisecond)
	select {
	case <-failed:
		t.Fatal("errFrameDropped must never trigger fatal decoder failure")
	default:
	}
	if got := f.dropped.Load(); got != 13 {
		t.Fatalf("dropped = %d, want 13", got)
	}
	if !f.needKey.Load() {
		t.Fatal("expected needKey=true after repeated errFrameDropped")
	}
}

type zeroAndFrameScreenTexture struct {
	results []int64
	idx     atomic.Int32
	doneCh  chan struct{}
}

func (z *zeroAndFrameScreenTexture) Decode(_ *native.Texture, _ *native.Buffer, _ int, _ bool, _, _ int) int64 {
	i := int(z.idx.Add(1)) - 1
	if i >= len(z.results) {
		return (1280 << 32) | 800
	}
	res := z.results[i]
	if i == len(z.results)-1 && z.doneCh != nil {
		select {
		case <-z.doneCh:
		default:
			close(z.doneCh)
		}
	}
	return res
}

func TestZeroCopyResultZeroDoesNotFallbackToNV12OrFlickerTexture(t *testing.T) {
	f := newScreenFeed()
	f.caps = mobileVideoCaps{ZeroCopy: true, MaxRefreshHz: 120}
	doneCh := make(chan struct{})
	// Interleave parameter-set / buffering frames (result == 0) with valid decoded frames.
	texDec := &zeroAndFrameScreenTexture{
		results: []int64{0, (1280 << 32) | 800, 0, 0, (1280 << 32) | 800},
		doneCh:  doneCh,
	}
	f.textureDecoder = texDec
	f.texture = native.NewTexture()
	f.texturePool = make(chan *native.Buffer, 2)
	f.texturePool <- native.NewBuffer(64)
	f.texturePool <- native.NewBuffer(64)

	var hideCalls atomic.Int32
	f.setTextureVisible = func(visible bool) {
		if !visible {
			hideCalls.Add(1)
		}
	}

	dec := &scriptedDecoder{closed: make(chan struct{})}
	go f.run(dec, func(command) bool { return true }, func() int { return 5 }, func() {
		t.Error("NV12 wake must never fire when zero-copy returns result==0")
	}, func() {
		t.Error("unexpected hard failure")
	})
	defer func() { close(f.done); <-dec.closed }()

	unit := accessUnit{data: []byte{0, 0, 0, 1, 0x67, 1, 2}, hevc: false, width: 1280, height: 800}
	for range 5 {
		f.frames <- unit
	}

	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for zero-copy sequence")
	}
	// Give the run loop a brief tick to finish processing the final unit.
	time.Sleep(20 * time.Millisecond)

	if dec.calls.Load() != 0 {
		t.Fatalf("expected 0 NV12 fallback decode calls when zero-copy returns result==0, got %d", dec.calls.Load())
	}
	if hideCalls.Load() != 0 {
		t.Fatalf("expected setTextureVisible(false) never called while zero-copy is active, got %d", hideCalls.Load())
	}
	if f.textureDisabled {
		t.Fatal("expected textureDisabled to remain false on result==0 frames")
	}
}

type stallingDecoder struct {
	closed     chan struct{}
	firstFrame atomic.Bool
	emitNil    atomic.Bool
}

func (d *stallingDecoder) decode(unit accessUnit) (*ui.YUVImage, error) {
	if d.emitNil.Load() {
		return nil, nil
	}
	d.firstFrame.Store(true)
	return &ui.YUVImage{Format: ui.NV12, Width: 2, Height: 2}, nil
}

func (d *stallingDecoder) close() { close(d.closed) }

func TestScreenWatchdogStaticVsRealStalls(t *testing.T) {
	t.Run("first frame never arrives fails after 9 ticks", func(t *testing.T) {
		f := newScreenFeed()
		f.tickInterval = 12 * time.Millisecond
		dec := &stallingDecoder{closed: make(chan struct{})}
		failed := make(chan struct{}, 1)
		var ticks atomic.Int32
		go f.run(dec, func(c command) bool {
			if c.Type == "screen-stats" {
				ticks.Add(1)
			}
			return true
		}, func() int { return 5 }, func() {}, func() {
			close(failed)
		})
		defer func() { close(f.done); <-dec.closed }()
		select {
		case <-failed:
			if got := ticks.Load(); got != 9 {
				t.Fatalf("expected first-frame timeout after 9 ticks, got %d", got)
			}
		case <-time.After(time.Second):
			t.Fatal("expected failure when first frame never arrives")
		}
	})

	t.Run("static screen after first frame does not fail", func(t *testing.T) {
		f := newScreenFeed()
		f.tickInterval = 12 * time.Millisecond
		dec := &stallingDecoder{closed: make(chan struct{})}
		woke := make(chan struct{}, 1)
		failed := make(chan struct{}, 1)
		go f.run(dec, func(command) bool { return true }, func() int { return 5 }, func() {
			select {
			case woke <- struct{}{}:
			default:
			}
		}, func() {
			select {
			case failed <- struct{}{}:
			default:
			}
		})
		defer func() { close(f.done); <-dec.closed }()

		f.frames <- accessUnit{data: []byte{0, 0, 0, 1, 0x65, 1}, hevc: false, width: 2, height: 2}
		select {
		case <-woke:
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for initial frame")
		}
		// Wait >10 ticks with 0 new packets (simulating a static lock screen >6s).
		select {
		case <-failed:
			t.Fatal("static screen after first frame must not trigger decoder failure")
		case <-time.After(140 * time.Millisecond):
		}
	})

	t.Run("incoming packets with zero decoder output fails after 6 ticks", func(t *testing.T) {
		f := newScreenFeed()
		f.tickInterval = 12 * time.Millisecond
		dec := &stallingDecoder{closed: make(chan struct{})}
		woke := make(chan struct{}, 1)
		failed := make(chan struct{}, 1)
		go f.run(dec, func(command) bool { return true }, func() int { return 5 }, func() {
			select {
			case woke <- struct{}{}:
			default:
			}
		}, func() {
			select {
			case failed <- struct{}{}:
			default:
			}
		})
		defer func() { close(f.done); <-dec.closed }()

		// Deliver valid first frame.
		f.frames <- accessUnit{data: []byte{0, 0, 0, 1, 0x65, 1}, hevc: false, width: 2, height: 2}
		select {
		case <-woke:
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for initial frame")
		}
		// Now keep sending packets every tick while decoder returns (nil, nil).
		dec.emitNil.Store(true)
		stopFeed := make(chan struct{})
		defer close(stopFeed)
		go func() {
			tk := time.NewTicker(6 * time.Millisecond)
			defer tk.Stop()
			for {
				select {
				case <-stopFeed:
					return
				case <-tk.C:
					select {
					case f.frames <- accessUnit{data: []byte{0, 0, 0, 1, 0x41, 2}, hevc: false, width: 2, height: 2}:
					default:
					}
				}
			}
		}()
		select {
		case <-failed:
		case <-time.After(time.Second):
			t.Fatal("expected failure when packets arrive with zero decoder output")
		}
	})
}

func TestFirstConnectAwaitingControlStateAndManualQualityFlag(t *testing.T) {
	v := render(t, func(a *app) {
		a.desktop.awaitingControlState = true
	})
	v.message(availableScreen)
	if v.remote.desktop.open {
		t.Fatal("expected screen-state before control-state not to auto-open while awaitingControlState")
	}
	v.message(`{"type":"control-state","isController":false}`)
	if v.remote.desktop.open {
		t.Fatal("expected non-controller control-state not to auto-open")
	}
	v.message(`{"type":"control-state","isController":true}`)
	if !v.remote.desktop.open {
		t.Fatal("expected controller control-state to trigger auto-open")
	}
	start := v.last()
	if start.Action != "start" || start.ManualQuality == nil || *start.ManualQuality {
		t.Fatalf("expected auto quality start to send manualQuality=false, got %+v", start)
	}

	// Explicit preset sends manualQuality=true.
	v.remote.prefs.ScreenQuality = screenQualityHD
	v.remote.startScreen()
	hdStart := v.last()
	if hdStart.Action != "start" || hdStart.ManualQuality == nil || !*hdStart.ManualQuality {
		t.Fatalf("expected HD preset start to send manualQuality=true, got %+v", hdStart)
	}

	// screen_not_ready retries once and resets autoOpened on terminal failure;
	// foreground resume re-opens cleanly unless user explicitly exited home.
	var retryFn func()
	v.remote.after = func(_ time.Duration, fn func()) func() {
		retryFn = fn
		return func() { retryFn = nil }
	}
	v.message(`{"type":"remote-error","code":"screen_not_ready"}`)
	if retryFn == nil || v.remote.desktop.notice != "" {
		t.Fatalf("expected screen_not_ready to trigger retry, notice=%q hasRetry=%v", v.remote.desktop.notice, retryFn != nil)
	}
	retryFn()
	v.message(`{"type":"remote-error","code":"screen_not_ready"}`)
	if v.remote.desktop.notice == "" || v.remote.desktop.autoOpened {
		t.Fatalf("expected 2nd screen_not_ready to fail and reset autoOpened, notice=%q autoOpened=%v", v.remote.desktop.notice, v.remote.desktop.autoOpened)
	}
	v.remote.resetAutoOpenOnForeground()
	if v.remote.desktop.notice != "" || !v.remote.desktop.open {
		t.Fatalf("expected foreground resume to recover from failed screen start, open=%v notice=%q", v.remote.desktop.open, v.remote.desktop.notice)
	}
}

func TestScreenStallDiagnosticsAndStreamTimeoutClassification(t *testing.T) {
	if got := classifyScreenStallCode(0, 0); got != "stream_timeout" {
		t.Fatalf("classifyScreenStallCode(0, 0) = %q, want stream_timeout", got)
	}
	if got := classifyScreenStallCode(1, 0); got != "decoder" {
		t.Fatalf("classifyScreenStallCode(1, 0) = %q, want decoder", got)
	}
	if got := classifyScreenStallCode(0, 1); got != "decoder" {
		t.Fatalf("classifyScreenStallCode(0, 1) = %q, want decoder", got)
	}

	f := newScreenFeed()
	f.builder = screenBuilder(false, f.onRTPDrop)
	f.push(&rtp.Packet{Header: rtp.Header{SequenceNumber: 1, Timestamp: 3000, Marker: true}, Payload: []byte{0x65, 1, 2}}, false)
	// Sequence gap triggers RTP drop -> needKey=true; subsequent P-frame gets gated.
	f.push(&rtp.Packet{Header: rtp.Header{SequenceNumber: 3, Timestamp: 6000, Marker: true}, Payload: []byte{0x41, 3}}, false)
	f.push(&rtp.Packet{Header: rtp.Header{SequenceNumber: 4, Timestamp: 20000, Marker: true}, Payload: []byte{0x41, 4}}, false)
	f.recordTrackReadErr(io.EOF)
	if got := f.lastTrackReadErr(); got != "" {
		t.Fatalf("EOF must not be recorded as trackReadErr, got %q", got)
	}
	f.recordTrackReadErr(errors.New("udp read closed"))
	if got := f.lastTrackReadErr(); got != "udp read closed" {
		t.Fatalf("trackReadErr = %q, want %q", got, "udp read closed")
	}

	if got := f.rtpPackets.Load(); got != 3 {
		t.Fatalf("rtpPackets = %d, want 3", got)
	}
	if got := f.rtpBytes.Load(); got != 7 {
		t.Fatalf("rtpBytes = %d, want 7", got)
	}
	if got := f.rtpDrops.Load(); got < 1 {
		t.Fatalf("rtpDrops = %d, want >= 1", got)
	}
	if got := f.assemblerPops.Load(); got < 1 {
		t.Fatalf("assemblerPops = %d, want >= 1", got)
	}
	if got := f.needKeyGated.Load(); got < 1 {
		t.Fatalf("needKeyGated = %d, want >= 1", got)
	}

	// Verify first-frame stall with units=0 and failures=0 reports stream_timeout
	// and includes RTP counters, trackReadErr, and ICE pair summary in the log.
	stallFeed := newScreenFeed()
	stallFeed.tickInterval = 10 * time.Millisecond
	stallFeed.rtpPackets.Store(12)
	stallFeed.rtpBytes.Store(14400)
	stallFeed.rtpDrops.Store(3)
	stallFeed.assemblerPops.Store(2)
	stallFeed.needKeyGated.Store(1)
	stallFeed.recordTrackReadErr(errors.New("dtls closed"))
	stallFeed.icePairSummary = func() string {
		return formatICEPairSummary(icePairInfo{
			Available:  true,
			LocalIP:    "10.1.0.99",
			LocalPort:  50000,
			LocalType:  "host",
			RemoteIP:   "10.1.0.209",
			RemotePort: 50001,
			RemoteType: "host",
			Protocol:   "UDP",
		})
	}

	var logBuf bytes.Buffer
	prevWriter := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(prevWriter)

	gotCode := make(chan string, 1)
	stallFeed.onStallFail = func(code string) { gotCode <- code }
	dec := &stallingDecoder{closed: make(chan struct{})}
	go stallFeed.run(dec, func(command) bool { return true }, func() int { return 5 }, func() {}, func() {
		gotCode <- "legacy_failed"
	})
	defer func() { close(stallFeed.done); <-dec.closed }()

	select {
	case code := <-gotCode:
		if code != "stream_timeout" {
			t.Fatalf("stall failure code = %q, want stream_timeout", code)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for stream_timeout stall failure")
	}

	logLine := logBuf.String()
	for _, want := range []string{
		"code=stream_timeout",
		"rtpPackets=12",
		"rtpBytes=14400",
		"rtpDrops=3",
		"assemblerPops=2",
		"needKeyGated=1",
		`trackReadErr="dtls closed"`,
		"local=10.1.0.99:50000 remote=10.1.0.209:50001 pair=host/host proto=udp",
	} {
		if !strings.Contains(logLine, want) {
			t.Fatalf("stall log missing %q:\n%s", want, logLine)
		}
	}

	// Verify UI failure mapping reuses screen.unavailable copy.
	v := render(t, nil)
	v.remote.screenFailure("stream_timeout")
	if v.remote.desktop.noticeCode != "stream_timeout" {
		t.Fatalf("noticeCode = %q, want stream_timeout", v.remote.desktop.noticeCode)
	}
	if !strings.Contains(v.remote.desktop.notice, "桌面画面") {
		t.Fatalf("stream_timeout should reuse screen.unavailable copy, got %q", v.remote.desktop.notice)
	}
}

func TestFitZoomLegacyPreferencesUpgradeToFitDefault(t *testing.T) {
	decoded := decodePreferences([]byte(`{"screenZoom":2.2,"screenZoomLevel":2.2}`))
	if decoded.ScreenZoomCustom {
		t.Fatalf("expected legacy prefs without screenZoomCustom to default to fit mode, got %+v", decoded)
	}

	v := render(t, nil)
	v.Resize(390, 844)
	v.Frame()
	v.remote.loadPreferences([]byte(`{"screenZoomLevel":2.2}`))
	v.message(availableScreen)
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"cursorSep":true,"width":1920,"height":1080,"fps":60,"zoom":1,"follow":false}`)
	v.Frame()

	// Verify legacy prefs auto-enter exact comfort fit zoom for the live stage on phone.
	stage := v.bounds("桌面画面")
	wantFit := v.remote.desktop.fitScreenZoomLevelForStage(stage)
	if math.Abs(v.remote.desktop.viewScale-wantFit) > 0.01 || !v.remote.desktop.viewFitMode || v.remote.prefs.ScreenZoomCustom {
		t.Fatalf("expected legacy user default to auto-enter fit zoom %gx, got scale=%g fitMode=%v custom=%v", wantFit, v.remote.desktop.viewScale, v.remote.desktop.viewFitMode, v.remote.prefs.ScreenZoomCustom)
	}
	assertStageFullyCovered(t, v.remote.desktop.viewportFrameRect(stage), stage, "legacy upgrade fit zoom")
	v.bounds("还原")
	v.bounds("适应")
	// Explicit reset back to 1x then tapping "适应" enters comfort fit zoom (never 1.6x).
	v.click("还原")
	v.click("适应")
	if math.Abs(v.remote.desktop.viewScale-wantFit) > 0.01 || !v.remote.desktop.viewFitMode || v.remote.prefs.ScreenZoomCustom {
		t.Fatalf("expected tapping 适应 at 1x to enter fit zoom %gx, got scale=%g fitMode=%v custom=%v", wantFit, v.remote.desktop.viewScale, v.remote.desktop.viewFitMode, v.remote.prefs.ScreenZoomCustom)
	}
	if _, ok := v.Find("2.8× · 还原"); ok {
		t.Fatal("floating reset capsule must not overlay desktop menu bar")
	}

	// English locale shows "Reset" and "Fit" cleanly on the dual zoom buttons.
	v.SetLocale("en-US")
	v.Frame()
	resetBtn := v.bounds("Reset")
	fitBtn := v.bounds("Fit")
	if resetBtn.W < 40 || fitBtn.W < 40 {
		t.Fatalf("expected Reset/Fit button width >= 40, got reset=%+v fit=%+v", resetBtn, fitBtn)
	}
	v.click("Reset")
	v.Frame()
	v.bounds("Zoom")
}
