package mobileapp

import (
	"errors"
	"image"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ebitengine/purego"
	"github.com/egoist/mygo/native"
	"github.com/egoist/mygo/ui"
	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media/samplebuilder"
)

type screenState struct {
	Available, Permission, Active, Follow bool
	Codec                                 string
	Width, Height, FPS, Tier              int
	Zoom                                  float64
}

type screenStats struct {
	FPS     float64 `json:"fps"`
	Dropped int     `json:"dropped"`
	RTT     int     `json:"rttMs"`
	Width   int     `json:"width"`
	Height  int     `json:"height"`
}

func (peer *client) reserveScreen(pc *webrtc.PeerConnection) error {
	t, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly})
	if err != nil {
		return err
	}
	var preferred []webrtc.RTPCodecParameters
	hevcSupported := canReceiveHEVC()
	for _, mime := range []string{webrtc.MimeTypeH265, webrtc.MimeTypeH264} {
		if mime == webrtc.MimeTypeH265 && !hevcSupported {
			continue
		}
		for _, c := range t.Receiver().GetParameters().Codecs {
			if strings.EqualFold(c.MimeType, mime) && !strings.Contains(c.SDPFmtpLine, "packetization-mode=0") {
				preferred = append(preferred, c)
			}
		}
	}
	pc.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if track.ID() != "screen" || track.Kind() != webrtc.RTPCodecTypeVideo {
			return
		}
		hevc := strings.EqualFold(track.Codec().MimeType, webrtc.MimeTypeH265)
		for {
			packet, _, err := track.ReadRTP()
			if err != nil {
				return
			}
			feed := peer.video.Load()
			if feed == nil {
				continue
			}
			// Only the track reader touches the builder. Dropping the feed also
			// releases any partial access unit while the track is idle.
			if feed.builder == nil {
				feed.builder = screenBuilder(hevc)
			}
			feed.push(packet, hevc)
		}
	})
	return t.SetCodecPreferences(preferred)
}

func screenBuilder(hevc bool) *samplebuilder.SampleBuilder {
	var unpack rtp.Depacketizer = &codecs.H264Packet{}
	if hevc {
		unpack = &codecs.H265Depacketizer{}
	}
	return samplebuilder.New(128, unpack, 90000, samplebuilder.WithMaxTimeDelay(120*time.Millisecond))
}

type accessUnit struct {
	data          []byte
	hevc          bool
	width, height int
}

type screenFeed struct {
	builder    *samplebuilder.SampleBuilder
	frames     chan accessUnit
	done       chan struct{}
	dropped    atomic.Int64
	dimensions atomic.Pointer[screenState]
	latest     atomic.Pointer[ui.YUVImage]
}

func newScreenFeed() *screenFeed {
	return &screenFeed{frames: make(chan accessUnit, 3), done: make(chan struct{})}
}

func (f *screenFeed) push(packet *rtp.Packet, hevc bool) {
	f.builder.Push(packet)
	for sample := f.builder.Pop(); sample != nil; sample = f.builder.Pop() {
		if sample.PrevDroppedPackets != 0 {
			f.dropped.Add(1)
		}
		unit := accessUnit{data: sample.Data, hevc: hevc}
		if state := f.dimensions.Load(); state != nil {
			unit.width, unit.height = state.Width, state.Height
		}
		select {
		case f.frames <- unit:
		default:
			f.dropped.Add(1)
		}
	}
}

type screenDecoder interface {
	decode(accessUnit) (*ui.YUVImage, error)
	close()
}

// Decode away from the UI. Only the newest frame waits for a repaint.
func (f *screenFeed) run(decoder screenDecoder, send func(command) bool, rtt func() int, wake func(), failed func()) {
	defer decoder.close()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var stats screenStats
	var failures, stalls int
	last := time.Now()
	var keyAt time.Time
	for {
		select {
		case <-f.done:
			return
		case now := <-ticker.C:
			stats.Dropped = int(min(f.dropped.Swap(0), 100000))
			if stats.FPS == 0 {
				stalls++
			} else {
				stalls = 0
			}
			stats.FPS = min(240, stats.FPS/now.Sub(last).Seconds())
			stats.RTT = min(60000, max(0, rtt()))
			last = now
			report := stats
			send(command{Type: "screen-stats", screenStats: &report})
			if stalls >= 6 {
				failed()
				return
			}
			if stalls > 0 || stats.Dropped > 0 {
				send(command{Type: "screen", Action: "keyframe"})
			}
			stats = screenStats{Width: stats.Width, Height: stats.Height}
		case unit := <-f.frames:
			frame, err := decoder.decode(unit)
			if err != nil {
				failures++
				f.dropped.Add(1)
				if failures >= 10 {
					failed()
					return
				}
				if time.Since(keyAt) > 400*time.Millisecond {
					send(command{Type: "screen", Action: "keyframe"})
					keyAt = time.Now()
				}
				continue
			}
			if frame == nil {
				continue
			}
			failures = 0
			stats.Width, stats.Height = frame.Width, frame.Height
			stats.FPS++
			if f.latest.Swap(frame) == nil {
				wake()
			} else {
				f.dropped.Add(1)
			}
		}
	}
}

type desktopView struct {
	state                     screenState
	open, full, exitLandscape bool
	notice                    string
	zoom                      float64
	feed                      *screenFeed
	bitmap                    *ui.Bitmap
	surface                   *ui.Element
	blockUntil                time.Time
	touching                  bool
}

func (v *desktopView) blockScroll(now time.Time) bool {
	return v.open && (v.touching || now.Before(v.blockUntil))
}

func (a *app) hideWithScreen() {
	a.closeScreen()
	a.hide()
}

func (a *app) stopFeed() {
	v := &a.desktop
	if v.feed != nil {
		if a.peer != nil {
			a.peer.video.CompareAndSwap(v.feed, nil)
		}
		close(v.feed.done)
		v.feed = nil
	}
	v.bitmap = nil
}

func (a *app) closeScreen() {
	if !a.desktop.open {
		return
	}
	a.stopFeed()
	a.pad.send(command{Type: "screen", Action: "stop"})
	a.desktop = desktopView{state: a.desktop.state}
	a.refresh()
}

func (a *app) screenFailure(code string) {
	a.stopFeed()
	if a.desktop.surface != nil {
		a.desktop.surface.Repaint()
	}
	a.desktop.notice = "桌面直播暂不可用，请检查电脑的屏幕录制权限。"
	if code == "decoder" {
		a.desktop.notice = "无法解码桌面画面，请重试。"
	}
	if code == "screen_permission_required" {
		a.desktop.notice = "请在电脑系统设置的「屏幕录制」中允许 Mypeless。"
	}
	a.refresh()
}

func (a *app) updateScreen(state screenState) {
	v := &a.desktop
	wasActive := v.state.Active
	v.state = state
	if v.feed != nil && state.Active {
		v.feed.dimensions.Store(&state)
	}
	if !v.open {
		return
	}
	switch {
	case !state.Permission:
		a.screenFailure("screen_permission_required")
	case !state.Available:
		a.screenFailure("screen_unavailable")
	case !state.Active && wasActive && v.notice == "":
		a.closeScreen()
	case state.Active && state.Zoom >= 1 && state.Zoom <= 4:
		v.zoom = state.Zoom
	}
}

func (a *app) screenZoom(action string, zoom float64) {
	v := &a.desktop
	v.zoom = min(4, max(1, zoom))
	follow := v.zoom > 1
	if v.notice != "" {
		return
	}
	if !a.pad.send(command{Type: "screen", Action: action, Zoom: v.zoom, Follow: &follow}) {
		a.screenFailure("screen_unavailable")
	}
	a.refresh()
}

func (a *app) startScreen() {
	v := &a.desktop
	if a.backgrounded || !a.hasControl() || !v.state.Available {
		return
	}
	a.stopFeed()
	v.open, v.notice = true, ""
	v.state.Active = false
	peer := a.peer
	if peer != nil && a.window != nil {
		f := newScreenFeed()
		v.feed = f
		peer.video.Store(f)
		go a.decodeScreen(peer, f)
	}
	a.screenZoom("start", 2.2)
}

func (a *app) decodeScreen(peer *client, f *screenFeed) {
	// A decoder can finish after a disconnect or a retry on the same peer.
	post := func(fn func()) {
		a.window.Update(func() {
			if a.desktop.feed == f {
				fn()
			}
		})
	}
	failed := func() {
		post(func() {
			a.screenFailure("decoder")
			peer.send(command{Type: "screen", Action: "stop"})
		})
	}
	decoder, err := newScreenDecoder()
	if err != nil {
		failed()
		return
	}
	send := func(c command) bool { return peer.video.Load() == f && peer.send(c) }
	rtt := func() int {
		stats, _ := peer.control.Transport().Transport().ICETransport().GetSelectedCandidatePairStats()
		return int(stats.CurrentRoundTripTime * 1000)
	}
	wake := func() { post(func() { a.desktop.present(f.latest.Swap(nil)) }) }
	f.run(decoder, send, rtt, wake, failed)
}

func (v *desktopView) present(frame *ui.YUVImage) {
	if v.bitmap == nil {
		v.bitmap = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 1, 1)))
	}
	v.bitmap.UpdateYUV(frame)
	if v.surface != nil {
		v.surface.Repaint()
	}
}

// Both bridges return tightly packed NV12. The dimensions travel with the
// decoded picture since an encoder tier change can race a control message.
const maxScreenBytes = 2048 * 2048 * 3 / 2

var androidScreen = native.Module{Name: "ScreenStream", Langs: []string{"kotlin"}, Kotlin: "dev.mygo.ScreenStream"}

func canReceiveHEVC() bool {
	if runtime.GOOS != "android" {
		return true
	}
	probe, err := androidScreen.New("Decoder", 0)
	if err != nil {
		return false
	}
	defer probe.Close()
	return probe.Direct("supportsHEVC") != 0
}

type phoneDecoder struct {
	android                *native.Object
	pixels                 *native.Buffer
	ios, selector, release uintptr
	invoke                 func(uintptr, uintptr, *byte, int, bool, *byte, int) int64
	dispose                func(uintptr, uintptr)
}

func newScreenDecoder() (screenDecoder, error) {
	d := &phoneDecoder{}
	switch runtime.GOOS {
	case "android":
		obj, err := androidScreen.New("Decoder", 0)
		if err != nil {
			return nil, err
		}
		d.android = obj
	case "ios":
		// The plugin glob links this Objective-C class into the app. Resolve it
		// without a separate dylib or a change to RemoteInput's method table.
		const darwinDefault = ^uintptr(1)
		var class, selector func(string) uintptr
		var create func(uintptr, uintptr) uintptr
		purego.RegisterLibFunc(&class, darwinDefault, "objc_getClass")
		purego.RegisterLibFunc(&selector, darwinDefault, "sel_registerName")
		purego.RegisterLibFunc(&create, darwinDefault, "objc_msgSend")
		purego.RegisterLibFunc(&d.invoke, darwinDefault, "objc_msgSend")
		purego.RegisterLibFunc(&d.dispose, darwinDefault, "objc_msgSend")
		d.ios = create(class("MypelessScreenStream"), selector("new"))
		if d.ios == 0 {
			return nil, errors.ErrUnsupported
		}
		d.selector = selector("decode:length:hevc:output:capacity:")
		d.release = selector("release")
	default:
		return nil, errors.ErrUnsupported
	}
	d.pixels = native.NewBuffer(maxScreenBytes)
	return d, nil
}

func (d *phoneDecoder) close() {
	if d.android != nil {
		d.android.Close()
	} else {
		d.dispose(d.ios, d.release)
	}
}

func (d *phoneDecoder) decode(unit accessUnit) (*ui.YUVImage, error) {
	if len(unit.data) == 0 {
		return nil, errors.ErrUnsupported
	}
	defer runtime.KeepAlive(d)
	var size int64
	if d.android != nil {
		args := native.NewEncoder()
		args.Int(int64(unit.width))
		args.Int(int64(unit.height))
		args.Bool(unit.hevc)
		args.Bytes(unit.data)
		args.Buffer(d.pixels)
		result, err := d.android.Call("decode", 0, args)
		if err != nil {
			return nil, err
		}
		size = result.Int()
		if err = result.Close(); err != nil {
			return nil, err
		}
	} else {
		size = d.invoke(d.ios, d.selector, &unit.data[0], len(unit.data), unit.hevc, &d.pixels.Bytes()[0], maxScreenBytes)
	}
	if size == 0 {
		return nil, nil
	}
	w, h := int(size>>32), int(uint32(size))
	if w <= 0 || h <= 0 || w > 4096 || h > 4096 || w%2 != 0 || h%2 != 0 || w*h*3/2 > maxScreenBytes {
		return nil, errors.New("invalid screen dimensions")
	}
	pixels := append([]byte(nil), d.pixels.Bytes()[:w*h*3/2]...)
	return &ui.YUVImage{Format: ui.NV12, Width: w, Height: h, Matrix: ui.BT709, Strides: [3]int{w, w}, Planes: [3][]byte{pixels[:w*h], pixels[w*h:]}}, nil
}
