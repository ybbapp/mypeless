package mobileapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"log"
	"math"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ebitengine/purego"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/native"
	"github.com/egoist/mygo/ui"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

type screenState struct {
	Available, Permission, Active, Follow, CursorSep bool
	Codec                                            string
	Width, Height, FPS, Tier                         int
	Zoom                                             float64
	Transport                                        string
	UDPPort                                          int
	UDPKey                                           string
	Displays                                         []domain.ScreenDisplay
}

type screenStats struct {
	FPS          float64 `json:"fps"`
	Dropped      int     `json:"dropped"`
	RTT          int     `json:"rttMs"`
	Width        int     `json:"width"`
	Height       int     `json:"height"`
	ZeroCopy     bool    `json:"zeroCopy,omitempty"`
	MaxRefreshHz int     `json:"maxRefreshHz,omitempty"`
	HEVCMain10   bool    `json:"hevcMain10,omitempty"`
	HEVCMain444  bool    `json:"hevcMain444,omitempty"`
}

type mobileVideoCaps struct {
	ZeroCopy      bool `json:"zeroCopy"`
	MaxRefreshHz  int  `json:"maxRefreshHz"`
	HEVCMain10    bool `json:"hevcMain10"`
	HEVCMain444   bool `json:"hevcMain444"`
	PixelLongEdge int  `json:"pixelLongEdge,omitempty"`
}

const autoHighDPILongEdge = 2400

var cachedMobileVideoCaps atomic.Pointer[mobileVideoCaps]

type screenDiagState struct {
	BWEBitrateBps    int     `json:"bweBitrateBps"`
	TargetBitrateBps int     `json:"targetBitrateBps"`
	BitrateScale     float64 `json:"bitrateScale"`
	MaxEdge          int     `json:"maxEdge"`
	Tier             int     `json:"tier"`
	CeilingTier      int     `json:"ceilingTier"`
}

func (peer *client) handleScreenDiag(raw []byte) {
	if peer == nil {
		return
	}
	var diag screenDiagState
	if json.Unmarshal(raw, &diag) != nil {
		return
	}
	cp := diag
	peer.lastScreenDiag.Store(&cp)
	if feed := peer.video.Load(); feed != nil {
		feed.telemetry.applyScreenDiag(diag)
	}
}

func (peer *client) screenDiagSnapshot() screenDiagState {
	if peer == nil {
		return screenDiagState{}
	}
	if ptr := peer.lastScreenDiag.Load(); ptr != nil {
		return *ptr
	}
	return screenDiagState{}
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
				if mime == webrtc.MimeTypeH264 && strings.Contains(c.SDPFmtpLine, "level-asymmetry-allowed=1") {
					c.SDPFmtpLine = strings.Replace(c.SDPFmtpLine, "42e01f", "42e033", 1)
				}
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
				if feed := peer.video.Load(); feed != nil {
					feed.recordTrackReadErr(err)
				}
				return
			}
			feed := peer.video.Load()
			if feed == nil {
				continue
			}
			if feed.udpActive.Load() {
				continue
			}
			// Only the track reader touches the assembler. Dropping the feed also
			// releases any partial access unit while the track is idle.
			if feed.builder == nil {
				feed.builder = screenBuilder(hevc, feed.onRTPDrop)
			}
			feed.push(packet, hevc)
		}
	})
	return t.SetCodecPreferences(preferred)
}

func screenBuilder(hevc bool, onDrop ...func(uint16)) *rtpAssembler {
	var dropFn func(uint16)
	if len(onDrop) > 0 {
		dropFn = onDrop[0]
	}
	// 1024-packet ring buffer (~1.2 MB) so high-bitrate 1920/3200 Retina
	// keyframes never overflow; 35ms max delay keeps LAN tail latency tight
	// while still absorbing minor Wi-Fi packet reordering. Unlike Pion's
	// SampleBuilder, this emits immediately on Marker=1 with zero next-frame wait.
	return newRTPAssembler(hevc, rtpDefaultMaxDelay, dropFn)
}

type accessUnit struct {
	data          []byte
	hevc          bool
	width, height int
}

type screenFeed struct {
	builder            *rtpAssembler
	frames             chan accessUnit
	keyReq             chan struct{}
	done               chan struct{}
	needKey            atomic.Bool
	dropped            atomic.Int64
	rtpPackets         atomic.Int64
	rtpBytes           atomic.Int64
	rtpDrops           atomic.Int64
	assemblerPops      atomic.Int64
	needKeyGated       atomic.Int64
	trackReadErr       atomic.Value
	icePairSummary     func() string
	onStallFail        func(code string)
	dimensions         atomic.Pointer[screenState]
	latest             atomic.Pointer[ui.YUVImage]
	release            func(*ui.YUVImage)
	texture            *native.Texture
	textureDecoder     ScreenTexture
	texturePool        chan *native.Buffer
	textureDisabled    bool
	textureFailures    int
	hevcMain10Disabled bool
	setTextureVisible  func(bool)
	caps               mobileVideoCaps
	udpActive          atomic.Bool
	hasDecodedFrame    atomic.Bool
	telemetry          screenTelemetry
	tickInterval       time.Duration
}

func (f *screenFeed) onRTPDrop(uint16) {
	f.dropped.Add(1)
	f.rtpDrops.Add(1)
	f.needKey.Store(true)
	f.signalKeyframe()
}

func (f *screenFeed) recordTrackReadErr(err error) {
	if err == nil || errors.Is(err, io.EOF) {
		return
	}
	f.trackReadErr.Store(err.Error())
}

func (f *screenFeed) lastTrackReadErr() string {
	if v := f.trackReadErr.Load(); v != nil {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func classifyScreenStallCode(unitsReceived, failures int) string {
	if unitsReceived == 0 && failures == 0 {
		return "stream_timeout"
	}
	return "decoder"
}

func formatICEPairSummary(info icePairInfo) string {
	if !info.Available {
		return ""
	}
	return fmt.Sprintf("local=%s:%d remote=%s:%d pair=%s/%s proto=%s",
		info.LocalIP, info.LocalPort,
		info.RemoteIP, info.RemotePort,
		info.LocalType, info.RemoteType,
		strings.ToLower(info.Protocol),
	)
}

func newScreenFeed() *screenFeed {
	return &screenFeed{
		frames: make(chan accessUnit, 8),
		keyReq: make(chan struct{}, 1),
		done:   make(chan struct{}),
	}
}

func (f *screenFeed) recycle(img *ui.YUVImage) {
	if img != nil && f.release != nil {
		f.release(img)
	}
}

func (f *screenFeed) signalKeyframe() {
	select {
	case f.keyReq <- struct{}{}:
	default:
	}
}

var annexBStart = []byte{0, 0, 0, 1}

// isKeyframeAccessUnit checks whether an Annex-B access unit contains an IDR
// (or HEVC IRAP) slice so we can safely resume hardware decoding after packet
// or queue loss without feeding broken P-frame references that smear/corrupt.
func isKeyframeAccessUnit(data []byte, hevc bool) bool {
	i := bytes.Index(data, annexBStart)
	for i >= 0 {
		nalStart := i + len(annexBStart)
		if nalStart >= len(data) {
			break
		}
		header := data[nalStart]
		if hevc {
			nalType := (header >> 1) & 63
			if nalType >= 16 && nalType <= 21 {
				return true
			}
		} else {
			nalType := header & 31
			if nalType == 5 {
				return true
			}
		}
		next := bytes.Index(data[nalStart:], annexBStart)
		if next < 0 {
			break
		}
		i = nalStart + next
	}
	return false
}

func (f *screenFeed) push(packet *rtp.Packet, hevc bool) {
	if packet != nil {
		f.rtpPackets.Add(1)
		f.rtpBytes.Add(int64(len(packet.Payload)))
	}
	f.builder.Push(packet)
	for sample := f.builder.Pop(); sample != nil; sample = f.builder.Pop() {
		f.assemblerPops.Add(1)
		keyframe := isKeyframeAccessUnit(sample.Data, hevc)
		if sample.PrevDroppedPackets != 0 {
			if f.builder.onDrop == nil {
				f.dropped.Add(1)
				f.rtpDrops.Add(1)
			}
			f.signalKeyframe()
			if !keyframe {
				f.needKey.Store(true)
				f.needKeyGated.Add(1)
				continue
			}
		}
		if f.needKey.Load() {
			if !keyframe {
				f.needKeyGated.Add(1)
				continue
			}
			f.needKey.Store(false)
		}
		unit := accessUnit{data: sample.Data, hevc: hevc}
		if state := f.dimensions.Load(); state != nil {
			unit.width, unit.height = state.Width, state.Height
		}
		select {
		case f.frames <- unit:
		default:
			// Dropping any mid-GOP P-frame breaks subsequent references until
			// the next IDR; gate cleanly on a fresh keyframe instead of
			// letting the hardware decoder smear corrupted macroblocks.
			f.dropped.Add(1)
			f.needKey.Store(true)
			f.signalKeyframe()
		}
	}
}

// errFrameDropped signals that the platform decoder discarded an input access
// unit before submitting it (e.g., Android MediaCodec dequeueInputBuffer
// timeout). Callers must gate subsequent P-frames and request a fresh keyframe
// without counting it as a fatal decoder failure.
var errFrameDropped = errors.New("screen decoder dropped input frame")

type screenDecoder interface {
	decode(accessUnit) (*ui.YUVImage, error)
	close()
}

// Decode away from the UI. Only the newest frame waits for a repaint.
func (f *screenFeed) run(decoder screenDecoder, send func(command) bool, rtt func() int, wake func(), failed func()) {
	defer decoder.close()
	interval := f.tickInterval
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	stats := screenStats{ZeroCopy: f.caps.ZeroCopy, MaxRefreshHz: f.caps.MaxRefreshHz, HEVCMain10: f.caps.HEVCMain10, HEVCMain444: f.caps.HEVCMain444}
	var failures, stalls int
	var hasDecodedFrame bool
	var unitsReceived, prevUnitsReceived, keyframesReceived int
	var lastUnitW, lastUnitH, lastUnitLen int
	var lastUnitHEVC bool
	last := time.Now()
	var keyAt time.Time
	requestKey := func() {
		if time.Since(keyAt) > 500*time.Millisecond {
			send(command{Type: "screen", Action: "keyframe"})
			keyAt = time.Now()
		}
	}
	sendCaps := func() {
		report := screenStats{Width: stats.Width, Height: stats.Height, ZeroCopy: f.caps.ZeroCopy, MaxRefreshHz: f.caps.MaxRefreshHz, HEVCMain10: f.caps.HEVCMain10, HEVCMain444: f.caps.HEVCMain444}
		send(command{Type: "screen-stats", screenStats: &report})
	}
	for {
		select {
		case <-f.done:
			return
		case <-f.keyReq:
			requestKey()
		case now := <-ticker.C:
			stats.Dropped = int(min(f.dropped.Swap(0), 100000))
			unitsThisTick := unitsReceived - prevUnitsReceived
			prevUnitsReceived = unitsReceived
			decodedThisTick := stats.FPS > 0
			staticScreen := hasDecodedFrame && !decodedThisTick && unitsThisTick == 0
			if decodedThisTick || staticScreen {
				stalls = 0
			} else {
				// Either the first frame has never arrived, or new video units
				// arrived without producing a decoded frame.
				stalls++
			}
			elapsedSec := now.Sub(last).Seconds()
			if elapsedSec <= 0 {
				elapsedSec = 1
			}
			stats.FPS = min(240, stats.FPS/elapsedSec)
			stats.RTT = min(60000, max(0, rtt()))
			rxBytes := f.telemetry.swapRxBytes()
			rxMbps := float64(rxBytes*8) / (elapsedSec * 1_000_000)
			last = now
			report := stats
			send(command{Type: "screen-stats", screenStats: &report})
			var targetFPS, tier int
			var codec, transport string
			if dim := f.dimensions.Load(); dim != nil {
				targetFPS, tier, codec, transport = dim.FPS, dim.Tier, dim.Codec, dim.Transport
			}
			f.telemetry.publish(screenLiveMetrics{
				RTTMs:          stats.RTT,
				RenderFPS:      stats.FPS,
				TargetFPS:      targetFPS,
				StaticScreen:   staticScreen,
				RxBitrateMbps:  rxMbps,
				Width:          stats.Width,
				Height:         stats.Height,
				Tier:           tier,
				Codec:          codec,
				Transport:      transport,
				UDPActive:      f.udpActive.Load(),
				ZeroCopyActive: !f.textureDisabled && f.textureDecoder != nil,
				Dropped:        stats.Dropped,
			})
			maxStalls := 6
			if !hasDecodedFrame {
				// First-frame startup covers Mac WakeDisplay + waitForDisplay +
				// VideoToolbox init + SCStream startCapture.
				maxStalls = 9
			}
			if stalls >= maxStalls {
				code := classifyScreenStallCode(unitsReceived, failures)
				var extra strings.Builder
				if readErr := f.lastTrackReadErr(); readErr != "" {
					fmt.Fprintf(&extra, " trackReadErr=%q", readErr)
				}
				if f.icePairSummary != nil {
					if pair := f.icePairSummary(); pair != "" {
						extra.WriteByte(' ')
						extra.WriteString(pair)
					}
				}
				log.Printf("screen: decode stalled after %ds (code=%s firstFrame=%v unitsThisTick=%d zeroCopy=%v textureDisabled=%v hevcMain10=%v failures=%d units=%d keys=%d rtpPackets=%d rtpBytes=%d rtpDrops=%d assemblerPops=%d needKeyGated=%d last=%dx%d hevc=%v len=%d%s)",
					stalls, code, hasDecodedFrame, unitsThisTick, f.caps.ZeroCopy, f.textureDisabled, f.caps.HEVCMain10,
					failures, unitsReceived, keyframesReceived,
					f.rtpPackets.Load(), f.rtpBytes.Load(), f.rtpDrops.Load(), f.assemblerPops.Load(), f.needKeyGated.Load(),
					lastUnitW, lastUnitH, lastUnitHEVC, lastUnitLen,
					extra.String(),
				)
				if f.onStallFail != nil {
					f.onStallFail(code)
				} else {
					failed()
				}
				return
			}
			if stalls > 0 || f.needKey.Load() {
				requestKey()
			}
			stats = screenStats{Width: stats.Width, Height: stats.Height, ZeroCopy: f.caps.ZeroCopy, MaxRefreshHz: f.caps.MaxRefreshHz, HEVCMain10: f.caps.HEVCMain10, HEVCMain444: f.caps.HEVCMain444}
		case unit := <-f.frames:
			unitsReceived++
			f.telemetry.recordRxBytes(len(unit.data))
			if isKeyframeAccessUnit(unit.data, unit.hevc) {
				keyframesReceived++
			}
			lastUnitW, lastUnitH, lastUnitLen, lastUnitHEVC = unit.width, unit.height, len(unit.data), unit.hevc
			if !f.textureDisabled && f.textureDecoder != nil {
				t0 := time.Now()
				w, h, ok, hardErr := f.pushTexture(unit)
				if ok {
					f.telemetry.recordDecodeDuration(time.Since(t0))
					f.telemetry.recordFirstFrame(time.Now())
					failures = 0
					f.textureFailures = 0
					hasDecodedFrame = true
					f.hasDecodedFrame.Store(true)
					if f.setTextureVisible != nil {
						f.setTextureVisible(true)
					}
					stats.Width, stats.Height = w, h
					stats.FPS++
					continue
				}
				if !hardErr {
					// Zero-copy decoder returned 0 (parameter set / buffering frame).
					// Never fall through to CPU NV12 while zero-copy is active, or
					// v.texture will oscillate between nil and non-nil and flicker.
					continue
				}
				f.textureFailures++
				log.Printf("screen: zero-copy texture decode failed (hevc=%v len=%d key=%v count=%d main10=%v)", unit.hevc, len(unit.data), isKeyframeAccessUnit(unit.data, unit.hevc), f.textureFailures, f.caps.HEVCMain10)
				if unit.hevc && f.caps.HEVCMain10 && !f.hevcMain10Disabled {
					f.caps.HEVCMain10 = false
					f.hevcMain10Disabled = true
					log.Printf("screen: downgrading HEVC Main10 -> Main8 after texture decode failure")
					sendCaps()
					requestKey()
				}
				if f.textureFailures >= 3 {
					f.textureDisabled = true
					f.caps.ZeroCopy = false
					if f.setTextureVisible != nil {
						f.setTextureVisible(false)
					}
					log.Printf("screen: disabling zero-copy texture, falling back to NV12 decoder")
					sendCaps()
					requestKey()
				} else {
					requestKey()
					continue
				}
			}
			if f.needKey.Load() {
				if !isKeyframeAccessUnit(unit.data, unit.hevc) {
					f.needKeyGated.Add(1)
					continue
				}
				f.needKey.Store(false)
			}
			t0 := time.Now()
			frame, err := decoder.decode(unit)
			if err != nil {
				if errors.Is(err, errFrameDropped) {
					f.dropped.Add(1)
					f.needKey.Store(true)
					if time.Since(keyAt) > 500*time.Millisecond {
						log.Printf("screen: decoder dropped input frame (hevc=%v len=%d key=%v); requesting keyframe", unit.hevc, len(unit.data), isKeyframeAccessUnit(unit.data, unit.hevc))
					}
					requestKey()
					continue
				}
				failures++
				f.dropped.Add(1)
				f.needKey.Store(true)
				log.Printf("screen: decoder failed (hevc=%v len=%d key=%v failures=%d main10=%v): %v", unit.hevc, len(unit.data), isKeyframeAccessUnit(unit.data, unit.hevc), failures, f.caps.HEVCMain10, err)
				if unit.hevc && f.caps.HEVCMain10 && !f.hevcMain10Disabled {
					f.caps.HEVCMain10 = false
					f.hevcMain10Disabled = true
					failures = 0
					log.Printf("screen: downgrading HEVC Main10 -> Main8 after decoder failure")
					sendCaps()
					requestKey()
					continue
				}
				if failures >= 10 {
					log.Printf("screen: giving up after %d consecutive decode failures (hevc=%v)", failures, unit.hevc)
					failed()
					return
				}
				requestKey()
				continue
			}
			if frame == nil {
				continue
			}
			f.telemetry.recordDecodeDuration(time.Since(t0))
			f.telemetry.recordFirstFrame(time.Now())
			if f.textureDisabled && f.setTextureVisible != nil {
				f.setTextureVisible(false)
			}
			failures = 0
			hasDecodedFrame = true
			f.hasDecodedFrame.Store(true)
			stats.Width, stats.Height = frame.Width, frame.Height
			stats.FPS++
			if prev := f.latest.Swap(frame); prev == nil {
				wake()
			} else {
				f.recycle(prev)
			}
		}
	}
}

type savedDesktopViewport struct {
	scale        float64
	offsetX      float32
	offsetY      float32
	followCursor bool
	fitMode      bool
	cursorX      float64
	cursorY      float64
	hasCursor    bool
}

type desktopView struct {
	state                     screenState
	open, exitLandscape       bool
	autoOpened                bool
	awaitingControlState      bool
	userExitedToHome          bool
	forcedLandscape           bool
	startRetries              int
	retryCancel               func()
	tabletKnown               bool
	tablet                    bool
	physicalOrientation       string
	lastOrientation           string
	foldSplitY                float32
	viewportW, viewportH      float32
	notice                    string
	noticeCode                string
	toast                     string
	toastCancel               func()
	soloConfirmArmed          bool
	soloConfirmCancel         func()
	zoom                      float64 // Legacy remote loupe field, kept at 1 now that local viewport zoom replaces it.
	viewScale                 float64
	viewOffsetX, viewOffsetY  float32
	followCursor              bool
	viewFitMode               bool
	userDismissedAutoZoom     bool
	lastSentMaxEdge           int
	lastFitStage              ui.Rect
	lastCursorStage           ui.Rect
	lastDrawStage             ui.Rect
	inStageDraw               bool
	lastFitFrameW             int
	lastFitFrameH             int
	savedViewport             *savedDesktopViewport
	resumeCursorX             float64
	resumeCursorY             float64
	hasResumeCursor           bool
	viewportBadge             *ui.Signal[int]
	pinchIdleCancel           func()
	pinchCenter               ui.Point
	feed                      *screenFeed
	bitmap                    *ui.Bitmap
	texture                   *native.Texture
	surface                   *ui.Element
	cursor                    remoteCursorState
	vpad                      virtualTrackpadState
	blockUntil                time.Time
	touching                  bool
	videoCaps                 mobileVideoCaps
	videoCapsLoaded           bool
	lastScreenMetrics         screenLiveMetrics
	debugDiagOpen             bool
	debugDiag                 *debugDiagState
}

func (v *desktopView) isLargeScreen() bool {
	return min(v.viewportW, v.viewportH) >= 560
}

func (v *desktopView) isTablet() bool {
	if v.tabletKnown {
		return v.tablet
	}
	return v.isLargeScreen()
}

func (v *desktopView) isLandscape() bool {
	return v.viewportW > 0 && v.viewportW > v.viewportH
}

func (a *app) requestOrientation(mode string) {
	if a.desktop.lastOrientation == mode {
		return
	}
	a.desktop.lastOrientation = mode
	if a.setOrientationFn != nil {
		a.setOrientationFn(mode)
		return
	}
	if a.window == nil {
		return
	}
	switch mode {
	case "landscape":
		mygo.SetOrientations(mygo.OrientationLandscape)
	case "portrait":
		mygo.SetOrientations(mygo.OrientationPortrait)
	default:
		mygo.SetOrientations(mygo.OrientationAny)
	}
}

func (a *app) syncOrientation() {
	v := &a.desktop
	if v.isTablet() {
		v.forcedLandscape = false
		a.requestOrientation("auto")
		return
	}
	if v.open {
		if v.forcedLandscape || (!v.exitLandscape && v.isLandscape()) {
			a.requestOrientation("landscape")
			return
		}
		a.requestOrientation("auto")
		return
	}
	v.forcedLandscape = false
	a.requestOrientation("portrait")
}

func (a *app) restoreOrientationIfForced() {
	a.desktop.forcedLandscape = false
	a.syncOrientation()
}

func (a *app) handleDeviceOrientation(orientation string, isTablet bool) {
	v := &a.desktop
	v.tabletKnown = true
	v.tablet = isTablet
	switch orientation {
	case "portrait":
		v.physicalOrientation = "portrait"
		v.forcedLandscape = false
		if !v.isTablet() || !v.isLandscape() {
			v.exitLandscape = false
		}
	case "landscape":
		v.physicalOrientation = "landscape"
		if !v.isTablet() && a.canAutoOpenScreen() && !v.exitLandscape {
			a.autoOpenScreen(true)
			return
		}
	}
	a.syncOrientation()
}

func (a *app) shouldKeepExitLandscape(viewportLandscape bool) bool {
	if a.desktop.exitLandscape {
		return true
	}
	if a.desktop.physicalOrientation != "" {
		return a.desktop.physicalOrientation == "landscape"
	}
	return viewportLandscape
}

func (a *app) exitScreenToHome(viewportLandscape bool) {
	a.dismissKeyboard()
	a.desktop.vpad.reset()
	a.desktop.clearSavedViewport()
	a.desktop.userDismissedAutoZoom = false
	a.desktop.userExitedToHome = true
	a.desktop.exitLandscape = a.shouldKeepExitLandscape(viewportLandscape)
	a.closeScreen()
}

func (a *app) openScreen() {
	if a.backgrounded || !a.hasControl() || !a.desktop.state.Available {
		return
	}
	a.desktop.exitLandscape = false
	a.desktop.userExitedToHome = false
	a.desktop.userDismissedAutoZoom = false
	if !a.desktop.isTablet() && a.desktop.physicalOrientation == "landscape" {
		a.desktop.forcedLandscape = true
	} else {
		a.desktop.forcedLandscape = false
	}
	a.startScreen()
	a.syncOrientation()
}

func (a *app) canAutoOpenScreen() bool {
	v := &a.desktop
	return !v.open && !a.settings && v.state.Available && v.state.Permission &&
		a.connected && !a.reconnecting && !v.awaitingControlState && a.hasControl() && !a.backgrounded
}

func (a *app) autoOpenScreen(forceLandscape bool) {
	v := &a.desktop
	v.autoOpened = true
	v.userExitedToHome = false
	v.exitLandscape = false
	if !v.isTablet() && forceLandscape {
		v.forcedLandscape = true
	} else {
		v.forcedLandscape = false
	}
	a.startScreen()
	a.syncOrientation()
}

// maybeAutoOpenScreen enters pure screen mode automatically on initial
// connection readiness, while respecting settings and manual exits to the
// pure trackpad home page.
func (a *app) maybeAutoOpenScreen() {
	v := &a.desktop
	if !a.canAutoOpenScreen() || v.userExitedToHome || v.exitLandscape {
		return
	}
	if !v.autoOpened {
		forceLandscape := !v.isTablet() && (v.physicalOrientation == "landscape" || v.isLandscape())
		a.autoOpenScreen(forceLandscape)
	}
}

// resetAutoOpenOnForeground clears stale failed/autoOpened state when the app
// returns to the foreground so a transient startup error never leaves the user
// stuck on a dead screen. Explicit exits to home are always preserved.
func (a *app) resetAutoOpenOnForeground() {
	v := &a.desktop
	if v.userExitedToHome || v.exitLandscape || a.settings || !a.connected || a.reconnecting || v.awaitingControlState || !a.hasControl() || !v.state.Available || !v.state.Permission {
		return
	}
	if !v.open {
		v.autoOpened = false
		a.maybeAutoOpenScreen()
		return
	}
	if v.notice != "" && v.noticeCode != "screen_permission_required" {
		v.autoOpened = false
		a.startScreen()
	}
}

func (a *app) activeDisplayID() uint32 {
	for _, d := range a.desktop.state.Displays {
		if d.Active {
			return d.ID
		}
	}
	for _, d := range a.desktop.state.Displays {
		if d.Enabled {
			return d.ID
		}
	}
	return 0
}

func (a *app) hasDisabledDisplays() bool {
	for _, d := range a.desktop.state.Displays {
		if !d.Enabled {
			return true
		}
	}
	return false
}

func (a *app) activeDisplayName(id uint32) string {
	for _, d := range a.desktop.state.Displays {
		if d.ID == id {
			if strings.TrimSpace(d.Name) != "" {
				return d.Name
			}
			return fmt.Sprintf("屏%d", d.ID)
		}
	}
	return "当前屏幕"
}

func (a *app) clearScreenToast() {
	if a.desktop.toastCancel != nil {
		a.desktop.toastCancel()
		a.desktop.toastCancel = nil
	}
	a.desktop.toast = ""
}

func (a *app) showScreenToast(msg string) {
	msg = strings.TrimSpace(msg)
	if a.desktop.toastCancel != nil {
		a.desktop.toastCancel()
		a.desktop.toastCancel = nil
	}
	a.desktop.toast = msg
	if msg != "" {
		if schedule := a.blurAfterFn(nil); schedule != nil {
			a.desktop.toastCancel = schedule(2500*time.Millisecond, func() {
				if a.desktop.toast == msg {
					a.desktop.toast = ""
					a.desktop.toastCancel = nil
					a.refresh()
				}
			})
		}
	}
	a.refresh()
}

func (a *app) cancelSoloDisplayConfirm() {
	if a.desktop.soloConfirmCancel != nil {
		a.desktop.soloConfirmCancel()
		a.desktop.soloConfirmCancel = nil
	}
	if a.desktop.soloConfirmArmed {
		a.desktop.soloConfirmArmed = false
		a.bumpTouchBar()
	}
}

func (a *app) armSoloDisplayConfirm() {
	if a.desktop.soloConfirmCancel != nil {
		a.desktop.soloConfirmCancel()
		a.desktop.soloConfirmCancel = nil
	}
	a.desktop.soloConfirmArmed = true
	if a.pad.haptic != nil {
		a.pad.haptic.Selection()
	}
	if schedule := a.blurAfterFn(nil); schedule != nil {
		a.desktop.soloConfirmCancel = schedule(4*time.Second, func() {
			if a.desktop.soloConfirmArmed {
				a.desktop.soloConfirmArmed = false
				a.desktop.soloConfirmCancel = nil
				a.bumpTouchBar()
			}
		})
	}
	a.bumpTouchBar()
}

func (a *app) selectDisplay(id uint32) {
	if id == 0 {
		return
	}
	a.cancelSoloDisplayConfirm()
	if id != a.activeDisplayID() {
		v := &a.desktop
		if !(v.viewFitMode && !a.prefs.ScreenZoomCustom && v.viewScale > viewportPanThreshold) {
			v.clearSavedViewport()
			a.resetDesktopViewport()
		}
	}
	a.pad.send(command{Type: "screen", Action: "select-display", DisplayID: id})
	if a.pad.haptic != nil {
		a.pad.haptic.Selection()
	}
}

func (a *app) soloDisplay(id uint32) {
	if id == 0 {
		id = a.activeDisplayID()
	}
	a.cancelSoloDisplayConfirm()
	a.pad.send(command{Type: "screen", Action: "solo-display", DisplayID: id})
	if a.pad.haptic != nil {
		a.pad.haptic.Medium()
	}
	a.showScreenToast(fmt.Sprintf("已仅保留「%s」，点「恢复多屏」即可还原", a.activeDisplayName(id)))
}

func (a *app) restoreDisplays() {
	a.cancelSoloDisplayConfirm()
	a.pad.send(command{Type: "screen", Action: "restore-displays"})
	if a.pad.haptic != nil {
		a.pad.haptic.Medium()
	}
	a.showScreenToast("已恢复多屏显示")
}

func (v *desktopView) resetSession() {
	if v.toastCancel != nil {
		v.toastCancel()
	}
	if v.soloConfirmCancel != nil {
		v.soloConfirmCancel()
	}
	v.cancelFallbackPinch()
	if v.retryCancel != nil {
		v.retryCancel()
	}
	*v = desktopView{
		viewScale: 1,
		tabletKnown:         v.tabletKnown,
		tablet:              v.tablet,
		physicalOrientation: v.physicalOrientation,
		lastOrientation:     v.lastOrientation,
		foldSplitY:          v.foldSplitY,
		viewportW:           v.viewportW,
		viewportH:           v.viewportH,
		videoCaps:           v.videoCaps,
		videoCapsLoaded:     v.videoCapsLoaded,
		lastScreenMetrics:   v.lastScreenMetrics,
		debugDiagOpen:       v.debugDiagOpen,
		debugDiag:           v.debugDiag,
	}
}

func (a *app) resolvedPixelLongEdge() int {
	if a == nil {
		return 0
	}
	if a.desktop.videoCaps.PixelLongEdge > 0 {
		return a.desktop.videoCaps.PixelLongEdge
	}
	if a.desktop.videoCapsLoaded {
		return 0
	}
	if cached := cachedMobileVideoCaps.Load(); cached != nil {
		return cached.PixelLongEdge
	}
	return 0
}

func (a *app) screenQualityPreset() string {
	return normalizeScreenQuality(a.prefs.ScreenQuality)
}

func (a *app) isManualScreenQuality() bool {
	return a.screenQualityPreset() != screenQualityAuto
}

const autoZoomHighResThreshold = 1.5

func (a *app) preferredMaxEdge() int {
	switch a.screenQualityPreset() {
	case screenQualityUltra:
		return 3200
	case screenQualityHD:
		return 2560
	case screenQualitySmooth:
		return 1600
	default:
		// Auto mode tiered by physical resolution & zoom scale:
		// - Tablets / iPads (logical short edge >= 560): unlock up to 3200 (Tier 5)
		// - 2K / Retina phones (physical long edge >= 2400px) when zoomed >= 1.5x: unlock up to 3200 (Tier 5)
		// - 2K / Retina phones (physical long edge >= 2400px) at normal zoom: unlock up to 2560 (Tier 4)
		// - Compact phones (e.g. iPhone SE 1334px or unknown low-res): keep 1920 (Tier 3)
		if a.desktop.isLargeScreen() {
			return 3200
		}
		if a.resolvedPixelLongEdge() >= autoHighDPILongEdge {
			if a.desktop.viewScale >= autoZoomHighResThreshold {
				return 3200
			}
			return 2560
		}
		return 1920
	}
}

func (a *app) maybeSyncAutoZoomQuality() {
	v := &a.desktop
	if !v.open || v.notice != "" || a.screenQualityPreset() != screenQualityAuto {
		return
	}
	nextEdge := a.preferredMaxEdge()
	if nextEdge <= 0 || nextEdge == v.lastSentMaxEdge {
		return
	}
	a.sendScreenQuality(nextEdge)
}

func (a *app) screenQualityLabel(lang domain.Language) string {
	switch a.screenQualityPreset() {
	case screenQualityUltra:
		return i18n.T(lang, "screen.quality.ultra")
	case screenQualityHD:
		return i18n.T(lang, "screen.quality.hd")
	case screenQualitySmooth:
		return i18n.T(lang, "screen.quality.smooth")
	default:
		return i18n.T(lang, "screen.quality.auto")
	}
}

func (a *app) screenQualityShortName() string {
	switch a.screenQualityPreset() {
	case screenQualityUltra:
		return "原画"
	case screenQualityHD:
		return "超清"
	case screenQualitySmooth:
		return "流畅"
	default:
		return "自动"
	}
}

func (a *app) screenQualityBadge(detailed bool) string {
	name := a.screenQualityShortName()
	st := a.desktop.state
	if detailed && a.screenDiagnosticsAllowed() && st.Active && st.Width > 0 && st.FPS > 0 {
		longEdge := max(st.Width, st.Height)
		return fmt.Sprintf("%s %d·%d", name, longEdge, st.FPS)
	}
	return name
}

func (a *app) cycleScreenQuality() {
	order := []string{screenQualityAuto, screenQualityHD, screenQualityUltra, screenQualitySmooth}
	cur := a.screenQualityPreset()
	next := order[0]
	for i, preset := range order {
		if preset == cur {
			next = order[(i+1)%len(order)]
			break
		}
	}
	a.prefs.ScreenQuality = next
	a.savePreferences()
	if a.pad.haptic != nil {
		a.pad.haptic.Selection()
	}
	a.sendScreenQuality(a.preferredMaxEdge())
	a.refresh()
}

var screenZoomPresets = [...]float64{1.6, 2.2, 3, 4}

func (a *app) rememberedCustomZoomLevel() float64 {
	if a.prefs.ScreenZoomLevel >= 1.2 && a.prefs.ScreenZoomLevel <= viewportMaxScale {
		return a.prefs.ScreenZoomLevel
	}
	if a.prefs.ScreenZoom > 1.05 && a.prefs.ScreenZoom <= viewportMaxScale {
		return a.prefs.ScreenZoom
	}
	return fitZoomFallbackScale
}

func (a *app) targetZoomLevel() float64 {
	if a.prefs.ScreenZoomCustom {
		return a.rememberedCustomZoomLevel()
	}
	return a.desktop.fitScreenZoomLevel()
}

func (a *app) isFitZoomDisplay() bool {
	if a.prefs.ScreenZoomCustom {
		return false
	}
	if a.desktop.viewScale > viewportPanThreshold && !a.desktop.viewFitMode {
		return false
	}
	return true
}

func (a *app) displayZoomLevel() float64 {
	if a.desktop.viewScale > viewportPanThreshold {
		return a.desktop.viewScale
	}
	return a.targetZoomLevel()
}

func (a *app) enableFitZoom() {
	v := &a.desktop
	v.userDismissedAutoZoom = false
	stage, hasLiveStage := v.liveStageRect()
	frameW, frameH := v.frameSize()
	target := fitZoomFallbackScale
	if hasLiveStage && frameW > 0 && frameH > 0 {
		target = v.fitScreenZoomLevelForStage(stage)
	}
	a.setLocalZoomCenteredWithLimit(target, viewportMaxFitScale)
	if v.notice == "" && v.viewScale > viewportPanThreshold {
		v.viewFitMode = true
		if hasLiveStage && frameW > 0 && frameH > 0 {
			v.lastFitStage = ui.Rect{W: stage.W, H: stage.H}
			v.lastFitFrameW, v.lastFitFrameH = frameW, frameH
		} else {
			v.lastFitStage = ui.Rect{}
			v.lastFitFrameW, v.lastFitFrameH = 0, 0
		}
	}
}

func (a *app) toggleScreenZoom() {
	v := &a.desktop
	if v.viewportBadgeLevel() > 0 {
		v.userDismissedAutoZoom = true
		v.clearSavedViewport()
		a.resetDesktopViewport()
		a.maybeSyncAutoZoomQuality()
		a.refresh()
		return
	}
	v.userDismissedAutoZoom = false
	if a.prefs.ScreenZoomCustom {
		a.setLocalZoomCentered(a.rememberedCustomZoomLevel())
		return
	}
	a.enableFitZoom()
}

func (a *app) cycleScreenZoomLevel() {
	v := &a.desktop
	if !a.prefs.ScreenZoomCustom {
		if v.viewScale <= viewportPanThreshold {
			// Tapping "Fit" while at 1x enters comfort fit zoom directly instead of jumping to 1.6x.
			a.enableFitZoom()
			return
		}
		if !v.viewFitMode {
			// User free-pinched away from fit mode: continue cycling custom presets above current scale.
			for _, level := range screenZoomPresets {
				if level > v.viewScale+0.05 {
					a.prefs.ScreenZoomCustom = true
					a.prefs.ScreenZoomLevel = level
					a.prefs.ScreenZoomVersion = currentScreenZoomVersion
					a.savePreferences()
					a.setLocalZoomCentered(level)
					return
				}
			}
			a.prefs.ScreenZoomVersion = currentScreenZoomVersion
			a.savePreferences()
			a.enableFitZoom()
			return
		}
		next := screenZoomPresets[0]
		a.prefs.ScreenZoomCustom = true
		a.prefs.ScreenZoomLevel = next
		a.prefs.ScreenZoomVersion = currentScreenZoomVersion
		a.savePreferences()
		a.setLocalZoomCentered(next)
		return
	}
	cur := a.displayZoomLevel()
	for _, level := range screenZoomPresets {
		if level > cur+0.05 {
			a.prefs.ScreenZoomCustom = true
			a.prefs.ScreenZoomLevel = level
			a.prefs.ScreenZoomVersion = currentScreenZoomVersion
			a.savePreferences()
			a.setLocalZoomCentered(level)
			return
		}
	}
	a.prefs.ScreenZoomCustom = false
	a.prefs.ScreenZoomVersion = currentScreenZoomVersion
	a.savePreferences()
	a.enableFitZoom()
}

func (a *app) resolvedStartZoom() float64 {
		return 1
}

func (v *desktopView) blockScroll(now time.Time) bool {
	return v.open && (v.touching || now.Before(v.blockUntil))
}

func (a *app) hideWithScreen() {
	a.closeDebugDiagPage()
	a.desktop.saveViewportForResume()
	a.closeScreen()
	a.hide()
}

func (a *app) stopFeed() {
	v := &a.desktop
	if v.feed != nil {
		if snap := a.currentScreenLiveMetrics(); snap.Width > 0 || snap.RTTMs > 0 || snap.RxBitrateMbps > 0 || snap.BWEBitrateBps > 0 {
			v.lastScreenMetrics = snap
		}
		if a.peer != nil {
			a.peer.video.CompareAndSwap(v.feed, nil)
		}
		if prev := v.feed.latest.Swap(nil); prev != nil {
			v.feed.recycle(prev)
		}
		v.feed.telemetry.onMetrics.Store(nil)
		close(v.feed.done)
		v.feed = nil
	}
	v.bitmap = nil
	v.texture = nil
}

func (a *app) closeScreen() {
	if !a.desktop.open {
		a.syncOrientation()
		return
	}
	savedViewport := a.desktop.savedViewport
	a.resetDesktopViewport()
	a.stopFeed()
	a.clearScreenToast()
	a.cancelSoloDisplayConfirm()
	if a.desktop.retryCancel != nil {
		a.desktop.retryCancel()
		a.desktop.retryCancel = nil
	}
	keepExitLandscape := a.shouldKeepExitLandscape(a.desktop.isLandscape())
	a.pad.send(command{Type: "screen", Action: "stop"})
	a.desktop = desktopView{
		viewScale:             1,
		state:                 a.desktop.state,
		autoOpened:            a.desktop.autoOpened,
		userExitedToHome:      a.desktop.userExitedToHome,
		userDismissedAutoZoom: a.desktop.userDismissedAutoZoom,
		exitLandscape:         keepExitLandscape,
		tabletKnown:         a.desktop.tabletKnown,
		tablet:              a.desktop.tablet,
		physicalOrientation: a.desktop.physicalOrientation,
		lastOrientation:     a.desktop.lastOrientation,
		foldSplitY:          a.desktop.foldSplitY,
		viewportW:           a.desktop.viewportW,
		viewportH:           a.desktop.viewportH,
		videoCaps:           a.desktop.videoCaps,
		videoCapsLoaded:     a.desktop.videoCapsLoaded,
		lastScreenMetrics:   a.desktop.lastScreenMetrics,
		debugDiagOpen:       a.desktop.debugDiagOpen,
		debugDiag:           a.desktop.debugDiag,
		savedViewport:       savedViewport,
	}
	a.syncOrientation()
	a.syncPower()
	a.handset.sync()
	a.refresh()
}

func (a *app) retryScreenSmooth() {
	a.prefs.ScreenQuality = screenQualitySmooth
	a.savePreferences()
	if a.pad.haptic != nil {
		a.pad.haptic.Selection()
	}
	a.startScreen()
}

const (
	screenStartMaxAutoRetries = 1
	screenStartRetryBackoff   = 1200 * time.Millisecond
)

func (a *app) cancelScreenStartRetry() {
	if a.desktop.retryCancel != nil {
		a.desktop.retryCancel()
		a.desktop.retryCancel = nil
	}
}

func (a *app) handleRecoverableScreenError(code string) {
	v := &a.desktop
	hasFrame := v.feed != nil && v.feed.hasDecodedFrame.Load()
	if !hasFrame && v.startRetries < screenStartMaxAutoRetries && !a.backgrounded && v.open && a.connected && !a.reconnecting && a.hasControl() {
		if schedule := a.blurAfterFn(nil); schedule != nil {
			a.cancelScreenStartRetry()
			v.startRetries++
			log.Printf("mobileapp: screen start %s; scheduling auto retry %d/%d in %s", code, v.startRetries, screenStartMaxAutoRetries, screenStartRetryBackoff)
			v.retryCancel = schedule(screenStartRetryBackoff, func() {
				v.retryCancel = nil
				if !v.open || a.backgrounded || !a.connected || a.reconnecting || !a.hasControl() || !v.state.Available {
					return
				}
				if v.feed != nil && v.feed.hasDecodedFrame.Load() {
					return
				}
				a.startScreenAttempt(true)
			})
			return
		}
	}
	a.screenFailure(code)
}

func (a *app) screenFailure(code string) {
	log.Printf("mobileapp: screen failure code=%s", code)
	a.cancelScreenStartRetry()
	a.desktop.vpad.reset()
	a.stopFeed()
	if a.desktop.surface != nil {
		a.desktop.surface.Repaint()
	}
	if code != "screen_permission_required" {
		a.desktop.autoOpened = false
	}
	a.desktop.noticeCode = code
	a.desktop.notice = i18n.T(domain.LanguageChinese, "screen.unavailable")
	if code == "decoder" {
		a.desktop.notice = "画面加载失败，可能是当前画质过高或网络波动。"
	}
	if code == "screen_permission_required" {
		a.desktop.notice = "电脑未开启屏幕录制权限\n请在 Mac「系统设置 → 隐私与安全性 → 屏幕录制」中允许 Mypeless。"
	}
	a.refresh()
}

func (a *app) updateScreen(state screenState) {
	v := &a.desktop
	wasActive := v.state.Active
	prevW, prevH := v.state.Width, v.state.Height
	prevDisplay := a.activeDisplayID()
	v.state = state
	if v.open && prevDisplay != 0 && a.activeDisplayID() != prevDisplay {
		if v.viewFitMode && !a.prefs.ScreenZoomCustom && v.viewScale > viewportPanThreshold {
			a.syncFitViewport()
		} else {
			v.clearSavedViewport()
			a.resetDesktopViewport()
		}
	} else if v.open && (state.Width != prevW || state.Height != prevH) {
		a.syncFitViewport()
	}
	a.bumpTouchBar()
	if v.feed != nil && state.Active {
		v.feed.dimensions.Store(&state)
	}
	if !v.open {
		// Automatically open fullscreen desktop on large screens (iPad/tablets)
		// or when connected while already held in landscape orientation.
		a.maybeAutoOpenScreen()
		return
	}
	switch {
	case !state.Permission:
		a.screenFailure("screen_permission_required")
	case !state.Available:
		a.screenFailure("screen_unavailable")
	case !state.Active && wasActive && v.notice == "":
		a.closeScreen()
	default:
		if state.Active != wasActive || state.Width != prevW || state.Height != prevH {
			a.refresh()
		} else {
			a.bumpTouchBar()
		}
	}
}

func (a *app) screenZoom(action string, zoom float64) {
	v := &a.desktop
	// Local viewport zoom replaces the remote floating magnifier; keep host zoom disabled.
	v.zoom = 1
	v.cursor.Lens = nil
	follow := false
	if v.notice != "" {
		return
	}
	cmd := command{Type: "screen", Action: action, Zoom: 1, Follow: &follow}
	if action == "start" {
		cursorSep := true
		manual := a.isManualScreenQuality()
		cmd.CursorSep = &cursorSep
		cmd.MaxEdge = a.preferredMaxEdge()
		cmd.ManualQuality = &manual
		cmd.Transport = normalizeScreenTransport(a.prefs.ScreenTransport)
	}
	if !a.pad.send(cmd) {
		if action == "start" {
			a.handleRecoverableScreenError("screen_not_ready")
		} else {
			a.screenFailure("screen_unavailable")
		}
	} else if action == "start" {
		v.lastSentMaxEdge = cmd.MaxEdge
	}
	a.refresh()
}

func (f *screenFeed) seedDimensions(state screenState) {
	if state.Width > 0 && state.Height > 0 {
		seed := state
		f.dimensions.Store(&seed)
	}
}

func (a *app) startScreen() {
	a.startScreenAttempt(false)
}

func (a *app) startScreenAttempt(isRetry bool) {
	v := &a.desktop
	if a.backgrounded || !a.hasControl() || !v.state.Available {
		return
	}
	a.cancelScreenStartRetry()
	if !isRetry {
		v.startRetries = 0
	}
	if isRetry || v.open {
		v.saveViewportForResume()
	}
	saved := v.savedViewport
	v.savedViewport = nil
	a.resetDesktopViewport()
	a.stopFeed()
	v.vpad.beginSession(a.currentTime())
	v.open, v.notice, v.noticeCode = true, "", ""
	v.state.Active = false
	if saved != nil {
		a.restoreViewport(saved)
	} else if stage, ok := v.liveStageRect(); ok {
		a.maybeAutoEnableComfortZoomForStage(stage)
	}
	a.syncPower()
	a.handset.sync()
	peer := a.peer
	if peer != nil && a.window != nil {
		f := newScreenFeed()
		f.telemetry.markStart(a.currentTime())
		f.seedDimensions(v.state)
		a.attachScreenMetricsObserver(f, a.window.Update)
		v.feed = f
		peer.video.Store(f)
		go a.decodeScreen(peer, f)
	}
	a.screenZoom("start", a.resolvedStartZoom())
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
	defer func() {
		f.textureDecoder, f.texture, f.texturePool = nil, nil, nil
		post(func() {
			if a.desktop.feed == f {
				a.desktop.texture = nil
				if a.desktop.surface != nil {
					a.desktop.surface.Repaint()
				}
			}
		})
	}()
	failedWithCode := func(code string) {
		post(func() {
			a.screenFailure(code)
			peer.send(command{Type: "screen", Action: "stop"})
		})
	}
	failed := func() {
		failedWithCode("decoder")
	}
	f.onStallFail = failedWithCode
	if peer != nil {
		f.icePairSummary = func() string {
			return formatICEPairSummary(peer.iceCandidatePairInfo())
		}
	}
	decoder, err := newScreenDecoder()
	if err != nil {
		failed()
		return
	}
	if recycler, ok := decoder.(interface{ recycle(*ui.YUVImage) }); ok {
		f.release = recycler.recycle
	}
	f.caps = mobileVideoCapabilities()
	post(func() {
		prevEdge := a.preferredMaxEdge()
		a.desktop.videoCaps = f.caps
		a.desktop.videoCapsLoaded = true
		nextEdge := a.preferredMaxEdge()
		if a.desktop.open && a.desktop.notice == "" && a.screenQualityPreset() == screenQualityAuto && nextEdge != prevEdge {
			a.sendScreenQuality(nextEdge)
		}
	})
	if runtime.GOOS == "ios" {
		if td, e := NewScreenTexture(); e == nil {
			f.textureDecoder = td
			f.texture = native.NewTexture()
			var shown atomic.Bool
			shown.Store(true)
			f.setTextureVisible = func(visible bool) {
				if shown.Swap(visible) == visible {
					return
				}
				post(func() {
					if a.desktop.feed != f {
						return
					}
					if visible {
						a.desktop.texture = f.texture
					} else {
						a.desktop.texture = nil
					}
					if a.desktop.surface != nil {
						a.desktop.surface.Repaint()
					}
				})
			}
			post(func() {
				if a.desktop.feed == f {
					a.desktop.texture = f.texture
					if a.desktop.surface != nil {
						a.desktop.surface.Repaint()
					}
				}
			})
			f.texturePool = make(chan *native.Buffer, 4)
			for range 4 {
				f.texturePool <- native.NewBuffer(1 << 20)
			}
			f.caps.ZeroCopy = true
		} else {
			log.Printf("screen: zero-copy texture unavailable, using NV12 decoder: %v", e)
		}
	}
	_ = peer.send(command{Type: "screen-stats", screenStats: &screenStats{ZeroCopy: f.caps.ZeroCopy, MaxRefreshHz: f.caps.MaxRefreshHz, HEVCMain10: f.caps.HEVCMain10, HEVCMain444: f.caps.HEVCMain444}})
	send := func(c command) bool { return peer.video.Load() == f && peer.send(c) }
	rtt := func() int {
		stats, _ := peer.control.Transport().Transport().ICETransport().GetSelectedCandidatePairStats()
		return int(stats.CurrentRoundTripTime * 1000)
	}
	wake := func() {
		post(func() {
			frame := f.latest.Swap(nil)
			if frame != nil {
				t0 := time.Now()
				a.desktop.present(frame)
				f.telemetry.recordPresentDuration(time.Since(t0))
				f.recycle(frame)
			}
		})
	}
	f.run(decoder, send, rtt, wake, failed)
}

func (f *screenFeed) pushTexture(unit accessUnit) (w, h int, ok, hardErr bool) {
	if f.textureDecoder == nil || f.texture == nil || f.texturePool == nil {
		return 0, 0, false, false
	}
	buf := <-f.texturePool
	pooled := true
	if len(unit.data) > len(buf.Bytes()) {
		buf = native.NewBuffer(len(unit.data))
		pooled = false
	}
	copy(buf.Bytes(), unit.data)
	result := f.textureDecoder.Decode(f.texture, buf, len(unit.data), unit.hevc, unit.width, unit.height)
	if pooled {
		f.texturePool <- buf
	}
	if result < 0 {
		return 0, 0, false, true
	}
	if result == 0 {
		return 0, 0, false, false
	}
	return int(result >> 32), int(uint32(result)), true, false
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
// Sized for up to 3840x2400 (covers 3200px native Retina Ultra streams).
const maxScreenBytes = 3840 * 2400 * 3 / 2

var androidScreen = native.Module{Name: "ScreenStream", Langs: []string{"kotlin"}, Kotlin: "dev.mygo.ScreenStream"}

func mobileVideoCapabilities() mobileVideoCaps {
	if runtime.GOOS != "ios" && runtime.GOOS != "android" {
		return mobileVideoCaps{}
	}
	var caps mobileVideoCaps
	if err := mygo.Native("remoteinput").Call(context.Background(), "screenVideoCapabilities", nil, &caps); err != nil {
		return mobileVideoCaps{}
	}
	cp := caps
	cachedMobileVideoCaps.Store(&cp)
	return caps
}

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

const screenBufferPoolSize = 4

type phoneDecoder struct {
	android                *native.Object
	pool                   chan *native.Buffer
	byPtr                  map[*byte]*native.Buffer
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
	d.pool = make(chan *native.Buffer, screenBufferPoolSize)
	d.byPtr = make(map[*byte]*native.Buffer, screenBufferPoolSize)
	for range screenBufferPoolSize {
		buf := native.NewBuffer(maxScreenBytes)
		d.pool <- buf
		if b := buf.Bytes(); len(b) > 0 {
			d.byPtr[&b[0]] = buf
		}
	}
	return d, nil
}

func (d *phoneDecoder) recycle(img *ui.YUVImage) {
	if img == nil || len(img.Planes[0]) == 0 {
		return
	}
	if buf, ok := d.byPtr[&img.Planes[0][0]]; ok {
		select {
		case d.pool <- buf:
		default:
		}
	}
}

func (d *phoneDecoder) close() {
	if d.android != nil {
		d.android.Close()
	} else {
		d.dispose(d.ios, d.release)
	}
}

// decode feeds one Annex-B access unit to the native platform decoder.
// Return value contract across platforms:
//   - Android ScreenStream.kt: >0 packed (width<<32|height), 0 buffering (no
//     output yet), <0 (DECODE_DROPPED = -1L) input dropped before decode ->
//     errFrameDropped (hard decode errors throw and propagate as Call errors).
//   - iOS ScreenStream.swift: >0 packed (width<<32|height), 0 buffering or
//     parameter-set only, -1 fatal VideoToolbox decode error (kept as error so
//     fatal failure counting and Main10 downgrade still trigger).
func (d *phoneDecoder) decode(unit accessUnit) (*ui.YUVImage, error) {
	if len(unit.data) == 0 {
		return nil, errors.ErrUnsupported
	}
	defer runtime.KeepAlive(d)
	var buf *native.Buffer
	var pooled bool
	select {
	case buf = <-d.pool:
		pooled = true
	default:
		buf = native.NewBuffer(maxScreenBytes)
	}
	putBack := func() {
		if pooled {
			select {
			case d.pool <- buf:
			default:
			}
		}
	}
	var size int64
	if d.android != nil {
		args := native.NewEncoder()
		args.Int(int64(unit.width))
		args.Int(int64(unit.height))
		args.Bool(unit.hevc)
		args.Bytes(unit.data)
		args.Buffer(buf)
		result, err := d.android.Call("decode", 0, args)
		if err != nil {
			putBack()
			return nil, err
		}
		size = result.Int()
		if err = result.Close(); err != nil {
			putBack()
			return nil, err
		}
		if size < 0 {
			putBack()
			return nil, errFrameDropped
		}
	} else {
		size = d.invoke(d.ios, d.selector, &unit.data[0], len(unit.data), unit.hevc, &buf.Bytes()[0], maxScreenBytes)
	}
	if size == 0 {
		putBack()
		return nil, nil
	}
	w, h := int(size>>32), int(uint32(size))
	if w <= 0 || h <= 0 || w > 4096 || h > 4096 || w%2 != 0 || h%2 != 0 || w*h*3/2 > maxScreenBytes {
		putBack()
		return nil, errors.New("invalid screen dimensions")
	}
	pixels := buf.Bytes()[:w*h*3/2]
	return &ui.YUVImage{Format: ui.NV12, Width: w, Height: h, Matrix: ui.BT709, Strides: [3]int{w, w}, Planes: [3][]byte{pixels[:w*h], pixels[w*h:]}}, nil
}

// sendScreenSelect sends a normalized selection rectangle [0,1] to the Mac host
// so the host crops locally with zero image upload bandwidth.
func (a *app) sendScreenSelect(x, y, w, h float64) bool {
	if math.IsNaN(x) || math.IsNaN(y) || math.IsNaN(w) || math.IsNaN(h) ||
		math.IsInf(x, 0) || math.IsInf(y, 0) || math.IsInf(w, 0) || math.IsInf(h, 0) {
		return false
	}
	if x < 0 || y < 0 || w <= 0 || h <= 0 || x+w > 1.0001 || y+h > 1.0001 {
		return false
	}
	sx, sy, sw, sh := x, y, w, h
	return a.pad.send(command{
		Type: "screen-select",
		X:    &sx,
		Y:    &sy,
		W:    &sw,
		H:    &sh,
	})
}
