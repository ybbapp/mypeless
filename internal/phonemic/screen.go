package phonemic

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"log"
	"math"
	"strings"
	"sync/atomic"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/screenudp"
)

type screenTrack struct {
	track *webrtc.TrackLocalStaticRTP
	codec domain.ScreenCodec
	level int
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
				video := screenTrack{track: track, codec: domain.ScreenCodecHEVC}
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
	started      chan struct{}
	transport    string
	udp          *screenudp.Session
	udpPtr       *atomic.Pointer[screenudp.Session]
	udpKey       []byte
	onSelect       func(x, y, w, h float64)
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

func sendScreenState(p *peer, available, permission bool, status domain.ScreenStreamStatus, transport string, udpPort int, udpKey string) {
	if status.Zoom <= 0 {
		status.Zoom = 1
	}
	payload := map[string]any{
		"type": "screen-state", "active": status.Active, "available": available, "permission": permission,
		"codec": status.Codec, "width": status.Width, "height": status.Height, "fps": status.FPS, "tier": status.Tier,
		"zoom": status.Zoom, "follow": status.FollowCursor, "cursorSep": status.CursorSep,
	}
	if transport == "udp_fec" {
		payload["transport"] = transport
		if udpPort > 0 && udpKey != "" {
			payload["udpPort"] = udpPort
			payload["udpKey"] = udpKey
		}
	}
	if len(status.Displays) > 0 {
		payload["displays"] = status.Displays
	}
	data, _ := json.Marshal(payload)
	_ = p.control.SendText(string(data))
}

func sendScreenStateUDP(p *peer, available, permission bool, status domain.ScreenStreamStatus, udp *screenudp.Session, key []byte) {
	if udp == nil || len(key) != 32 {
		sendScreenState(p, available, permission, status, "", 0, "")
		return
	}
	sendScreenState(p, available, permission, status, "udp_fec", udp.Addr().Port, base64.StdEncoding.EncodeToString(key))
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

func (screen *screenSession) sendState() {
	if screen.peer == nil || screen.streamer == nil {
		return
	}
	status := screen.streamer.Status()
	if !screen.running() {
		status.Active = false
	}
	if screen.transport == "udp_fec" && screen.udp != nil {
		payloadTransport := "udp_fec"
		if screen.udpKey != nil {
			// The key is only sent over the already authenticated control channel.
			data, _ := json.Marshal(map[string]any{"type": "screen-state", "active": status.Active, "available": screen.peer.video.track != nil, "permission": screen.permission, "codec": status.Codec, "width": status.Width, "height": status.Height, "fps": status.FPS, "tier": status.Tier, "zoom": status.Zoom, "follow": status.FollowCursor, "cursorSep": status.CursorSep, "transport": payloadTransport, "udpPort": screen.udp.Addr().Port, "udpKey": base64.StdEncoding.EncodeToString(screen.udpKey)})
			_ = screen.peer.control.SendText(string(data))
			return
		}
	}
	if screen.transport == "udp_fec" && screen.udp != nil {
		sendScreenStateUDP(screen.peer, screen.peer.video.track != nil, screen.permission, status, screen.udp, screen.udpKey)
		return
	}
	sendScreenState(screen.peer, screen.peer.video.track != nil, screen.permission, status, screen.transport, 0, "")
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
	if screen.udp != nil {
		_ = screen.udp.Close()
		screen.udp = nil
		if screen.udpPtr != nil {
			screen.udpPtr.Store(nil)
		}
		screen.udpKey = nil
	}
	screen.transport = "webrtc"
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
		if msg.Transport == "webrtc" {
			if screen.udp != nil {
				_ = screen.udp.Close()
				screen.udp = nil
				if screen.udpPtr != nil {
					screen.udpPtr.Store(nil)
				}
				screen.udpKey = nil
			}
			screen.transport = "webrtc"
		}
		screen.sendState()
	case msg.Action == "stop":
		s.stopScreenLocked()
	case msg.Type == "screen-stats":
		screen.cacheClientCaps(msg.Stats)
		if screen.running() {
			screen.streamer.UpdateStats(msg.Stats)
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
		if msg.Transport == "udp_fec" {
			screen.transport = "udp_fec"
		} else if msg.Transport == "webrtc" {
			screen.transport = "webrtc"
		}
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
		applyQualityOption(screen.streamer, maxEdge, hasManual, manual)
		if zoomer, ok := screen.streamer.(zoomStreamer); ok {
			zoomer.SetZoom(zoom, follow)
		}
		s.startScreenLocked(p)
	}
}

func (s *Service) startScreenLocked(p *peer) {
	screen := &s.remote.screen
	if screen.transport == "udp_fec" && screen.udp == nil {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err == nil {
			if udp, err := screenudp.Listen(screenudp.Config{Key: key}); err == nil {
				screen.udp, screen.udpKey = udp, key
				if screen.udpPtr != nil {
					screen.udpPtr.Store(udp)
				}
				go func() { _ = udp.WaitForPeer(5 * time.Second) }()
			} else {
				screen.transport = "webrtc"
			}
		} else {
			screen.transport = "webrtc"
		}
	}
	if screen.udpPtr == nil {
		screen.udpPtr = &atomic.Pointer[screenudp.Session]{}
	}
	screen.udpPtr.Store(screen.udp)
	udpPtr := screen.udpPtr
	resetLatestBWEBitrate()
	ctx, cancel := context.WithCancel(p.ctx)
	screen.cancel, screen.permission = cancel, true
	screen.started = make(chan struct{})
	go s.startScreen(ctx, p, screen.streamer, screen.started, udpPtr)
}

func (s *Service) startScreen(ctx context.Context, p *peer, streamer domain.ScreenStreamer, started chan struct{}, udpPtr *atomic.Pointer[screenudp.Session]) {
	if cs, ok := streamer.(cursorStreamer); ok {
		cs.SetCursorCallback(func(state domain.ScreenCursorState) {
			if ctx.Err() == nil {
				sendScreenCursor(p, state)
			}
		})
	}
	video := p.video
	udpCodec := uint8(0)
	if video.codec == domain.ScreenCodecHEVC {
		udpCodec = 1
	}
	pacer := newScreenPacer(ctx, video.track, video.codec, func() {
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
			var udp *screenudp.Session
			if udpPtr != nil {
				udp = udpPtr.Load()
			}
			if udp != nil && udp.HasPeer() {
				_ = udp.Send(screenudp.Frame{Codec: udpCodec, Keyframe: sample.Keyframe, Timestamp: time.Now(), Payload: sample.Data})
			} else {
				pacer.Send(sample)
			}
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
			go func() {
				s.remote.mu.Lock()
				udp, key := s.remote.screen.udp, s.remote.screen.udpKey
				s.remote.mu.Unlock()
				sendScreenStateUDP(p, true, true, status, udp, key)
			}()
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
