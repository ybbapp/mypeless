package mobileapp

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"math/rand/v2"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	keyboardHeightCompact  = "compact"
	keyboardHeightStandard = "standard"
	keyboardHeightTall     = "tall"
	keyboardHeightExtra    = "extra"
)

func normalizeKeyboardHeight(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case keyboardHeightCompact:
		return keyboardHeightCompact
	case keyboardHeightStandard:
		return keyboardHeightStandard
	case keyboardHeightTall:
		return keyboardHeightTall
	case keyboardHeightExtra:
		return keyboardHeightExtra
	default:
		return keyboardHeightStandard
	}
}

const (
	screenQualityAuto        = "auto"
	screenQualitySmooth      = "smooth"
	screenQualityHD          = "hd"
	screenQualityUltra       = "ultra"
	currentScreenZoomVersion = 2
)

const (
	screenTransportWebRTC = "webrtc"
	screenTransportUDPFEC = "udp_fec"
)

func normalizeScreenQuality(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case screenQualitySmooth:
		return screenQualitySmooth
	case screenQualityHD:
		return screenQualityHD
	case screenQualityUltra:
		return screenQualityUltra
	default:
		return screenQualityAuto
	}
}

func normalizeScreenTransport(_ string) string {
	// Direct UDP·FEC is retired from the product path pending protocol fixes;
	// force any persisted "udp_fec" preference back to WebRTC so older devices
	// never eat the 300ms fallback timeout or drop >64KB keyframes.
	return screenTransportWebRTC
}

type preferences struct {
	EdgeArrowsEnabled         bool    `json:"edgeArrowsEnabled"`
	FullscreenVirtualTrackpad bool    `json:"fullscreenVirtualTrackpad"`
	Theme                     string  `json:"theme"`
	KeyboardHeight            string  `json:"keyboardHeight,omitempty"`
	AICandidateEnabled        bool    `json:"aiCandidateEnabled"`
	PreferSystemKeyboard      bool    `json:"preferSystemKeyboard,omitempty"`
	FullscreenMirrorHand      bool    `json:"fullscreenMirrorHand,omitempty"`
	ScreenZoom                float64 `json:"screenZoom,omitempty"`
	ScreenZoomLevel           float64 `json:"screenZoomLevel,omitempty"`
	ScreenZoomCustom          bool    `json:"screenZoomCustom,omitempty"`
	ScreenZoomVersion         int     `json:"screenZoomVersion,omitempty"`
	ScreenQuality             string  `json:"screenQuality,omitempty"`
	ScreenTransport           string  `json:"screenTransport,omitempty"`
	KeepAlive                 bool    `json:"keepAlive"`
	CallKitKeepAlive          bool    `json:"callKitKeepAlive"`
	ProximityAudio            bool    `json:"proximityAudio"`
	KeepScreenOn              bool    `json:"keepScreenOn"`
	HapticsEnabled            bool    `json:"hapticsEnabled"`
	OLEDAutoBlackout          bool    `json:"oledAutoBlackout"`
	NaturalScroll             bool    `json:"naturalScroll"`
	DebugModeUnlocked         bool    `json:"debugModeUnlocked,omitempty"`
}

// screenQualityUIState holds ephemeral quality-menu, technical-metrics HUD,
// and Settings version-tap unlock state per *app without modifying app.go.
type screenQualityUIState struct {
	qualityMenuOpen atomic.Bool
	metricsHUDOpen  atomic.Bool
	metricsTick     *ui.Signal[int]
	menuTick        *ui.Signal[int]
	versionTapCount int
	versionTapAt    time.Time
	metricsOverride *screenHUDMetrics
}

var (
	screenQualityUIMu    sync.Mutex
	screenQualityUIStore = map[*app]*screenQualityUIState{}
)

func screenQualityUIFor(a *app) *screenQualityUIState {
	screenQualityUIMu.Lock()
	defer screenQualityUIMu.Unlock()
	if st, ok := screenQualityUIStore[a]; ok {
		return st
	}
	st := &screenQualityUIState{
		metricsTick: ui.NewSignal(0),
		menuTick:    ui.NewSignal(0),
	}
	screenQualityUIStore[a] = st
	return st
}

func decodePreferences(data []byte) preferences {
	defaults := preferences{FullscreenVirtualTrackpad: true, Theme: "auto", KeyboardHeight: keyboardHeightStandard, AICandidateEnabled: true, ScreenQuality: screenQualityAuto, ScreenTransport: screenTransportWebRTC, KeepAlive: true, CallKitKeepAlive: true, ProximityAudio: true, KeepScreenOn: true, HapticsEnabled: true, NaturalScroll: true}
	prefs := defaults
	if json.Unmarshal(data, &prefs) != nil {
		defaults.ScreenZoomVersion = currentScreenZoomVersion
		return defaults
	}
	if prefs.ScreenZoomVersion < currentScreenZoomVersion {
		if prefs.ScreenZoomCustom && math.Abs(prefs.ScreenZoomLevel-1.6) < 0.05 {
			prefs.ScreenZoomCustom = false
		}
		prefs.ScreenZoomVersion = currentScreenZoomVersion
	}
	if prefs.Theme != "dark" && prefs.Theme != "light" {
		prefs.Theme = "auto"
	}
	prefs.KeyboardHeight = normalizeKeyboardHeight(prefs.KeyboardHeight)
	prefs.ScreenQuality = normalizeScreenQuality(prefs.ScreenQuality)
	prefs.ScreenTransport = normalizeScreenTransport(prefs.ScreenTransport)
	return prefs
}

type silentHaptics struct{}

func (silentHaptics) Light()     {}
func (silentHaptics) Medium()    {}
func (silentHaptics) Success()   {}
func (silentHaptics) Selection() {}

func (remote *app) applyHaptics() {
	remote.pad.haptic = remote.driver
	if !remote.prefs.HapticsEnabled {
		remote.pad.haptic = silentHaptics{}
	}
}

func (remote *app) loadPreferences(data []byte) {
	remote.prefs = decodePreferences(data)
	remote.applyHaptics()
	remote.pad.directions = remote.prefs.EdgeArrowsEnabled
	remote.pad.invertScroll = !remote.prefs.NaturalScroll
	if !remote.prefs.FullscreenVirtualTrackpad {
		remote.desktop.vpad.reset()
		if remote.desktop.surface != nil {
			remote.desktop.surface.Repaint()
		}
	}
	remote.syncIMEPrefs()
}

func (remote *app) savePreferences() {
	remote.prefs.KeyboardHeight = normalizeKeyboardHeight(remote.prefs.KeyboardHeight)
	remote.prefs.ScreenQuality = normalizeScreenQuality(remote.prefs.ScreenQuality)
	remote.prefs.ScreenTransport = normalizeScreenTransport(remote.prefs.ScreenTransport)
	remote.prefs.ScreenZoomVersion = currentScreenZoomVersion
	remote.applyHaptics()
	remote.pad.directions = remote.prefs.EdgeArrowsEnabled
	remote.pad.invertScroll = !remote.prefs.NaturalScroll
	if !remote.prefs.FullscreenVirtualTrackpad {
		remote.desktop.vpad.reset()
		if remote.desktop.surface != nil {
			remote.desktop.surface.Repaint()
		}
	}
	if remote.window != nil {
		data, _ := json.Marshal(remote.prefs)
		if mygo.Secrets.Set("mobile-prefs", data) != nil {
			remote.status = "设置未能保存"
		}
	}
	remote.syncPower()
	remote.refresh()
}

type powerState struct {
	alive, micKeepAlive, standbyOff, callKit, proximity, screen bool
	host                                                        string
}

func (remote *app) suppressProximitySensor() bool {
	return remote.desktop.open || (remote.desktop.viewportW > 0 && remote.desktop.viewportW > remote.desktop.viewportH)
}

func (remote *app) currentPowerState() powerState {
	active := remote.connected || remote.connecting
	standbyOff := remote.isStandbyOff()
	alive := active && remote.prefs.KeepAlive
	micKeepAlive := alive && !standbyOff
	return powerState{
		alive:        alive,
		micKeepAlive: micKeepAlive,
		standbyOff:   standbyOff,
		callKit:      micKeepAlive && remote.prefs.CallKitKeepAlive,
		proximity:    micKeepAlive && remote.prefs.ProximityAudio && !remote.suppressProximitySensor(),
		screen:       active && remote.prefs.KeepScreenOn,
		host:         remote.info.HostName,
	}
}

func (remote *app) syncPower() {
	if remote.power == nil {
		return
	}
	select {
	case <-remote.power:
	default:
	}
	remote.power <- remote.currentPowerState()
}

func shouldSyncPowerOnHostInfo(goos string, prefs preferences) bool {
	return goos == "ios" && prefs.KeepAlive && prefs.CallKitKeepAlive
}

func (remote *app) managePower(states <-chan powerState) {
	plugin := mygo.Native("remoteinput")
	var (
		hasLastKeepAlive bool
		lastAlive        bool
		lastMicKeepAlive bool
		lastStandbyOff   bool
		lastProximity    bool
		lastKeepAliveErr bool
	)
	for state := range states {
		skipKeepAlive := runtime.GOOS != "ios" &&
			hasLastKeepAlive &&
			!lastKeepAliveErr &&
			state.alive == lastAlive &&
			state.micKeepAlive == lastMicKeepAlive &&
			state.standbyOff == lastStandbyOff &&
			state.proximity == lastProximity
		if !skipKeepAlive {
			err := plugin.Call(context.Background(), "keepAlive", map[string]any{
				"enabled":      state.alive,
				"micKeepAlive": state.micKeepAlive,
				"standbyOff":   state.standbyOff,
				"callKit":      state.callKit,
				"proximity":    state.proximity,
				"host":         state.host,
			}, nil)
			hasLastKeepAlive = true
			lastAlive = state.alive
			lastMicKeepAlive = state.micKeepAlive
			lastStandbyOff = state.standbyOff
			lastProximity = state.proximity
			lastKeepAliveErr = err != nil
			remote.window.Update(func() { remote.powerFailed = state.alive && err != nil; remote.refresh() })
		}
		_ = plugin.Call(context.Background(), "keepScreenOn", map[string]bool{"enabled": state.screen}, nil)
	}
}

func (remote *app) hide() {
	remote.hostMenuOpen = false
	remote.closeQualityMenu()
	remote.closeClipboardSheet()
	remote.dismissKeyboard()
	remote.releaseModifiersOnBackground()
	remote.releaseBackspace()
	if !remote.prefs.KeepAlive {
		remote.cleanupVoice()
		remote.disarmMic()
		remote.micReason = "locked"
	}
	now := time.Now()
	if remote.now != nil {
		now = remote.now()
	}
	remote.pad.release(now, true)
	remote.desktop.vpad.reset()
	remote.pad.velocity = point{}
	remote.pad.smoothVel = point{}
	remote.pad.travelDist = 0
	remote.pad.scrollVelocity = point{}
	remote.pad.released = time.Time{}
	remote.syncVolumeControl()
	remote.resetVolumeHUD()
	remote.lock()
	remote.closeCamera()
	remote.refresh()
}

const (
	retryBaseDelay      = time.Second
	retryShortMaxDelay  = 15 * time.Second
	retryLongMaxDelay   = 60 * time.Second
	retryLongThreshold  = 5
	retryJitterFraction = 0.20
)

func nextRetryBase(prev time.Duration, streak int) time.Duration {
	limit := retryShortMaxDelay
	if streak >= retryLongThreshold {
		limit = retryLongMaxDelay
	}
	next := max(retryBaseDelay, prev*2)
	return min(limit, next)
}

func applyRetryJitter(base time.Duration, unit float64) time.Duration {
	if base <= 0 {
		return 0
	}
	if unit < 0 {
		unit = 0
	} else if unit > 1 {
		unit = 1
	}
	// Maps [0, 1] -> [1 - retryJitterFraction, 1 + retryJitterFraction].
	factor := (1 - retryJitterFraction) + unit*(2*retryJitterFraction)
	return time.Duration(math.Round(float64(base) * factor))
}

func (remote *app) resetBackoff() {
	remote.backoff = 0
	remote.failStreak = 0
	remote.lastRetryDelay = 0
}

func (remote *app) failed(err error) {
	if j := remote.share(); j.active() {
		remote.disconnect()
		return
	}
	if errors.Is(err, errPending) || errors.Is(err, errDenied) {
		logConn("session stopped: %v", err)
		remote.disconnect()
		remote.status = err.Error()
		return
	}
	remote.generation++
	remote.resetPeer()
	remote.clearModifiers()
	remote.reconnecting = true
	remote.status = ""
	remote.failStreak++
	remote.backoff = nextRetryBase(remote.backoff, remote.failStreak)
	unit := rand.Float64()
	if remote.retryRand != nil {
		unit = remote.retryRand()
	}
	delay := applyRetryJitter(remote.backoff, unit)
	remote.lastRetryDelay = delay
	logConn("session failed (streak=%d): %v; next retry in %s (base=%s)", remote.failStreak, err, delay, remote.backoff)
	generation := remote.generation
	if remote.window != nil {
		remote.retry = time.AfterFunc(delay, func() {
			remote.window.Update(func() {
				if generation == remote.generation && remote.share()==nil {
					remote.dial()
				}
			})
		})
	}
}

func (remote *app) hasControl() bool { return remote.control.Type == "" || remote.control.IsController }

func (remote *app) updateControl(message event, now time.Time) {
	hadControl := remote.hasControl()
	losingControl := message.Type != "" && !message.IsController
	if losingControl {
		remote.pad.release(now, true)
	}
	remote.control = message
	if request := message.PendingRequest; request != nil {
		remote.deadline = now.Add(time.Duration(request.RemainingMS) * time.Millisecond)
	}
	if !remote.hasControl() {
		if remote.peer != nil {
			remote.packJob(packJob{op: "disconnect", peer: remote.peer.pack})
		}
		remote.dismissKeyboard()
		remote.clearModifiers()
		remote.releaseBackspace()
		remote.pendingStop = false
		remote.caption = event{}
		remote.captionAnim.reset()
		remote.bumpCaption()
		remote.resetVolumeHUD()
		remote.resetTouchBarAndMirror()
		remote.pad.release(now, true)
		remote.desktop.vpad.reset()
		remote.pad.released = time.Time{}
		remote.pad.velocity = point{}
		remote.pad.scrollVelocity = point{}
		remote.lock()
		remote.cleanupVoice()
		remote.clearDropQueue()
		remote.finishTransfer("")
	} else if !hadControl {
		remote.packRefresh(false)
		remote.status = ""
		remote.pad.haptic.Success()
		remote.setMuted(remote.muted)
	}
	remote.syncStandbyMicTimer()
	remote.syncPower()
	remote.syncMic()
	remote.syncVolumeControl()
	if remote.hasControl() {
		remote.maybeAutoOpenScreen()
	}
}

func (remote *app) remaining(now time.Time) int {
	return max(0, int(math.Ceil(remote.deadline.Sub(now).Seconds())))
}

func (remote *app) requestControl(now time.Time) {
	if remote.control.IsRequester {
		remote.control.IsRequester = false
		remote.control.PendingRequest = nil
		remote.pad.send(command{Type: "cancel-control-request"})
	} else {
		remote.noteVoiceActivity()
		remote.control.IsRequester = true
		remote.control.PendingRequest = &controlRequest{RemainingMS: 3000, TotalMS: 3000}
		remote.deadline = now.Add(3 * time.Second)
		remote.pad.send(command{Type: "request-control"})
	}
	remote.refresh()
}

func (remote *app) setMuted(muted bool) {
	remote.muted = muted
	remote.pad.send(command{Type: "mute-state", Muted: &muted})
	if remote.window != nil && remote.prefs.CallKitKeepAlive {
		go mygo.Native("remoteinput").Call(context.Background(), "setCallMuted", map[string]bool{"muted": muted}, nil)
	}
	remote.syncMic()
	remote.refresh()
}

func (remote *app) twoFingers(now time.Time, delta point, tap bool) {
	if !remote.connected || remote.reconnecting || remote.settings || remote.blackout || !remote.hasControl() {
		return
	}
	if remote.pad.threeFingerDragging || now.Before(remote.pad.threeFingerCoolUntil) {
		return
	}
	remote.lastActivity = now
	remote.gestureGen++
	remote.suppressUntil = now.Add(180 * time.Millisecond)
	remote.pad.release(now, true)
	if !tap && remote.desktop.open && remote.desktop.viewScale > viewportPanThreshold {
		remote.pad.velocity, remote.pad.scrollVelocity = point{}, point{}
		stage := remote.vpadStageRect()
		remote.desktop.vpad.reset()
		remote.desktop.panViewport(stage, delta.x, delta.y)
		return
	}
	remote.pad.twoFingers(delta, tap)
	if !tap {
		remote.pad.coolArrows(now, scrollCooldown)
		remote.pad.twoFingerScrollUntil = now.Add(360 * time.Millisecond)
	}
	if remote.padLoop != nil {
		remote.padLoop.Start()
	}
}

func (remote *app) handleTwoFingerGesture(now time.Time, phase string, cx, cy, spread, dx, dy float64, tap bool) {
	v := &remote.desktop
	if phase == "" {
		if !v.blockScroll(now) {
			remote.twoFingers(now, point{dx, dy}, tap)
		}
		return
	}
	if phase == "cancel" {
		remote.cancelTwoFingerGesture(now)
		v.vpad.onTwoFingerEnd(true, now)
		if v.surface != nil {
			v.surface.Repaint()
		}
		if remote.padLoop != nil {
			remote.padLoop.Start()
		}
		return
	}
	if !remote.connected || remote.reconnecting || remote.settings || remote.blackout || !remote.hasControl() {
		if phase == "end" {
			remote.cancelTwoFingerGesture(now)
			v.vpad.onTwoFingerEnd(true, now)
		}
		return
	}
	if remote.pad.threeFingerDragging || now.Before(remote.pad.threeFingerCoolUntil) {
		remote.cancelTwoFingerGesture(now)
		return
	}
	remote.lastActivity = now
	switch phase {
	case "begin":
		remote.gestureGen++
		remote.pad.release(now, true)
		allowPinch := v.open && v.notice == ""
		if allowPinch {
			v.cancelFallbackPinch()
			remote.pad.velocity, remote.pad.scrollVelocity = point{}, point{}
		}
		remote.twoFinger.begin(cx, cy, spread, now, allowPinch, v.viewScale)
		remote.twoFinger.localPan = allowPinch && v.viewScale > viewportPanThreshold
	case "move":
		previous := remote.twoFinger.lastCenter
		arbitrating := remote.twoFinger.state == twoFingerArbitrating
		action := remote.twoFinger.move(cx, cy, spread, now)
		switch action.kind {
		case twoFingerActionPinchPreview:
			if arbitrating {
				previous = remote.twoFinger.startCenter
			}
			stage := remote.vpadStageRect()
			from := remote.vpadLocalFromWindow(previous.x, previous.y)
			to := remote.vpadLocalFromWindow(cx, cy)
			v.vpad.reset()
			v.scaleViewport(stage, from, to, action.previewZoom)
			remote.maybeSyncAutoZoomQuality()
		case twoFingerActionScroll:
			if remote.twoFinger.localPan {
				if arbitrating {
					previous = remote.twoFinger.startCenter
				}
				stage := remote.vpadStageRect()
				v.vpad.reset()
				v.panViewport(stage, cx-previous.x, cy-previous.y)
				return
			}
			remote.pad.twoFingers(point{action.dx, action.dy}, false)
			remote.pad.coolArrows(now, scrollCooldown)
			remote.pad.twoFingerScrollUntil = now.Add(360 * time.Millisecond)
			if !remote.shouldHideVirtualTrackpad() {
				v.vpad.onTwoFingerScroll(remote.vpadLocalFromWindow(cx, cy), action.dx, action.dy, remote.vpadStageRect(), v.isTablet(), now)
				if v.surface != nil {
					v.surface.Repaint()
				}
			}
			if remote.padLoop != nil {
				remote.padLoop.Start()
			}
		}
	case "end":
		action := remote.twoFinger.end(now, false)
		v.vpad.onTwoFingerEnd(false, now)
		if v.vpad.phase == vpadLinger {
			if v.surface != nil {
				v.surface.Repaint()
			}
			if remote.padLoop != nil {
				remote.padLoop.Start()
			}
		}
		switch action.kind {
		case twoFingerActionTap:
			remote.pad.twoFingers(point{}, true)
		case twoFingerActionPinchEnd:
			v.finishViewportPinch()
			remote.maybeSyncAutoZoomQuality()
		case twoFingerActionScrollEnd:
			if remote.twoFinger.localPan {
				return
			}
			sign := remote.pad.scrollSign()
			remote.pad.scrollVelocity = point{action.scrollVel.x * sign, action.scrollVel.y * sign}
			remote.pad.ticked = now
			if remote.padLoop != nil {
				remote.padLoop.Start()
			}
		}
	}
}

func (remote *app) cancelTwoFingerGesture(now time.Time) {
	if remote.twoFinger.isPinching() {
		remote.desktop.finishViewportPinch()
		remote.maybeSyncAutoZoomQuality()
	}
	remote.twoFinger.end(now, true)
}

func (remote *app) threeFingers(now time.Time, phase string, delta point) {
	if phase == "begin" && remote.twoFinger.isActive() {
		remote.cancelTwoFingerGesture(now)
	}
	if phase == "end" {
		if remote.pad.threeFingerDragging {
			remote.lastActivity = now
			remote.gestureGen++
			if suppress := now.Add(180 * time.Millisecond); suppress.After(remote.suppressUntil) {
				remote.suppressUntil = suppress
			}
			remote.pad.threeFingerDrag("end", point{}, now)
			remote.desktop.vpad.onThreeFingerEnd(now)
			if remote.desktop.surface != nil {
				remote.desktop.surface.Repaint()
			}
			if remote.padLoop != nil {
				remote.padLoop.Start()
			}
		}
		return
	}
	if !remote.connected || remote.reconnecting || remote.settings || remote.blackout || !remote.hasControl() || !remote.pad.threeFingerDragEnabled() {
		return
	}
	if remote.pad.switching || remote.pad.SystemSwitcherActive || remote.pad.SwitchCancelActive {
		return
	}
	remote.lastActivity = now
	remote.gestureGen++
	remote.suppressUntil = now.Add(180 * time.Millisecond)
	remote.pad.threeFingerDrag(phase, delta, now)
	if remote.pad.threeFingerDragging && !remote.shouldHideVirtualTrackpad() {
		stage := remote.vpadStageRect()
		switch phase {
		case "begin":
			remote.desktop.vpad.onThreeFingerBegin(stage, remote.desktop.isTablet(), now)
		case "move":
			remote.desktop.vpad.onThreeFingerMove(delta, stage, remote.desktop.isTablet(), now)
		}
		if remote.desktop.surface != nil {
			remote.desktop.surface.Repaint()
		}
	}
	if remote.padLoop != nil {
		remote.padLoop.Start()
	}
}

func (remote *app) wantVolumeControl() bool {
	return remote.connected && !remote.reconnecting && remote.hasControl() && remote.remoteEnabled && !remote.backgrounded
}

func (remote *app) syncVolumeControl() {
	want := remote.wantVolumeControl()
	if remote.volumeControlSynced && remote.volumeControlActive == want {
		return
	}
	remote.volumeControlSynced = true
	remote.volumeControlActive = want
	if remote.setVolumeControlFn != nil {
		remote.setVolumeControlFn(want)
		return
	}
	if remote.window != nil {
		go mygo.Native("remoteinput").Call(context.Background(), "setVolumeControl", map[string]bool{"enabled": want}, nil)
	}
}

const (
	volumeHUDDuration      = 1200 * time.Millisecond
	volumeHUDFadeDuration  = 180 * time.Millisecond
	volumeHUDPulseDuration = 160 * time.Millisecond
)

type volumeHUDState struct {
	visible  bool
	action   string
	streak   int
	hasLevel bool
	level    float64
	muted    bool
	shownAt  time.Time
	hideAt   time.Time
	pulse    float32
	opacity  float32
}

func (s *volumeHUDState) reset() {
	*s = volumeHUDState{}
}

func (s *volumeHUDState) trigger(action string, now time.Time) {
	if s.visible && s.action == action && (action == "vol-up" || action == "vol-down") {
		s.streak++
	} else {
		s.action = action
		s.streak = 1
	}
	s.visible = true
	s.shownAt = now
	s.hideAt = now.Add(volumeHUDDuration)
	s.pulse = 1
	s.opacity = 1
}

func (s *volumeHUDState) applyState(level float64, muted bool, now time.Time) bool {
	if math.IsNaN(level) || math.IsInf(level, 0) {
		return false
	}
	level = max(0, min(1, level))
	s.hasLevel = true
	s.level = level
	s.muted = muted
	s.visible = true
	s.shownAt = now
	if hideAt := now.Add(volumeHUDDuration); hideAt.After(s.hideAt) {
		s.hideAt = hideAt
	}
	s.opacity = 1
	return true
}

func (s *volumeHUDState) step(now time.Time) (changed, more bool) {
	if !s.visible {
		return false, false
	}
	if !now.Before(s.hideAt) {
		s.visible = false
		s.action = ""
		s.streak = 0
		s.pulse = 0
		s.opacity = 0
		return true, false
	}
	var nextPulse float32
	if elapsed := now.Sub(s.shownAt); elapsed >= 0 && elapsed < volumeHUDPulseDuration {
		nextPulse = float32(1 - elapsed.Seconds()/volumeHUDPulseDuration.Seconds())
	}
	nextOpacity := float32(1)
	if rem := s.hideAt.Sub(now); rem < volumeHUDFadeDuration {
		nextOpacity = max(0, min(1, float32(rem.Seconds()/volumeHUDFadeDuration.Seconds())))
	}
	changed = math.Abs(float64(nextPulse-s.pulse)) > 0.005 || math.Abs(float64(nextOpacity-s.opacity)) > 0.005
	s.pulse = nextPulse
	s.opacity = nextOpacity
	return changed, true
}

func (s *volumeHUDState) iconKind() string {
	if s.hasLevel {
		if s.muted || s.level <= 0.001 {
			return "vol-mute"
		}
		if s.level < 0.5 {
			return "vol-down"
		}
		return "vol-up"
	}
	switch s.action {
	case "vol-down":
		return "vol-down"
	case "mute":
		return "vol-mute"
	default:
		return "vol-up"
	}
}

func (s *volumeHUDState) fallbackText() string {
	switch s.action {
	case "vol-down":
		return "电脑音量 -"
	case "mute":
		return "电脑已静音"
	default:
		return "电脑音量 +"
	}
}

func (s *volumeHUDState) streakBadge() string {
	if s.hasLevel || s.streak < 2 {
		return ""
	}
	switch s.action {
	case "vol-up":
		return "+" + strconv.Itoa(s.streak)
	case "vol-down":
		return "-" + strconv.Itoa(s.streak)
	default:
		return ""
	}
}

func (s *volumeHUDState) percent() int {
	return int(math.Round(max(0, min(1, s.level)) * 100))
}

func (s *volumeHUDState) percentText() string {
	if s.muted {
		return "静音"
	}
	return strconv.Itoa(s.percent()) + "%"
}

func (remote *app) bumpVolumeHUD() {
	if remote.volumeHUDTick != nil {
		remote.volumeHUDTick.Set(remote.volumeHUDTick.Peek() + 1)
	}
}

func (remote *app) resetVolumeHUD() {
	had := remote.volumeHUD.visible || remote.volumeHUD.hasLevel
	remote.volumeHUD.reset()
	if had {
		remote.bumpVolumeHUD()
	}
}

func (remote *app) showVolumeHUD(action string) {
	now := time.Now()
	if remote.now != nil {
		now = remote.now()
	}
	remote.volumeHUD.trigger(action, now)
	remote.bumpVolumeHUD()
	if remote.volumeHUDLoop != nil {
		remote.volumeHUDLoop.Start()
	}
}

func (remote *app) receiveVolumeState(level float64, muted bool) {
	if !remote.connected || remote.reconnecting || !remote.hasControl() {
		return
	}
	now := time.Now()
	if remote.now != nil {
		now = remote.now()
	}
	if !remote.volumeHUD.applyState(level, muted, now) {
		return
	}
	remote.bumpVolumeHUD()
	if remote.volumeHUDLoop != nil {
		remote.volumeHUDLoop.Start()
	}
}

func normalizeVolumeMediaAction(action string) string {
	switch action {
	case "vol-up", "volume-up":
		return "vol-up"
	case "vol-down", "volume-down":
		return "vol-down"
	default:
		return ""
	}
}

func (remote *app) triggerVolumeMedia(action string) bool {
	switch action {
	case "vol-up", "vol-down", "mute":
	default:
		return false
	}
	if !remote.connected || remote.reconnecting || !remote.hasControl() || remote.pad.send == nil {
		return false
	}
	if !remote.pad.send(command{Type: "media", Action: action}) {
		return false
	}
	if remote.now != nil {
		remote.lastActivity = remote.now()
	}
	remote.showVolumeHUD(action)
	return true
}

func (remote *app) handleVolumeKey(action string) bool {
	wireAction := normalizeVolumeMediaAction(action)
	if wireAction == "" || !remote.wantVolumeControl() || remote.pad.send == nil {
		return false
	}
	if !remote.pad.send(command{Type: "media", Action: wireAction}) {
		return false
	}
	if remote.now != nil {
		remote.lastActivity = remote.now()
	}
	remote.showVolumeHUD(wireAction)
	if remote.pad.haptic != nil {
		remote.pad.haptic.Light()
	}
	return true
}

const (
	keyRepeatDelay  = 380 * time.Millisecond
	keyRepeatStage1 = 85 * time.Millisecond
	keyRepeatStage2 = 50 * time.Millisecond
	keyRepeatStage3 = 32 * time.Millisecond
)

type keyRepeater struct {
	active    bool
	id        string
	key       string
	mods      []string
	startedAt time.Time
	nextAt    time.Time
	count     int
}

func (r *keyRepeater) press(now time.Time, id, key string, mods []string) {
	r.active = true
	r.id = id
	r.key = key
	r.mods = append([]string(nil), mods...)
	r.startedAt = now.Add(keyRepeatDelay)
	r.nextAt = r.startedAt
	r.count = 1
}

func (r *keyRepeater) release() bool {
	was := r.active
	r.active = false
	r.id = ""
	r.key = ""
	r.mods = nil
	r.startedAt = time.Time{}
	r.nextAt = time.Time{}
	r.count = 0
	return was
}

func (r *keyRepeater) step(now time.Time) (fired bool, count int) {
	if !r.active || now.Before(r.nextAt) {
		return false, r.count
	}
	r.count++
	elapsed := max(0, now.Sub(r.startedAt))
	interval := keyRepeatStage1
	if elapsed >= 2*time.Second {
		interval = keyRepeatStage3
	} else if elapsed >= 900*time.Millisecond {
		interval = keyRepeatStage2
	}
	r.nextAt = now.Add(interval)
	return true, r.count
}

func (remote *app) sendRepeatKey(key string, mods []string, count int) {
	if !remote.connected || remote.reconnecting || !remote.hasControl() {
		remote.releaseBackspace()
		return
	}
	remote.lastActivity = remote.now()
	if remote.pad.send(command{Type: "key", Key: key, Modifiers: mods}) {
		remote.noteModifierActivity()
	}
	if count <= 1 {
		remote.pad.haptic.Light()
	} else if count%3 == 0 {
		remote.pad.haptic.Selection()
	}
}

func (remote *app) pressRepeatKey(now time.Time, id, key string, mods ...string) {
	if !remote.connected || remote.reconnecting || !remote.hasControl() {
		return
	}
	remote.backspace.press(now, id, key, mods)
	remote.sendRepeatKey(key, mods, 1)
}

func (remote *app) pressBackspace(now time.Time) {
	remote.pressRepeatKey(now, "main-backspace", "backspace")
}

func (remote *app) setTools(name string) {
	if remote.tools == name && (remote.toolsSig == nil || remote.toolsSig.Peek() == name) {
		return
	}
	remote.tools = name
	if remote.toolsSig != nil {
		remote.toolsSig.Set(name)
	}
}

var modifierOrder = []string{"cmd", "opt", "ctrl", "shift"}

const (
	modifierDoubleTapWindow          = 400 * time.Millisecond
	defaultModifierKeepaliveInterval = 1500 * time.Millisecond
	defaultModifierOnceIdleTimeout   = 8500 * time.Millisecond
	defaultModifierLockedIdleTimeout = 25500 * time.Millisecond
)

type modifierLease struct {
	stateMu           sync.Mutex
	mu                sync.Mutex
	active            bool
	gen               uint64
	mode              string
	stopCh            chan struct{}
	doneCh            chan struct{}
	activityCh        chan time.Duration
	keepaliveInterval time.Duration
	onceIdleTimeout   time.Duration
	lockedIdleTimeout time.Duration
}

func (l *modifierLease) keepaliveDuration() time.Duration {
	if l.keepaliveInterval > 0 {
		return l.keepaliveInterval
	}
	return defaultModifierKeepaliveInterval
}

func (l *modifierLease) idleDuration(mode string) time.Duration {
	if mode == "locked" {
		if l.lockedIdleTimeout > 0 {
			return l.lockedIdleTimeout
		}
		return defaultModifierLockedIdleTimeout
	}
	if l.onceIdleTimeout > 0 {
		return l.onceIdleTimeout
	}
	return defaultModifierOnceIdleTimeout
}

func (remote *app) ensureModifierLease() *modifierLease {
	if remote.modLease == nil {
		remote.modLease = new(modifierLease)
	}
	return remote.modLease
}

func isValidModifier(mod string) bool {
	for _, allowed := range modifierOrder {
		if mod == allowed {
			return true
		}
	}
	return false
}

func isModifierActivityCommand(cmdType string) bool {
	switch cmdType {
	case "m", "s", "mouse-click", "mouse-down", "mouse-up", "key", "text":
		return true
	default:
		return false
	}
}

func (remote *app) canControl() bool {
	return remote.connected && !remote.reconnecting && remote.hasControl() && remote.pad.send != nil
}

func (remote *app) modifiersModeLocked() string {
	if len(remote.modStates) == 0 {
		return ""
	}
	for _, st := range remote.modStates {
		if st == "locked" {
			return "locked"
		}
	}
	return "once"
}

func (remote *app) modifiersMode() string {
	lease := remote.ensureModifierLease()
	lease.stateMu.Lock()
	defer lease.stateMu.Unlock()
	return remote.modifiersModeLocked()
}

func (remote *app) activeModifiersLocked() []string {
	if len(remote.modStates) == 0 {
		return nil
	}
	out := make([]string, 0, len(remote.modStates))
	for _, mod := range modifierOrder {
		if remote.modStates[mod] != "" {
			out = append(out, mod)
		}
	}
	return out
}

func (remote *app) syncModifiers() bool {
	if !remote.canControl() {
		return false
	}
	lease := remote.ensureModifierLease()
	lease.stateMu.Lock()
	mods := remote.activeModifiersLocked()
	mode := remote.modifiersModeLocked()
	lease.stateMu.Unlock()

	cmd := command{Type: "modifiers", Modifiers: mods}
	if len(mods) == 0 {
		cmd.Modifiers = []string{}
	} else {
		cmd.Mode = mode
		cmd.Lease = true
	}
	return remote.pad.send(cmd)
}

func (remote *app) modifierLeaseMatches(gen uint64) bool {
	lease := remote.modLease
	if lease == nil {
		return false
	}
	lease.mu.Lock()
	ok := lease.active && lease.gen == gen
	lease.mu.Unlock()
	return ok
}

func (remote *app) stopModifierLease() {
	lease := remote.modLease
	if lease == nil {
		return
	}
	lease.mu.Lock()
	lease.gen++
	stopCh := lease.stopCh
	doneCh := lease.doneCh
	lease.active = false
	lease.mode = ""
	lease.stopCh = nil
	lease.doneCh = nil
	lease.activityCh = nil
	if stopCh != nil {
		close(stopCh)
	}
	lease.mu.Unlock()
	if remote.window == nil && doneCh != nil {
		<-doneCh
	}
}

func (remote *app) syncModifierLease(resetIdle bool) {
	mode := remote.modifiersMode()
	if !remote.canControl() || remote.backgrounded || mode == "" {
		remote.stopModifierLease()
		return
	}
	lease := remote.ensureModifierLease()
	lease.mu.Lock()
	if lease.active {
		if resetIdle || lease.mode != mode {
			lease.mode = mode
			timeout := lease.idleDuration(mode)
			if ch := lease.activityCh; ch != nil {
				select {
				case <-ch:
				default:
				}
				select {
				case ch <- timeout:
				default:
				}
			}
		}
		lease.mu.Unlock()
		return
	}
	lease.gen++
	gen := lease.gen
	lease.active = true
	lease.mode = mode
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	activityCh := make(chan time.Duration, 1)
	lease.stopCh = stopCh
	lease.doneCh = doneCh
	lease.activityCh = activityCh
	keepalive := lease.keepaliveDuration()
	idleTimeout := lease.idleDuration(mode)
	send := remote.pad.send
	win := remote.window
	lease.mu.Unlock()

	go remote.runModifierLease(gen, send, win, stopCh, doneCh, activityCh, keepalive, idleTimeout)
}

func (remote *app) noteCommandActivity(cmdType string) {
	if isModifierActivityCommand(cmdType) {
		remote.noteModifierActivity()
	}
}

func (remote *app) noteModifierActivity() {
	lease := remote.modLease
	if lease == nil {
		return
	}
	lease.mu.Lock()
	if !lease.active || lease.activityCh == nil {
		lease.mu.Unlock()
		return
	}
	timeout := lease.idleDuration(lease.mode)
	ch := lease.activityCh
	select {
	case <-ch:
	default:
	}
	select {
	case ch <- timeout:
	default:
	}
	lease.mu.Unlock()
}

func (remote *app) runModifierLease(
	gen uint64,
	send func(command) bool,
	win *mygo.Window,
	stopCh <-chan struct{},
	doneCh chan<- struct{},
	activityCh <-chan time.Duration,
	keepaliveInterval, idleTimeout time.Duration,
) {
	defer close(doneCh)
	keepalive := time.NewTicker(keepaliveInterval)
	defer keepalive.Stop()
	idle := time.NewTimer(idleTimeout)
	defer idle.Stop()

	for {
		select {
		case <-stopCh:
			return
		case nextIdle := <-activityCh:
			if !idle.Stop() {
				select {
				case <-idle.C:
				default:
				}
			}
			idle.Reset(nextIdle)
		case <-keepalive.C:
			if win != nil {
				win.Update(func() {
					if !remote.modifierLeaseMatches(gen) || remote.backgrounded || !remote.canControl() || remote.modifiersMode() == "" {
						return
					}
					remote.pad.send(command{Type: "modifiers-keepalive"})
				})
			} else if send != nil {
				if remote.modifierLeaseMatches(gen) {
					send(command{Type: "modifiers-keepalive"})
				}
			}
		case <-idle.C:
			if win != nil {
				win.Update(func() {
					remote.expireModifierLease(gen, nil, true)
				})
			} else {
				remote.expireModifierLease(gen, send, false)
			}
			return
		}
	}
}

func (remote *app) expireModifierLease(gen uint64, send func(command) bool, onUIThread bool) {
	lease := remote.modLease
	if lease == nil {
		return
	}
	lease.mu.Lock()
	if !lease.active || lease.gen != gen {
		lease.mu.Unlock()
		return
	}
	lease.active = false
	lease.mode = ""
	lease.gen++
	if lease.stopCh != nil {
		close(lease.stopCh)
		lease.stopCh = nil
	}
	lease.activityCh = nil
	lease.mu.Unlock()

	lease.stateMu.Lock()
	had := len(remote.modStates) > 0
	remote.modStates = nil
	remote.modLastTap = nil
	lease.stateMu.Unlock()

	if !had {
		return
	}
	if onUIThread {
		remote.syncCommandTools()
		remote.syncModifiers()
		remote.refresh()
	} else if send != nil {
		send(command{Type: "modifiers", Modifiers: []string{}})
	}
}

func (remote *app) tapModifier(mod string) {
	if !isValidModifier(mod) {
		return
	}
	if !remote.hasControl() {
		remote.status = "当前未持有控制权，请先点击请求控制"
		if remote.pad.haptic != nil {
			remote.pad.haptic.Selection()
		}
		remote.refresh()
		return
	}
	if !remote.connected || remote.reconnecting || remote.pad.send == nil {
		if remote.pad.haptic != nil {
			remote.pad.haptic.Selection()
		}
		return
	}
	now := remote.now()
	lease := remote.ensureModifierLease()
	lease.stateMu.Lock()
	if remote.modStates == nil {
		remote.modStates = make(map[string]string)
	}
	if remote.modLastTap == nil {
		remote.modLastTap = make(map[string]time.Time)
	}
	prevState, hadPrev := remote.modStates[mod]
	prevTap, hadTap := remote.modLastTap[mod]
	remote.modLastTap[mod] = now
	switch prevState {
	case "once":
		if !prevTap.IsZero() && now.Sub(prevTap) <= modifierDoubleTapWindow {
			remote.modStates[mod] = "locked"
		} else {
			delete(remote.modStates, mod)
		}
	case "locked":
		delete(remote.modStates, mod)
	default:
		remote.modStates[mod] = "once"
	}
	if len(remote.modStates) == 0 {
		remote.modStates = nil
		remote.modLastTap = nil
	}
	lease.stateMu.Unlock()

	if !remote.syncModifiers() {
		lease.stateMu.Lock()
		if hadPrev {
			if remote.modStates == nil {
				remote.modStates = make(map[string]string)
			}
			remote.modStates[mod] = prevState
		} else if remote.modStates != nil {
			delete(remote.modStates, mod)
		}
		if hadTap {
			if remote.modLastTap == nil {
				remote.modLastTap = make(map[string]time.Time)
			}
			remote.modLastTap[mod] = prevTap
		} else if remote.modLastTap != nil {
			delete(remote.modLastTap, mod)
		}
		if len(remote.modStates) == 0 {
			remote.modStates = nil
		}
		lease.stateMu.Unlock()
		remote.syncModifierLease(false)
		remote.refresh()
		return
	}
	remote.syncCommandTools()
	remote.syncModifierLease(true)
	remote.lastActivity = now
	if remote.pad.haptic != nil {
		remote.pad.haptic.Selection()
	}
	remote.refresh()
}

func (remote *app) syncCommandTools() {
	if remote.tools == "命令" && remote.modifierState("cmd") == "" {
		remote.setTools("")
	}
}

func (remote *app) tapVoiceCommandKey() {
	if remote.tools == "命令" {
		remote.setTools("")
		if remote.pad.haptic != nil {
			remote.pad.haptic.Selection()
		}
		return
	}
	remote.tapModifier("cmd")
}

func (remote *app) modifierState(mod string) string {
	lease := remote.ensureModifierLease()
	lease.stateMu.Lock()
	defer lease.stateMu.Unlock()
	if remote.modStates == nil {
		return ""
	}
	return remote.modStates[mod]
}

func (remote *app) activeModifiers() []string {
	lease := remote.ensureModifierLease()
	lease.stateMu.Lock()
	defer lease.stateMu.Unlock()
	return remote.activeModifiersLocked()
}

func (remote *app) activeModifierGlyphs() string {
	lease := remote.ensureModifierLease()
	lease.stateMu.Lock()
	defer lease.stateMu.Unlock()
	if len(remote.modStates) == 0 {
		return ""
	}
	var b strings.Builder
	for i, mod := range modifierOrder {
		if remote.modStates[mod] != "" {
			b.WriteString(modifierGlyphs[i])
		}
	}
	return b.String()
}

func (remote *app) consumeOnceModifiers() {
	lease := remote.ensureModifierLease()
	lease.stateMu.Lock()
	changed := false
	for mod, st := range remote.modStates {
		if st == "once" {
			delete(remote.modStates, mod)
			if remote.modLastTap != nil {
				delete(remote.modLastTap, mod)
			}
			changed = true
		}
	}
	if len(remote.modStates) == 0 {
		remote.modStates = nil
		remote.modLastTap = nil
	}
	hasRemaining := len(remote.modStates) > 0
	lease.stateMu.Unlock()

	if changed {
		remote.syncCommandTools()
		remote.syncModifiers()
		remote.syncModifierLease(true)
		remote.refresh()
	} else if hasRemaining {
		remote.noteModifierActivity()
	}
}

func (remote *app) clearModifiers() {
	remote.stopModifierLease()
	lease := remote.ensureModifierLease()
	lease.stateMu.Lock()
	had := len(remote.modStates) > 0
	remote.modStates = nil
	remote.modLastTap = nil
	lease.stateMu.Unlock()
	remote.syncCommandTools()
	if had {
		remote.refresh()
	}
}

func (remote *app) releaseModifiers() {
	remote.stopModifierLease()
	lease := remote.ensureModifierLease()
	lease.stateMu.Lock()
	had := len(remote.modStates) > 0
	remote.modStates = nil
	remote.modLastTap = nil
	lease.stateMu.Unlock()
	remote.syncCommandTools()
	if had {
		remote.syncModifiers()
		remote.refresh()
	}
}

func (remote *app) releaseModifiersOnBackground() {
	remote.backgrounded = true
	remote.releaseModifiers()
	remote.syncVolumeControl()
}

func (remote *app) applyRemoteModifiersState(mods []string) bool {
	remoteSet := make(map[string]struct{}, len(mods))
	for _, mod := range mods {
		if isValidModifier(mod) {
			remoteSet[mod] = struct{}{}
		}
	}
	lease := remote.ensureModifierLease()
	lease.stateMu.Lock()
	changed := false
	for mod := range remote.modStates {
		if _, ok := remoteSet[mod]; !ok {
			delete(remote.modStates, mod)
			if remote.modLastTap != nil {
				delete(remote.modLastTap, mod)
			}
			changed = true
		}
	}
	for _, mod := range modifierOrder {
		if _, ok := remoteSet[mod]; !ok {
			continue
		}
		if remote.modStates == nil {
			remote.modStates = make(map[string]string)
		}
		if remote.modStates[mod] == "" {
			remote.modStates[mod] = "locked"
			changed = true
		}
	}
	if len(remote.modStates) == 0 {
		remote.modStates = nil
		remote.modLastTap = nil
	}
	lease.stateMu.Unlock()

	if changed {
		remote.syncCommandTools()
	}
	remote.syncModifierLease(changed)
	if changed {
		remote.refresh()
	}
	return changed
}

func (remote *app) releaseBackspace() {
	remote.backspace.release()
}
