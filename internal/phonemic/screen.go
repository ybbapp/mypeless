package phonemic

import (
	"context"
	"encoding/json"
	"log"
	"math"
	"strings"
	"sync/atomic"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
)

type screenTrack struct {
	track     *webrtc.TrackLocalStaticRTP
	codec     domain.ScreenCodec
	level     int
	sequencer rtp.Sequencer
	rtpClock  *screenRTPClock
}

type levelStreamer interface {
	StartWithLevel(context.Context, domain.ScreenCodec, int, func(domain.ScreenSample), func(domain.ScreenStreamStatus)) error
}

type zoomStreamer interface {
	SetZoom(zoom float64, follow bool)
}

type qualityStreamer interface {
	SetQuality(maxEdge int)
}

type manualQualityStreamer interface {
	SetQualityMode(maxEdge int, manual bool)
}

type displayController interface {
	SelectDisplay(displayID uint32) error
	SoloDisplay(keepID uint32) error
	RestoreAllDisplays() error
}

type appDisplayFollower interface {
	FocusAppDisplay(pid int) (switched bool, targetDisplayID uint32, err error)
}

type cursorStreamer interface {
	SetCursorSeparation(enabled bool)
	SetCursorCallback(fn func(domain.ScreenCursorState))
}

type wakeRecoverer interface {
	WakeDisplay() error
}

func (s *Service) focusScreenForApp(pid int) bool {
	if pid <= 0 {
		return false
	}
	s.remote.mu.Lock()
	screen := &s.remote.screen
	if screen.cancel == nil || screen.streamer == nil {
		s.remote.mu.Unlock()
		return false
	}
	follower, ok := screen.streamer.(appDisplayFollower)
	s.remote.mu.Unlock()
	if !ok || follower == nil {
		return false
	}
	switched, _, err := follower.FocusAppDisplay(pid)
	return err == nil && switched
}

type videoCapabilityReceiver interface{ SetClientVideoCaps(bool, int) }
type clientCapsReceiver interface {
	SetClientCaps(domain.ScreenClientStats)
}
type bweReceiver interface{ ApplyBWE(int) }

type screenDiagProvider interface {
	ScreenDiagSnapshot() (bweBps, targetBps int, bitrateScale float64, maxEdge, tier, ceilingTier int)
}

type screenDiagMessage struct {
	Type             string  `json:"type"`
	BWEBitrateBps    int     `json:"bweBitrateBps"`
	TargetBitrateBps int     `json:"targetBitrateBps"`
	BitrateScale     float64 `json:"bitrateScale"`
	MaxEdge          int     `json:"maxEdge"`
	Tier             int     `json:"tier"`
	CeilingTier      int     `json:"ceilingTier"`
}

var screenTierSpecs = [...]struct{ edge, hevc, h264 int }{
	{960, 1500000, 2400000},
	{1280, 3000000, 4500000},
	{1600, 5500000, 8000000},
	{1920, 10000000, 15000000},
	{2560, 18000000, 26000000},
	{3200, 26000000, 36000000},
}

func screenCeilingTier(maxEdge int, codec domain.ScreenCodec, h264Lvl int) int {
	ceiling := 3
	switch {
	case maxEdge >= 3000:
		ceiling = len(screenTierSpecs) - 1
	case maxEdge >= 2400:
		ceiling = 4
	case maxEdge >= 1800:
		ceiling = 3
	case maxEdge >= 1400:
		ceiling = 2
	case maxEdge > 0:
		ceiling = 1
	}
	if codec == domain.ScreenCodecH264 && h264Lvl > 0 {
		h264Cap := 0
		switch {
		case h264Lvl >= 52:
			h264Cap = len(screenTierSpecs) - 1
		case h264Lvl >= 51:
			h264Cap = 4
		case h264Lvl >= 40:
			h264Cap = 3
		case h264Lvl >= 32:
			h264Cap = 2
		case h264Lvl == 31:
			h264Cap = 1
		}
		if h264Cap < ceiling {
			ceiling = h264Cap
		}
	}
	return ceiling
}

func screenTierBaseBitrate(tier int, codec domain.ScreenCodec) int {
	if tier < 0 {
		tier = 0
	}
	if tier >= len(screenTierSpecs) {
		tier = len(screenTierSpecs) - 1
	}
	if codec == domain.ScreenCodecHEVC {
		return screenTierSpecs[tier].hevc
	}
	return screenTierSpecs[tier].h264
}

func (s *Service) reserveScreen(p *peer) error {
	s.remote.mu.Lock()
	probe, _ := s.remote.screen.streamer.(interface{ SupportsCodec(domain.ScreenCodec) bool })
	s.remote.mu.Unlock()
	for _, transceiver := range p.pc.GetTransceivers() {
		if transceiver.Kind() != webrtc.RTPCodecTypeVideo || transceiver.Receiver() == nil {
			continue
		}
		offered := transceiver.Receiver().GetParameters().Codecs
		for _, mime := range []string{webrtc.MimeTypeH265, webrtc.MimeTypeH264} {
			for _, codec := range offered {
				if !strings.EqualFold(codec.MimeType, mime) {
					continue
				}
				if mime == webrtc.MimeTypeH265 && (probe == nil || !probe.SupportsCodec(domain.ScreenCodecHEVC)) {
					continue
				}
				if err := transceiver.SetCodecPreferences([]webrtc.RTPCodecParameters{codec}); err != nil {
					return err
				}
				track, err := webrtc.NewTrackLocalStaticRTP(codec.RTPCodecCapability, "screen", "mypeless-screen")
				if err != nil {
					return err
				}
				sender, err := p.pc.AddTrack(track)
				if err != nil {
					return err
				}
				video := screenTrack{
					track:     track,
					codec:     domain.ScreenCodecHEVC,
					sequencer: rtp.NewRandomSequencer(),
					rtpClock:  newScreenRTPClock(),
				}
				if mime == webrtc.MimeTypeH264 {
					video.codec = domain.ScreenCodecH264
					video.level = h264Level(codec.SDPFmtpLine)
				}
				log.Printf("phonemic: screen track negotiated codec=%s mime=%s level=%d fmtp=%q", video.codec, codec.MimeType, video.level, codec.SDPFmtpLine)
				s.remote.mu.Lock()
				p.video = video
				s.remote.mu.Unlock()
				go s.readScreenFeedback(p, sender)
				return nil
			}
		}
	}
	return nil
}

func (s *Service) readScreenFeedback(p *peer, sender *webrtc.RTPSender) {
	for {
		packets, _, err := sender.ReadRTCP()
		if err != nil {
			return
		}
		for _, packet := range packets {
			switch packet.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				s.remote.mu.Lock()
				screen := &s.remote.screen
				if screen.peer == p && screen.running() && p.ctx.Err() == nil {
					screen.streamer.RequestKeyframe()
				}
				s.remote.mu.Unlock()
			}
		}
	}
}

type screenSession struct {
	streamer     domain.ScreenStreamer
	peer         *peer
	permission   bool
	cancel       context.CancelFunc
	started          chan struct{}
	onSelect         func(x, y, w, h float64)
	lastCaps       domain.ScreenClientStats
	lastStatsLog     string
	pendingQuality   int
	pendingHasManual bool
	pendingManual    bool
	hasPendingZoom   bool
	pendingZoom      float64
	pendingFollow    bool
	hasPendingCS     bool
	pendingCS        bool
	activeMaxEdge    int
	activeManual     bool
}

func (screen *screenSession) clearPending() {
	screen.pendingQuality = 0
	screen.pendingHasManual = false
	screen.pendingManual = false
	screen.hasPendingZoom = false
	screen.pendingZoom = 0
	screen.pendingFollow = false
	screen.hasPendingCS = false
	screen.pendingCS = false
}

func (screen *screenSession) recordPendingZoom(msg remoteCommand) {
	if msg.MaxEdge > 0 {
		screen.pendingQuality = msg.MaxEdge
		screen.pendingHasManual = msg.HasManualQuality
		screen.pendingManual = msg.ManualQuality
	}
	screen.hasPendingZoom = true
	screen.pendingZoom = msg.Zoom
	screen.pendingFollow = msg.Follow
	if msg.HasCursorSep {
		screen.hasPendingCS = true
		screen.pendingCS = msg.CursorSep
	}
}

func (screen *screenSession) takePending() (hasCS, cs bool, quality int, hasManual, manual bool, hasZoom bool, zoom float64, follow bool) {
	hasCS, cs = screen.hasPendingCS, screen.pendingCS
	quality = screen.pendingQuality
	hasManual, manual = screen.pendingHasManual, screen.pendingManual
	hasZoom, zoom, follow = screen.hasPendingZoom, screen.pendingZoom, screen.pendingFollow
	screen.clearPending()
	return hasCS, cs, quality, hasManual, manual, hasZoom, zoom, follow
}

func (screen *screenSession) cacheClientCaps(stats domain.ScreenClientStats) {
	if screen.streamer == nil {
		return
	}
	if caps, ok := screen.streamer.(clientCapsReceiver); ok {
		caps.SetClientCaps(stats)
	} else if caps, ok := screen.streamer.(videoCapabilityReceiver); ok {
		caps.SetClientVideoCaps(stats.ZeroCopy, stats.MaxRefreshHz)
	}
}

func applyQualityOption(streamer domain.ScreenStreamer, maxEdge int, hasManual, manual bool) {
	if maxEdge <= 0 {
		return
	}
	if mq, ok := streamer.(manualQualityStreamer); ok {
		if hasManual {
			mq.SetQualityMode(maxEdge, manual)
			return
		}
		mq.SetQualityMode(maxEdge, true)
		return
	}
	if q, ok := streamer.(qualityStreamer); ok {
		q.SetQuality(maxEdge)
	}
}

func applyPendingScreenOptions(streamer domain.ScreenStreamer, hasCS, cs bool, quality int, hasManual, manual bool, hasZoom bool, zoom float64, follow bool) {
	if hasCS {
		if c, ok := streamer.(cursorStreamer); ok {
			c.SetCursorSeparation(cs)
		}
	}
	applyQualityOption(streamer, quality, hasManual, manual)
	if hasZoom {
		if z, ok := streamer.(zoomStreamer); ok {
			z.SetZoom(zoom, follow)
		}
	}
}

func validNormalizedRect(x, y, w, h float64) bool {
	if math.IsNaN(x) || math.IsNaN(y) || math.IsNaN(w) || math.IsNaN(h) ||
		math.IsInf(x, 0) || math.IsInf(y, 0) || math.IsInf(w, 0) || math.IsInf(h, 0) {
		return false
	}
	return x >= 0 && y >= 0 && w > 0 && h > 0 && x+w <= 1.0001 && y+h <= 1.0001
}

// SetScreenSelectHandler registers a callback invoked when the paired phone
// sends a normalized screen-select rectangle during remote control.
func (s *Service) SetScreenSelectHandler(fn func(x, y, w, h float64)) {
	s.remote.mu.Lock()
	s.remote.screen.onSelect = fn
	s.remote.mu.Unlock()
}

// HandleScreenSelect validates normalized coordinates and invokes the
// registered screen-select callback asynchronously.
func (s *Service) HandleScreenSelect(x, y, w, h float64) bool {
	if !validNormalizedRect(x, y, w, h) {
		return false
	}
	s.remote.mu.Lock()
	fn := s.remote.screen.onSelect
	s.remote.mu.Unlock()
	if fn == nil {
		return false
	}
	go fn(x, y, w, h)
	return true
}

func (screen *screenSession) running() bool {
	select {
	case <-screen.started:
		return screen.cancel != nil
	default:
		return false
	}
}

func (s *Service) SetScreenStreamer(streamer domain.ScreenStreamer) {
	s.remote.mu.Lock()
	defer s.remote.mu.Unlock()
	s.stopScreenLocked()
	s.remote.screen = screenSession{streamer: streamer}
	s.mu.Lock()
	current := s.remotePeerLocked()
	s.mu.Unlock()
	s.syncScreenLocked(current)
}

func (s *Service) SetScreenPermission(granted bool) {
	s.remote.mu.Lock()
	defer s.remote.mu.Unlock()
	screen := &s.remote.screen
	if screen.permission == granted {
		return
	}
	screen.permission = granted
	if !granted && screen.cancel != nil {
		s.stopScreenLocked()
		return
	}
	screen.sendState()
}

func (s *Service) syncScreenLocked(current *peer) {
	screen := &s.remote.screen
	if screen.peer != current {
		s.stopScreenLocked()
		resetLatestBWEBitrate()
		screen.peer = current
		screen.lastCaps = domain.ScreenClientStats{}
		screen.lastStatsLog = ""
		screen.activeMaxEdge = 0
		screen.activeManual = false
		screen.clearPending()
		if screen.streamer != nil {
			if caps, ok := screen.streamer.(clientCapsReceiver); ok {
				caps.SetClientCaps(domain.ScreenClientStats{})
			}
		}
		if current != nil && screen.streamer != nil {
			screen.permission = screen.streamer.HasPermission()
		}
		screen.sendState()
	}
	if !s.remote.enabled {
		s.stopScreenLocked()
	}
}

func sendScreenState(p *peer, available, permission bool, status domain.ScreenStreamStatus) {
	if status.Zoom <= 0 {
		status.Zoom = 1
	}
	payload := map[string]any{
		"type": "screen-state", "active": status.Active, "available": available, "permission": permission,
		"codec": status.Codec, "width": status.Width, "height": status.Height, "fps": status.FPS, "tier": status.Tier,
		"zoom": status.Zoom, "follow": status.FollowCursor, "cursorSep": status.CursorSep,
	}
	if len(status.Displays) > 0 {
		payload["displays"] = status.Displays
	}
	data, _ := json.Marshal(payload)
	_ = p.control.SendText(string(data))
}

type screenCursorMessage struct {
	Type string `json:"type"`
	domain.ScreenCursorState
}

func sendScreenCursor(p *peer, state domain.ScreenCursorState) {
	if p == nil || p.control == nil || p.control.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	state.Shape = domain.NormalizeScreenCursorShape(state.Shape)
	data, err := json.Marshal(screenCursorMessage{
		Type:              "screen-cursor",
		ScreenCursorState: state,
	})
	if err == nil {
		_ = p.control.SendText(string(data))
	}
}

func sendScreenDiag(p *peer, screen *screenSession) {
	if p == nil || p.control == nil || p.control.ReadyState() != webrtc.DataChannelStateOpen || screen == nil || screen.streamer == nil {
		return
	}
	status := screen.streamer.Status()
	codec := status.Codec
	if codec == "" {
		codec = p.video.codec
	}
	tier := status.Tier
	ceiling := screenCeilingTier(screen.activeMaxEdge, p.video.codec, p.video.level)
	maxEdge := screen.activeMaxEdge
	if maxEdge <= 0 {
		maxEdge = screenTierSpecs[ceiling].edge
	}
	bwe := int(latestBWEBitrate.Load())
	base := screenTierBaseBitrate(tier, codec)
	scale := 1.0
	target := base
	if bwe > 0 && base > 0 && bwe < base {
		minScale := 0.55
		if screen.activeManual {
			minScale = 0.70
		}
		scale = max(minScale, float64(bwe)/float64(base))
		target = max(800_000, int(float64(base)*scale))
	}
	if dp, ok := screen.streamer.(screenDiagProvider); ok {
		b, tgt, sc, me, t, ct := dp.ScreenDiagSnapshot()
		if b > 0 {
			bwe = b
		}
		if tgt > 0 {
			target = tgt
		}
		if sc > 0 {
			scale = sc
		}
		if me > 0 {
			maxEdge = me
		}
		if t >= 0 {
			tier = t
		}
		if ct >= 0 {
			ceiling = ct
		}
	}
	data, err := json.Marshal(screenDiagMessage{
		Type:             "screen-diag",
		BWEBitrateBps:    bwe,
		TargetBitrateBps: target,
		BitrateScale:     math.Round(scale*100) / 100,
		MaxEdge:          maxEdge,
		Tier:             tier,
		CeilingTier:      ceiling,
	})
	if err == nil {
		_ = p.control.SendText(string(data))
	}
}

func (screen *screenSession) sendState() {
	if screen.peer == nil || screen.streamer == nil {
		return
	}
	status := screen.streamer.Status()
	if !screen.running() {
		status.Active = false
	}
	sendScreenState(screen.peer, screen.peer.video.track != nil, screen.permission, status)
}

func (s *Service) updateScreen(ctx context.Context, status domain.ScreenStreamStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	s.state.ScreenSharing = status.Active
	s.state.ScreenCodec = string(status.Codec)
	s.state.ScreenWidth, s.state.ScreenHeight, s.state.ScreenFPS = status.Width, status.Height, status.FPS
	s.notifyLocked()
}

func (s *Service) StopScreenShare() {
	s.remote.mu.Lock()
	defer s.remote.mu.Unlock()
	s.stopScreenLocked()
}

func (s *Service) stopScreenLocked() {
	if s.clearScreenLocked() {
		s.remote.screen.sendState()
	}
}

func (s *Service) clearScreenLocked() bool {
	screen := &s.remote.screen
	if screen.cancel == nil {
		return false
	}
	screen.cancel()
	screen.cancel = nil
	s.updateScreen(context.Background(), domain.ScreenStreamStatus{})
	<-screen.started
	screen.started = nil
	if cs, ok := screen.streamer.(cursorStreamer); ok {
		cs.SetCursorCallback(nil)
		cs.SetCursorSeparation(false)
	}
	_ = screen.streamer.Stop()
	screen.activeMaxEdge = 0
	screen.activeManual = false
	screen.clearPending()
	resetLatestBWEBitrate()
	return true
}

func screenError(dc *webrtc.DataChannel, code string) {
	data, _ := json.Marshal(map[string]string{"type": "remote-error", "code": code})
	_ = dc.SendText(string(data))
}

func (s *Service) dispatchScreen(room *pairing, p *peer, dc *webrtc.DataChannel, msg remoteCommand) {
	s.remote.mu.Lock()
	defer s.remote.mu.Unlock()
	s.mu.Lock()
	valid := s.room == room && s.remotePeerLocked() == p && p.control == dc
	s.mu.Unlock()
	if !valid {
		s.mu.Lock()
		replyNotReady := s.room == room && p != nil && p.control == dc && dc != nil && dc.ReadyState() == webrtc.DataChannelStateOpen
		hasStreamer := s.remote.screen.streamer != nil
		s.mu.Unlock()
		if replyNotReady && msg.Type == "screen" && msg.Action == "start" {
			log.Printf("phonemic: screen start rejected: peer not ready (streamer=%v)", hasStreamer)
			screenError(dc, "screen_not_ready")
		}
		return
	}
	s.syncScreenLocked(p)
	screen := &s.remote.screen
	switch {
	case msg.Action == "transport":
		screen.sendState()
	case msg.Action == "stop":
		s.stopScreenLocked()
	case msg.Type == "screen-stats":
		screen.cacheClientCaps(msg.Stats)
		if screen.running() {
			screen.streamer.UpdateStats(msg.Stats)
			sendScreenDiag(p, screen)
		}
		if screen.lastStatsLog == "" || msg.Stats.ZeroCopy != screen.lastCaps.ZeroCopy || msg.Stats.HEVCMain10 != screen.lastCaps.HEVCMain10 || msg.Stats.HEVCMain444 != screen.lastCaps.HEVCMain444 || msg.Stats.MaxRefreshHz != screen.lastCaps.MaxRefreshHz {
			screen.lastCaps = msg.Stats
			screen.lastStatsLog = "logged"
			log.Printf("phonemic: screen client caps zeroCopy=%v maxRefreshHz=%d hevcMain10=%v hevcMain444=%v (active=%v fps=%.1f)", msg.Stats.ZeroCopy, msg.Stats.MaxRefreshHz, msg.Stats.HEVCMain10, msg.Stats.HEVCMain444, screen.running(), msg.Stats.FPS)
		}
	case screen.cancel != nil && !screen.running():
		if msg.Action == "zoom" {
			screen.recordPendingZoom(msg)
		}
		return
	case msg.Type == "screen-select":
		if validNormalizedRect(msg.SelectX, msg.SelectY, msg.SelectW, msg.SelectH) && screen.onSelect != nil {
			fn := screen.onSelect
			x, y, w, h := msg.SelectX, msg.SelectY, msg.SelectW, msg.SelectH
			go fn(x, y, w, h)
		}
	case msg.Action == "keyframe":
		if screen.cancel != nil {
			screen.streamer.RequestKeyframe()
		}
	case !s.remote.enabled:
		log.Printf("phonemic: screen %s rejected: remote disabled", msg.Action)
		screenError(dc, "disabled")
	case screen.streamer == nil || p.video.track == nil:
		log.Printf("phonemic: screen %s rejected: streamer=%v track=%v", msg.Action, screen.streamer != nil, p.video.track != nil)
		screenError(dc, "screen_unavailable")
	case !screen.streamer.HasPermission():
		log.Printf("phonemic: screen %s rejected: permission required", msg.Action)
		screen.permission = false
		screenError(dc, "screen_permission_required")
		if screen.cancel != nil {
			s.stopScreenLocked()
		} else {
			screen.sendState()
		}
	case msg.Action == "select-display":
		if w, ok := screen.streamer.(wakeRecoverer); ok {
			go func() { _ = w.WakeDisplay() }()
		}
		if dcCtrl, ok := screen.streamer.(displayController); ok {
			_ = dcCtrl.SelectDisplay(msg.DisplayID)
		} else {
			screen.sendState()
		}
	case msg.Action == "solo-display":
		if w, ok := screen.streamer.(wakeRecoverer); ok {
			go func() { _ = w.WakeDisplay() }()
		}
		if dcCtrl, ok := screen.streamer.(displayController); ok {
			_ = dcCtrl.SoloDisplay(msg.DisplayID)
		} else {
			screen.sendState()
		}
	case msg.Action == "restore-displays":
		if w, ok := screen.streamer.(wakeRecoverer); ok {
			go func() { _ = w.WakeDisplay() }()
		}
		if dcCtrl, ok := screen.streamer.(displayController); ok {
			_ = dcCtrl.RestoreAllDisplays()
		} else {
			screen.sendState()
		}
	case msg.Action == "zoom" && screen.cancel != nil:
		screen.clearPending()
		s.remote.maybeWakeDisplay(time.Now())
		if msg.HasCursorSep {
			if cs, ok := screen.streamer.(cursorStreamer); ok {
				cs.SetCursorSeparation(msg.CursorSep)
			}
		}
		if msg.MaxEdge > 0 {
			screen.activeMaxEdge = msg.MaxEdge
			screen.activeManual = !msg.HasManualQuality || msg.ManualQuality
		}
		applyQualityOption(screen.streamer, msg.MaxEdge, msg.HasManualQuality, msg.ManualQuality)
		if zoomer, ok := screen.streamer.(zoomStreamer); ok {
			zoomer.SetZoom(msg.Zoom, msg.Follow)
		} else {
			screen.sendState()
		}
	case msg.Action == "zoom":
		screen.recordPendingZoom(msg)
		screen.sendState()
	case screen.cancel != nil:
		screen.sendState()
	default:
		hasCS, pendingCS, pendingQuality, pendingHasManual, pendingManual, hasZoom, pendingZoom, pendingFollow := screen.takePending()
		cursorSep := msg.CursorSep
		if hasCS {
			cursorSep = pendingCS
		}
		maxEdge, hasManual, manual := msg.MaxEdge, msg.HasManualQuality, msg.ManualQuality
		if pendingQuality > 0 {
			maxEdge, hasManual, manual = pendingQuality, pendingHasManual, pendingManual
		}
		zoom, follow := msg.Zoom, msg.Follow
		if hasZoom {
			zoom, follow = pendingZoom, pendingFollow
		}
		if cs, ok := screen.streamer.(cursorStreamer); ok {
			cs.SetCursorSeparation(cursorSep)
		}
		if maxEdge > 0 {
			screen.activeMaxEdge = maxEdge
			screen.activeManual = !hasManual || manual
		}
		applyQualityOption(screen.streamer, maxEdge, hasManual, manual)
		if zoomer, ok := screen.streamer.(zoomStreamer); ok {
			zoomer.SetZoom(zoom, follow)
		}
		s.startScreenLocked(p)
	}
}

func (s *Service) startScreenLocked(p *peer) {
	screen := &s.remote.screen
	resetLatestBWEBitrate()
	ctx, cancel := context.WithCancel(p.ctx)
	screen.cancel, screen.permission = cancel, true
	screen.started = make(chan struct{})
	go s.startScreen(ctx, p, screen.streamer, screen.started)
}

func (s *Service) startScreen(ctx context.Context, p *peer, streamer domain.ScreenStreamer, started chan struct{}) {
	if cs, ok := streamer.(cursorStreamer); ok {
		cs.SetCursorCallback(func(state domain.ScreenCursorState) {
			if ctx.Err() == nil {
				sendScreenCursor(p, state)
			}
		})
	}
	video := p.video
	pacer := newScreenPacer(ctx, video.track, video.codec, video.sequencer, video.rtpClock, func() {
		if ctx.Err() == nil {
			streamer.RequestKeyframe()
		}
	})
	for _, ext := range video.trackBindExtensions(p) {
		if ext.URI == playoutDelayURI {
			pacer.SetPlayoutDelayExtensionID(uint8(ext.ID))
		}
	}
	context.AfterFunc(ctx, pacer.Close)
	var lastAppliedBWE atomic.Int64
	onSample := func(sample domain.ScreenSample) {
		if ctx.Err() == nil {
			pacer.Send(sample)
			if bps := latestBWEBitrate.Load(); bps > 0 && lastAppliedBWE.Swap(bps) != bps {
				if bwe, ok := streamer.(bweReceiver); ok {
					bwe.ApplyBWE(int(bps))
				}
				pacer.SetBitrate(int(bps))
			}
		}
	}
	onStatus := func(status domain.ScreenStreamStatus) {
		if ctx.Err() != nil {
			return
		}
		if !status.Active {
			go func() {
				s.remote.mu.Lock()
				defer s.remote.mu.Unlock()
				if ctx.Err() == nil {
					log.Printf("phonemic: screen became inactive (codec=%s size=%dx%d), sending screen_unavailable", status.Codec, status.Width, status.Height)
					screenError(p.control, "screen_unavailable")
					s.clearScreenLocked()
				}
			}()
			return
		}
		// Scale pacer ceiling with resolution/fps tier so high-bitrate streams
		// stay smooth without artificial throttling.
		estBps := 12_000_000
		switch {
		case status.Tier >= 5:
			estBps = 32_000_000
		case status.Tier >= 4:
			estBps = 22_000_000
		case status.Tier >= 3:
			estBps = 14_000_000
		}
		pacer.SetBitrate(estBps)
		s.updateScreen(ctx, status)
		if ctx.Err() == nil {
			go sendScreenState(p, true, true, status)
		}
	}
	// Wake sleeping displays synchronously before starting capture to avoid
	// racing SCShareableContent against WindowServer display wake-up.
	if w, ok := streamer.(wakeRecoverer); ok && ctx.Err() == nil {
		if wakeErr := w.WakeDisplay(); wakeErr != nil {
			log.Printf("phonemic: wake display before screen start: %v", wakeErr)
		}
	}
	// Apply any zoom/quality/cursorSep changes that arrived during WakeDisplay
	// before creating the capture session and encoder.
	var preHasCS, preCS, preHasManual, preManual, preHasZoom, preFollow bool
	var preQuality int
	var preZoom float64
	if ctx.Err() == nil {
		s.remote.mu.Lock()
		if s.remote.screen.started == started && s.remote.screen.cancel != nil {
			preHasCS, preCS, preQuality, preHasManual, preManual, preHasZoom, preZoom, preFollow = s.remote.screen.takePending()
			if preQuality > 0 {
				s.remote.screen.activeMaxEdge = preQuality
				s.remote.screen.activeManual = !preHasManual || preManual
			}
		}
		s.remote.mu.Unlock()
		applyPendingScreenOptions(streamer, preHasCS, preCS, preQuality, preHasManual, preManual, preHasZoom, preZoom, preFollow)
	}
	var err error
	if limited, ok := streamer.(levelStreamer); ok && video.codec == domain.ScreenCodecH264 {
		err = limited.StartWithLevel(ctx, video.codec, video.level, onSample, onStatus)
	} else {
		err = streamer.Start(ctx, video.codec, onSample, onStatus)
	}
	close(started)
	if err != nil {
		s.remote.mu.Lock()
		defer s.remote.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		log.Printf("phonemic: screen start failed (codec=%s level=%d): %v", video.codec, video.level, err)
		screenError(p.control, "screen_unavailable")
		s.clearScreenLocked()
		return
	}
	// Apply any zoom/quality/cursorSep changes that arrived while Start was in flight.
	var postHasCS, postCS, postHasManual, postManual, postHasZoom, postFollow bool
	var postQuality int
	var postZoom float64
	if ctx.Err() == nil {
		s.remote.mu.Lock()
		if s.remote.screen.started == started && s.remote.screen.cancel != nil {
			postHasCS, postCS, postQuality, postHasManual, postManual, postHasZoom, postZoom, postFollow = s.remote.screen.takePending()
			if postQuality > 0 {
				s.remote.screen.activeMaxEdge = postQuality
				s.remote.screen.activeManual = !postHasManual || postManual
			}
		}
		s.remote.mu.Unlock()
		applyPendingScreenOptions(streamer, postHasCS, postCS, postQuality, postHasManual, postManual, postHasZoom, postZoom, postFollow)
	}
}

func (t *screenTrack) trackBindExtensions(p *peer) []webrtc.RTPHeaderExtensionParameter {
	for _, sender := range p.pc.GetSenders() {
		if sender.Track() == t.track {
			return sender.GetParameters().HeaderExtensions
		}
	}
	return nil
}
