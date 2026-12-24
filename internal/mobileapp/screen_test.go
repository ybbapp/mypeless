package mobileapp

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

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
	if _, ok := v.Find("看桌面"); ok {
		t.Fatal("unsupported host")
	}
	h := v.bounds("触控板").H
	v.message(availableScreen)
	v.click("看桌面")
	if msg := v.last(); msg.Action != "start" || msg.Zoom != 2.2 || msg.Follow == nil || !*msg.Follow {
		t.Fatal(msg)
	}
	area, pad := v.bounds("桌面画面"), v.bounds("触控板")
	if pad.H < 70 || pad.H >= h || area.Y+area.H > pad.Y {
		t.Fatal(area, pad, h)
	}
	v.message(`{"type":"screen-state","available":true,"permission":true,"active":true,"width":1280,"height":720,"fps":24,"tier":2,"codec":"hevc","zoom":2.2,"follow":true}`)
	if state := v.remote.desktop.state; !state.Active || state.Codec != "hevc" || state.Width != 1280 || state.Height != 720 || state.FPS != 24 || state.Tier != 2 || state.Zoom != 2.2 || !state.Follow {
		t.Fatal(state)
	}
	for _, z := range []string{"2.2×", "3×", "4×"} {
		v.click(z)
	}
	if msg := v.last(); msg.Action != "zoom" || msg.Zoom != 1.6 || msg.Follow == nil || !*msg.Follow {
		t.Fatal(msg)
	}
	v.click("缩放")
	if msg := v.last(); msg.Action != "zoom" || msg.Zoom != 1 || msg.Follow == nil || *msg.Follow {
		t.Fatal(msg)
	}
	v.click("缩放")
	if msg := v.last(); msg.Action != "zoom" || msg.Zoom != 1.6 || msg.Follow == nil || !*msg.Follow {
		t.Fatal(msg)
	}
	v.message(`{"type":"caption","phase":"listening","partialText":"实时字幕"}`)
	v.Advance(200 * time.Millisecond)
	if v.bounds("触控板").H != pad.H {
		t.Fatal("caption changed pad height")
	}
	v.click("全屏")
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
	v.click("退出全屏")
	v.Resize(844, 390)
	v.Frame()
	v.bounds("退出全屏")
	v.Resize(390, 844)
	v.Frame()
	v.click("关闭桌面")
	if v.last().Action != "stop" || v.remote.desktop.open {
		t.Fatal(v.last())
	}
}

func TestScreenErrorRetry(t *testing.T) {
	v := render(t, nil)
	v.message(availableScreen)
	v.click("看桌面")
	for _, code := range []string{"screen_permission_required", "screen_unavailable"} {
		v.message(`{"type":"remote-error","code":"` + code + `"}`)
		if !strings.Contains(v.remote.desktop.notice, "录制") || v.remote.status != "" {
			t.Fatal(v.Texts())
		}
		v.click("重试")
		if v.last().Action != "start" || v.remote.desktop.notice != "" {
			t.Fatal(v.last())
		}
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
			view.click("看桌面")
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

	// Simulate packet gap (seq 1 -> seq 3) with timestamp advancing past
	// SampleBuilder's 120ms (10800 ticks) NACK wait window: feed must drop the
	// broken P-frame, set needKey, signal immediate keyframe request, and only
	// resume pushing once a clean IDR arrives.
	f := newScreenFeed()
	f.builder = screenBuilder(false)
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
	// Push fresh IDR + next packet (SampleBuilder buffers 1 packet ahead to
	// confirm sample boundaries) -> clears needKey and queues cleanly.
	f.push(&rtp.Packet{Header: rtp.Header{SequenceNumber: 5, Timestamp: 23000, Marker: true}, Payload: []byte{0x65, 4}}, false)
	f.push(&rtp.Packet{Header: rtp.Header{SequenceNumber: 6, Timestamp: 26000, Marker: true}, Payload: []byte{0x41, 5}}, false)
	if f.needKey.Load() || len(f.frames) != 1 {
		t.Fatalf("expected recovery on IDR: needKey=%v queued=%d", f.needKey.Load(), len(f.frames))
	}
}
