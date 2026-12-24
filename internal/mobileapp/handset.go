package mobileapp

import (
	"context"
	"encoding/json"
	"math"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"
)

const (
	proximityStartDelay   = 250 * time.Millisecond
	proximityStopDelay    = 300 * time.Millisecond
	raiseHoldDelay        = 220 * time.Millisecond
	raiseArmWindow        = 2200 * time.Millisecond
	raiseVoiceHold        = 160 * time.Millisecond
	raiseLowerDelay       = 300 * time.Millisecond
	raiseUprightExitDelay = 450 * time.Millisecond
	raiseSilenceDelay     = 1400 * time.Millisecond
	minHandsetDuration    = 450 * time.Millisecond
	raiseVoiceThreshold   = float32(0.07)
	raiseSilenceThreshold = float32(0.045)

	raiseLowPostureMaxDeg = 42.0 // resting/low hold angle that primes loweredSeen
	raiseEnterPitchDeg    = 48.0 // absolute pitch angle for raised-to-mouth
	raiseRelativeMinPitch = 36.0 // minimum pitch for oblique relative lift
	raiseRelativeLiftDeg  = 16.0 // required upward delta from low baseline
	raiseDropStopDeltaDeg = 18.0 // relative drop from peak pitch to end recording
	raiseLowStopPitchDeg  = 38.0 // low-pitch stop floor for standard (>=48°) raises
	raiseObliqueStopDeg   = 28.0 // low-pitch stop floor for oblique (<48°) raises
	raiseBaselineSettle   = 1500 * time.Millisecond
)

type handsetPreferences struct {
	HandsetModeEnabled bool
	GuideAccepted      bool
	FirstSuccess       bool
}

type handsetGate struct {
	connected, control, muted, ready, micLive bool
	manual, busy, practice                    bool
}

type handsetEvent struct {
	Epoch                              int
	Ready, Available, ScreenOff        bool
	ProximityAvailable, RaiseAvailable *bool
	Near                               *bool
	Posture                            string
	PitchDeg                           *float64
	FaceDown                           *bool
	Sideways                           bool
}

func isBlockedPosture(posture string) bool {
	return posture == "faceDown" || posture == "upsideDown"
}

func isLoweredPosture(posture string) bool {
	return posture == "flat" || isBlockedPosture(posture)
}

func isUprightPosture(posture string) bool {
	return posture == "upright" || posture == "raised"
}

// Call all methods and timer callbacks on the UI thread. Epochs fence off
// both queued native samples and deadlines from a previous connection.
type handsetController struct {
	handsetPreferences
	gate                                       handsetGate
	epoch                                      int
	watching, known, available, screenOff      bool
	proximityAvailable, raiseAvailable         bool
	farSeen, near, loweredSeen                 bool
	arming, automatic, raiseTriggered          bool
	posture                                    string
	hasPitch                                   bool
	pitchDeg                                   float64
	faceDown, sideways                         bool
	hasLowBaseline                             bool
	lowBaselineDeg                             float64
	lowCandidateDeg                            float64
	lowCandidateSince                          time.Time
	hasPeakPitch                               bool
	peakPitchDeg                               float64
	sawRaised                                  bool
	started                                    time.Time
	voiceAboveSince, silenceSince, lowerSince  time.Time
	uprightExitSince                           time.Time
	pending                                    func()
	timerID                                    int
	timerDeadline                              time.Time
	awaitingResult, celebrating                bool
	practiced                                  bool
	now                                        func() time.Time
	after                                      func(time.Duration, func()) func()
	monitor                                    func(epoch int, practice bool)
	send                                       func(string) bool
	vibrate                                    func(string)
	refresh                                    func()
}

func (h *handsetController) isLoweredForRearm() bool {
	if h.faceDown || isBlockedPosture(h.posture) {
		return true
	}
	if h.hasPitch {
		return h.pitchDeg <= raiseLowPostureMaxDeg
	}
	return isLoweredPosture(h.posture)
}

func (h *handsetController) isRaisedForStart() bool {
	if h.faceDown || h.sideways || isBlockedPosture(h.posture) {
		return false
	}
	if !h.hasPitch {
		return h.posture == "raised"
	}
	if h.posture == "raised" || h.pitchDeg >= raiseEnterPitchDeg {
		return true
	}
	return h.hasLowBaseline && h.pitchDeg >= raiseRelativeMinPitch && h.pitchDeg-h.lowBaselineDeg >= raiseRelativeLiftDeg
}

func (h *handsetController) shouldLowerStop() bool {
	if h.faceDown || isBlockedPosture(h.posture) {
		return true
	}
	if !h.hasPitch {
		return isLoweredPosture(h.posture)
	}
	if h.hasPeakPitch && h.pitchDeg <= h.peakPitchDeg-raiseDropStopDeltaDeg {
		return true
	}
	if h.hasPeakPitch && h.peakPitchDeg < raiseEnterPitchDeg {
		return h.pitchDeg <= raiseObliqueStopDeg
	}
	return h.pitchDeg <= raiseLowStopPitchDeg || h.posture == "flat"
}

func (h *handsetController) shouldUprightExitStop() bool {
	return h.sideways || (h.sawRaised && h.posture == "upright")
}

func (h *handsetController) resetRearmBaseline() {
	h.lowCandidateSince = time.Time{}
	if h.isLoweredForRearm() {
		h.loweredSeen = true
		if h.hasPitch {
			h.hasLowBaseline = true
			h.lowBaselineDeg = h.pitchDeg
		} else {
			h.hasLowBaseline = false
			h.lowBaselineDeg = 0
		}
	} else {
		h.loweredSeen = false
		h.hasLowBaseline = false
		h.lowBaselineDeg = 0
	}
}

func (h *handsetController) updateLowBaseline(now time.Time) {
	if !h.hasPitch {
		if isLoweredPosture(h.posture) {
			h.loweredSeen = true
		}
		return
	}
	if h.faceDown || isBlockedPosture(h.posture) {
		h.loweredSeen = true
		if !h.hasLowBaseline || h.pitchDeg < h.lowBaselineDeg {
			h.lowBaselineDeg = h.pitchDeg
			h.hasLowBaseline = true
		}
		h.lowCandidateSince = time.Time{}
		return
	}
	// Preserve the low baseline while actively lifting into raise or holding in arming.
	if (h.arming || h.loweredSeen) && h.isRaisedForStart() {
		h.lowCandidateSince = time.Time{}
		return
	}
	if h.pitchDeg <= raiseLowPostureMaxDeg || isLoweredPosture(h.posture) {
		h.loweredSeen = true
		if !h.hasLowBaseline || h.pitchDeg < h.lowBaselineDeg {
			h.lowBaselineDeg = h.pitchDeg
			h.hasLowBaseline = true
			h.lowCandidateSince = time.Time{}
		} else if h.pitchDeg > h.lowBaselineDeg {
			if h.lowCandidateSince.IsZero() || math.Abs(h.pitchDeg-h.lowCandidateDeg) > 4.0 {
				h.lowCandidateDeg = h.pitchDeg
				h.lowCandidateSince = now
			} else if now.Sub(h.lowCandidateSince) >= raiseBaselineSettle {
				h.lowBaselineDeg = h.lowCandidateDeg
				h.lowCandidateSince = time.Time{}
			}
		}
		return
	}
	h.lowCandidateSince = time.Time{}
}

func (h *handsetController) update(g handsetGate) {
	previous := h.gate
	h.gate = g
	eligible := h.HandsetModeEnabled && g.connected && g.control && !g.muted && g.ready
	wanted := !g.manual && (g.practice || (eligible && (!g.busy || h.automatic)))
	if !eligible || g.manual || g.practice {
		h.awaitingResult = false
	}
	if wanted != h.watching || previous.practice != g.practice {
		h.clearTimer()
		h.practiced = false
		h.epoch++
		h.watching = wanted
		h.farSeen, h.near, h.loweredSeen = false, false, false
		h.known, h.available, h.screenOff = false, false, false
		h.proximityAvailable, h.raiseAvailable = false, false
		h.arming, h.posture = false, ""
		h.hasPitch, h.pitchDeg = false, 0
		h.faceDown, h.sideways = false, false
		h.hasLowBaseline, h.lowBaselineDeg = false, 0
		h.lowCandidateDeg, h.lowCandidateSince = 0, time.Time{}
		h.hasPeakPitch, h.peakPitchDeg, h.sawRaised = false, 0, false
		h.voiceAboveSince, h.silenceSince, h.lowerSince, h.uprightExitSince = time.Time{}, time.Time{}, time.Time{}, time.Time{}
		if h.automatic {
			h.automatic = false
			h.raiseTriggered = false
			if !previous.practice && !g.manual {
				h.send("cancel")
			}
			h.vibrate("cancel")
		}
		if wanted {
			h.monitor(h.epoch, g.practice)
		} else {
			h.monitor(0, false)
		}
	}
	h.reschedule()
}

// The manual button or a terminal desktop caption already ended this round.
func (h *handsetController) ended() {
	h.clearTimer()
	h.automatic = false
	h.raiseTriggered = false
	h.arming = false
	h.hasPeakPitch, h.peakPitchDeg, h.sawRaised = false, 0, false
	h.voiceAboveSince, h.silenceSince, h.lowerSince, h.uprightExitSince = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	h.farSeen = !h.near
	h.resetRearmBaseline()
}

func (h *handsetController) sample(name string, e handsetEvent) {
	if !h.watching || e.Epoch != h.epoch {
		return
	}
	switch name {
	case "proximityAvailable":
		prox := e.Available
		if e.ProximityAvailable != nil {
			prox = *e.ProximityAvailable
		}
		raise := e.Available
		if e.RaiseAvailable != nil {
			raise = *e.RaiseAvailable
		}
		h.known = true
		h.proximityAvailable = prox
		h.raiseAvailable = raise
		h.available = e.Available || prox || raise
		h.screenOff = e.ScreenOff
		if !h.available {
			if h.automatic {
				h.finish("cancel")
			}
			h.arming = false
			h.farSeen = false
			h.loweredSeen = false
			h.hasLowBaseline, h.lowBaselineDeg = false, 0
			h.lowCandidateSince = time.Time{}
			h.hasPeakPitch, h.peakPitchDeg, h.sawRaised = false, 0, false
			h.voiceAboveSince, h.uprightExitSince = time.Time{}, time.Time{}
		}
	case "posture":
		now := h.currentTime()
		h.posture = e.Posture
		if e.FaceDown != nil {
			h.faceDown = *e.FaceDown
		} else {
			h.faceDown = e.Posture == "faceDown"
		}
		h.sideways = e.Sideways
		if e.PitchDeg != nil {
			h.hasPitch = true
			h.pitchDeg = *e.PitchDeg
		} else {
			h.hasPitch = false
			h.pitchDeg = 0
		}
		if (h.automatic && h.raiseTriggered) || h.arming {
			if h.automatic && h.raiseTriggered && h.posture == "raised" {
				h.sawRaised = true
			}
			if h.hasPitch && !h.faceDown && !isBlockedPosture(h.posture) {
				if !h.hasPeakPitch || h.pitchDeg > h.peakPitchDeg {
					h.peakPitchDeg = h.pitchDeg
					h.hasPeakPitch = true
				}
			}
		}
		if !h.automatic {
			h.updateLowBaseline(now)
		}
	case "proximity":
		if e.Near == nil || !h.proximityAvailable {
			return
		}
		h.near = *e.Near
		if !h.near {
			h.farSeen = true
		}
	}
	h.reschedule()
	h.refresh()
}

// audioLevel feeds live microphone energy (0..1) into the Raise-to-Speak VAD.
func (h *handsetController) audioLevel(level float32, now time.Time) {
	if !h.watching {
		return
	}
	if h.arming && !h.automatic {
		if h.near || (!h.gate.practice && !h.gate.micLive) {
			h.voiceAboveSince = time.Time{}
			return
		}
		if level >= raiseVoiceThreshold {
			if h.voiceAboveSince.IsZero() {
				h.voiceAboveSince = now
				return
			}
			if now.Sub(h.voiceAboveSince) >= raiseVoiceHold {
				h.clearTimer()
				h.arming = false
				h.voiceAboveSince = time.Time{}
				h.loweredSeen = false
				h.hasLowBaseline = false
				h.lowCandidateSince = time.Time{}
				h.awaitingResult = false
				h.started = now
				h.automatic = true
				h.raiseTriggered = true
				h.hasPeakPitch = h.hasPitch
				h.peakPitchDeg = h.pitchDeg
				h.sawRaised = h.posture == "raised"
				h.silenceSince = time.Time{}
				h.lowerSince = time.Time{}
				h.uprightExitSince = time.Time{}
				if h.gate.practice || h.send("start") {
					h.vibrate("start")
				} else {
					h.automatic = false
					h.raiseTriggered = false
					h.hasPeakPitch = false
					h.peakPitchDeg = 0
					h.sawRaised = false
					h.vibrate("cancel")
				}
				h.refresh()
			}
		} else {
			h.voiceAboveSince = time.Time{}
		}
		return
	}
	if h.automatic && h.raiseTriggered {
		if level >= raiseSilenceThreshold {
			changed := false
			if !h.silenceSince.IsZero() {
				h.silenceSince = time.Time{}
				changed = true
			}
			// Speech energy only defers non-sideways upright exit above the low floor;
			// lowering gestures (lowerSince) are never reset by hand or sleeve noise.
			if !h.uprightExitSince.IsZero() && !h.sideways && h.hasPitch && h.pitchDeg > raiseLowStopPitchDeg {
				h.uprightExitSince = now
				changed = true
			}
			if changed {
				h.reschedule()
			}
		} else {
			if h.silenceSince.IsZero() {
				h.silenceSince = now
				h.reschedule()
			} else if now.Sub(h.silenceSince) >= raiseSilenceDelay {
				h.clearTimer()
				action := "stop"
				if now.Sub(h.started) < minHandsetDuration {
					action = "cancel"
				}
				h.finish(action)
				h.refresh()
			}
		}
	}
}

func (h *handsetController) clearTimer() {
	if h.pending != nil {
		h.pending()
		h.pending = nil
		h.timerDeadline = time.Time{}
		h.timerID++
	}
}

func (h *handsetController) currentTime() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

func (h *handsetController) scheduleOnce(delay time.Duration, fn func()) {
	if h.pending != nil {
		return
	}
	h.scheduleExact(delay, fn)
}

func (h *handsetController) scheduleExact(delay time.Duration, fn func()) {
	h.clearTimer()
	h.timerID++
	id := h.timerID
	h.timerDeadline = h.currentTime().Add(delay)
	h.pending = h.after(delay, func() {
		if id != h.timerID {
			return
		}
		h.pending = nil
		h.timerDeadline = time.Time{}
		fn()
		h.refresh()
	})
}

func (h *handsetController) scheduleAt(deadline time.Time, fn func()) {
	if h.pending != nil && h.timerDeadline.Equal(deadline) {
		return
	}
	delay := deadline.Sub(h.currentTime())
	if delay < 0 {
		delay = 0
	}
	h.scheduleExact(delay, fn)
}

func (h *handsetController) reschedule() {
	if !h.watching {
		h.clearTimer()
		return
	}

	if h.automatic {
		if !h.raiseTriggered {
			// Proximity-triggered recording: end 300ms after moving away from ear.
			if h.near {
				h.clearTimer()
				return
			}
			h.scheduleOnce(proximityStopDelay, func() {
				action := "stop"
				if h.currentTime().Sub(h.started) < minHandsetDuration {
					action = "cancel"
				}
				h.finish(action)
			})
			return
		}

		// Raise-triggered recording: end on 300ms relative/low drop, 450ms upright exit, OR 1.4s silence.
		now := h.currentTime()
		var deadline time.Time
		if h.shouldLowerStop() {
			if h.lowerSince.IsZero() {
				h.lowerSince = now
			}
			d := h.lowerSince.Add(raiseLowerDelay)
			if !d.After(now) {
				h.clearTimer()
				action := "stop"
				if now.Sub(h.started) < minHandsetDuration {
					action = "cancel"
				}
				h.finish(action)
				return
			}
			deadline = d
		} else {
			h.lowerSince = time.Time{}
		}
		if h.shouldUprightExitStop() {
			if h.uprightExitSince.IsZero() {
				h.uprightExitSince = now
			}
			d := h.uprightExitSince.Add(raiseUprightExitDelay)
			if !d.After(now) {
				h.clearTimer()
				action := "stop"
				if now.Sub(h.started) < minHandsetDuration {
					action = "cancel"
				}
				h.finish(action)
				return
			}
			if deadline.IsZero() || d.Before(deadline) {
				deadline = d
			}
		} else {
			h.uprightExitSince = time.Time{}
		}
		if !h.silenceSince.IsZero() {
			d := h.silenceSince.Add(raiseSilenceDelay)
			if !d.After(now) {
				h.clearTimer()
				action := "stop"
				if now.Sub(h.started) < minHandsetDuration {
					action = "cancel"
				}
				h.finish(action)
				return
			}
			if deadline.IsZero() || d.Before(deadline) {
				deadline = d
			}
		}
		if deadline.IsZero() {
			h.clearTimer()
			return
		}
		h.scheduleAt(deadline, func() {
			now := h.currentTime()
			lowerDone := !h.lowerSince.IsZero() && now.Sub(h.lowerSince) >= raiseLowerDelay
			uprightDone := !h.uprightExitSince.IsZero() && now.Sub(h.uprightExitSince) >= raiseUprightExitDelay
			silenceDone := !h.silenceSince.IsZero() && now.Sub(h.silenceSince) >= raiseSilenceDelay
			if lowerDone || uprightDone || silenceDone {
				action := "stop"
				if now.Sub(h.started) < minHandsetDuration {
					action = "cancel"
				}
				h.finish(action)
				return
			}
			h.reschedule()
		})
		return
	}

	// Proximity ear trigger (preserved alongside Raise-to-Speak).
	if h.near && h.posture != "" && !isUprightPosture(h.posture) {
		h.farSeen = false
	}
	proxReady := h.proximityAvailable && h.farSeen && h.near && isUprightPosture(h.posture) && (h.gate.practice || h.gate.micLive)
	if proxReady {
		if h.arming {
			h.arming = false
			h.voiceAboveSince = time.Time{}
			h.clearTimer()
		}
		h.scheduleOnce(proximityStartDelay, func() {
			h.awaitingResult = false
			h.started = h.currentTime()
			h.farSeen = false
			h.automatic = true
			h.raiseTriggered = false
			if h.gate.practice || h.send("start") {
				h.vibrate("start")
			} else {
				h.automatic = false
				h.vibrate("cancel")
			}
		})
		return
	}

	if h.near {
		if h.arming {
			h.arming = false
			h.voiceAboveSince = time.Time{}
		}
		h.clearTimer()
		return
	}

	// Raise-to-Speak silent arming window (2.2s waiting for speech onset).
	if h.arming {
		droppedFromPeak := h.hasPitch && h.hasPeakPitch && h.pitchDeg <= h.peakPitchDeg-raiseDropStopDeltaDeg
		if !h.raiseAvailable || !h.isRaisedForStart() || droppedFromPeak || (!h.gate.practice && !h.gate.micLive) {
			h.arming = false
			h.voiceAboveSince = time.Time{}
			h.hasPeakPitch = false
			h.peakPitchDeg = 0
			h.clearTimer()
			h.resetRearmBaseline()
		}
		return
	}

	// Idle: require prior lowered posture, then 220ms stable raised posture before arming.
	raiseReady := h.raiseAvailable && h.loweredSeen && h.isRaisedForStart() && (h.gate.practice || h.gate.micLive)
	if !raiseReady {
		h.clearTimer()
		return
	}
	h.scheduleOnce(raiseHoldDelay, func() {
		if !h.watching || h.automatic || h.near || !h.isRaisedForStart() || (!h.gate.practice && !h.gate.micLive) {
			return
		}
		h.arming = true
		h.loweredSeen = false
		h.voiceAboveSince = time.Time{}
		h.hasPeakPitch = h.hasPitch
		h.peakPitchDeg = h.pitchDeg
		h.scheduleExact(raiseArmWindow, func() {
			if !h.arming || h.automatic {
				return
			}
			h.arming = false
			h.voiceAboveSince = time.Time{}
			h.hasPeakPitch = false
			h.peakPitchDeg = 0
			h.hasLowBaseline = false
			h.lowCandidateSince = time.Time{}
		})
	})
}

func (h *handsetController) finish(action string) {
	h.automatic = false
	h.raiseTriggered = false
	h.arming = false
	h.hasPeakPitch, h.peakPitchDeg, h.sawRaised = false, 0, false
	h.voiceAboveSince, h.silenceSince, h.lowerSince, h.uprightExitSince = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	h.resetRearmBaseline()
	if h.gate.practice {
		h.practiced = action == "stop"
	} else {
		if !h.send(action) {
			action = "cancel"
		}
		h.awaitingResult = action == "stop" && !h.FirstSuccess
	}
	h.vibrate(action)
}

// Call with incoming desktop phases, never infer successful insertion from stop.
func (h *handsetController) caption(phase string) {
	if !h.awaitingResult || !isCaptionTerminal(phase) {
		return
	}
	h.awaitingResult = false
	if phase != "success" {
		return
	}
	h.FirstSuccess, h.celebrating = true, true
	h.after(2500*time.Millisecond, func() { h.celebrating = false; h.refresh() })
	h.refresh()
}

func (h *handsetController) hint() string {
	switch {
	case !h.HandsetModeEnabled && !h.gate.practice:
		return ""
	case h.gate.muted && !h.gate.practice:
		return "抬手即说 · 已静音"
	case h.celebrating && !h.gate.practice:
		return "✓ 已上屏，抬手开口或贴耳就能说"
	case !h.watching:
		switch {
		case !h.gate.connected:
			return "抬手即说 · 等待连接电脑"
		case !h.gate.control:
			return "抬手即说 · 当前未持有控制权"
		case !h.gate.ready:
			return "抬手即说 · 后台待命未就绪"
		case h.gate.busy:
			return ""
		default:
			return "抬手即说 · 已暂停"
		}
	case h.known && !h.available:
		return "当前设备无法感应姿态或贴耳，请用按钮听写"
	case h.gate.practice && h.automatic:
		return "已触发开始 · 放下手机或拿开试试"
	case h.gate.practice && h.arming:
		return "已抬起 · 开口说一句试试"
	case h.gate.practice && h.practiced:
		return "✓ 演练完成，随时可用"
	case h.gate.practice:
		return "抬到嘴边开口，或贴近耳边试试 · 不发送文字"
	case h.arming:
		return "已抬起 · 请开口说话"
	case h.automatic || h.awaitingResult || h.FirstSuccess:
		return ""
	case !h.gate.micLive:
		return "正在准备麦克风"
	case h.raiseAvailable && !h.loweredSeen && (!h.proximityAvailable || !h.farSeen):
		return "先放下手机，再抬到嘴边开口即说"
	case h.proximityAvailable && !h.raiseAvailable && !h.farSeen:
		return "请先拿开手机，再贴近耳边"
	case h.proximityAvailable && !h.raiseAvailable && !h.screenOff:
		return "可以贴耳说话 · 此设备不会自动息屏"
	default:
		return "已待命 · 抬到嘴边开口即说，或贴近耳边"
	}
}

func (h *handsetController) topStatus() (short, state string) {
	switch {
	case !h.HandsetModeEnabled:
		return "", "off"
	case h.gate.muted:
		return "静音", "muted"
	case h.automatic && !h.gate.practice:
		return "听写中", "live"
	case h.arming && !h.gate.practice:
		return "等开口", "arming"
	case h.watching && h.available && h.gate.micLive && !h.gate.practice:
		return "待命", "ready"
	default:
		return "暂停", "paused"
	}
}

// Mount after creating the window, close on quit, call sync from refresh
// and caption from the caption event. Render sheet outside dynamic subtrees.
type handsetMode struct {
	handsetController
	remote                           *app
	generation                       int
	open                             *ui.Signal[bool]
	practice, ready, sending, closed bool
	saved                            handsetPreferences
	off                              []func()
}

func newHandsetMode(r *app) *handsetMode {
	h := &handsetMode{remote: r, open: ui.NewSignal(false)}
	if raw, err := mygo.Secrets.Get("mobile-handset"); err == nil {
		if json.Unmarshal(raw, &h.saved) != nil {
			h.saved = handsetPreferences{}
		}
	}
	h.handsetPreferences = h.saved
	h.now = func() time.Time { return r.now() }
	h.refresh = r.refresh
	h.after = func(d time.Duration, run func()) func() {
		timer := time.AfterFunc(d, func() {
			if r.window == nil {
				return
			}
			r.window.Update(func() {
				if !h.closed {
					run()
				}
			})
		})
		return func() { timer.Stop() }
	}
	plugin := mygo.Native("remoteinput")
	h.monitor = func(epoch int, practice bool) {
		prox := r.prefs.ProximityAudio
		r.queueMic(func() {
			err := plugin.Call(context.Background(), "handset", map[string]any{"epoch": epoch, "practice": practice, "proximity": prox}, nil)
			if err != nil && epoch != 0 && r.window != nil {
				r.window.Update(func() { h.sample("proximityAvailable", handsetEvent{Epoch: epoch}) })
			}
		})
	}
	h.vibrate = func(action string) {
		if r.prefs.HapticsEnabled {
			go plugin.Call(context.Background(), "handsetHaptic", map[string]string{"action": action}, nil)
		}
	}
	h.send = func(action string) bool {
		h.sending = true
		driver := r.pad.haptic
		r.pad.haptic = silentHaptics{}
		defer func() { h.sending = false; r.pad.haptic = driver }()
		if action == "start" {
			if !r.acceptPCM() || !r.micLive || r.voiceControls().recording || r.starting {
				return false
			}
			r.startVoice()
			return r.voiceControls().recording
		}
		active := r.voiceControls().recording
		r.stopVoice(action)
		return active && r.pendingStop && r.connected && r.hasControl()
	}
	for _, name := range []string{"keepAliveReady", "proximityAvailable", "proximity", "posture"} {
		h.off = append(h.off, plugin.On(name, func(raw []byte) {
			var e handsetEvent
			if h.closed || json.Unmarshal(raw, &e) != nil {
				return
			}
			if name == "keepAliveReady" {
				h.ready = e.Ready
				r.refresh()
			} else {
				h.sample(name, e)
			}
		}))
	}
	return h
}

func (h *handsetMode) close() {
	h.closed = true
	for _, off := range h.off {
		off()
	}
	h.update(handsetGate{})
}

func (h *handsetMode) sync() {
	if h == nil || h.closed || h.sending {
		return
	}
	r := h.remote
	if h.generation != r.generation {
		h.generation = r.generation
		h.practice = false
		h.update(handsetGate{})
	}
	ready := (!r.backgrounded || (h.ready && r.prefs.KeepAlive && !r.powerFailed)) && !r.suppressProximitySensor()
	voice := r.voiceControls()
	if h.automatic && !h.gate.practice && !voice.recording {
		if !r.hasControl() || r.muted || !ready {
			h.vibrate("cancel")
		}
		h.ended()
	}
	if h.practice && (!h.open.Peek() || r.backgrounded || !r.connected || r.reconnecting) {
		h.practice = false
	}
	h.update(handsetGate{
		connected: r.connected && !r.reconnecting && r.peer != nil, control: r.hasControl(), muted: r.muted,
		ready: ready, micLive: r.micLive && r.acceptPCM(),
		manual: voice.starting || (voice.recording && (!h.automatic || h.gate.practice)),
		busy:   voice.busy, practice: h.practice,
	})
	if h.saved != h.handsetPreferences {
		raw, _ := json.Marshal(h.handsetPreferences)
		if mygo.Secrets.Set("mobile-handset", raw) != nil {
			r.status = "抬手即说设置未能保存"
		}
		h.saved = h.handsetPreferences
	}
}

func (h *handsetMode) enable() {
	firstAccept := !h.GuideAccepted
	h.open.Set(false)
	h.practice = false
	h.GuideAccepted, h.HandsetModeEnabled = true, true
	r := h.remote
	r.prefs.KeepAlive, r.prefs.CallKitKeepAlive = true, true
	if firstAccept {
		r.prefs.ProximityAudio = true
	}
	r.savePreferences()
}

func (h *handsetMode) toggle() {
	if h.remote != nil && h.remote.pad.haptic != nil {
		h.remote.pad.haptic.Selection()
	}
	if h.HandsetModeEnabled {
		h.HandsetModeEnabled = false
		h.refresh()
		return
	}
	if !h.GuideAccepted {
		h.remote.dismissKeyboard()
		h.open.Set(true)
		if h.refresh != nil {
			h.refresh()
		}
		return
	}
	h.enable()
}

func (h *handsetMode) buttonLabel() string {
	label := "抬手即说"
	switch _, state := h.topStatus(); state {
	case "off":
	case "muted":
		label += " · 已静音"
	case "live":
		label += " · 听写中"
	case "arming":
		label += " · 等开口"
	case "ready":
		label += " · 待命"
	default:
		label += " · 已暂停"
	}
	return label
}

func (h *handsetMode) button() {
	watch(h.remote, h.buttonLabel, func() {
		th := remotePalette(ui.Current().Theme().Dark)
		label := h.buttonLabel()
		_, state := h.topStatus()
		fg, bg := th.TextMuted, th.ControlBg
		switch state {
		case "live":
			fg, bg = th.White, th.LiveLocked
		case "arming":
			fg, bg = th.AccentText, th.AccentSoft
		case "ready":
			fg, bg = th.SuccessText, th.SuccessSoft
		}
		ui.Row().Role(ui.RoleButton).Label(label).OnClick(h.toggle).Style(
			s.Grow(1), s.Basis(0), s.Height(36), s.Padding(0, 8), s.Gap(4), s.Background(bg), s.Radius(18), s.Align(s.Center), s.Justify(s.Center),
		).Children(func() {
			ui.Box().Style(s.Width(18), s.Height(18)).Draw(func(p *ui.Painter, r ui.Rect) { drawRaiseIcon(p, r, fg) })
			ui.Text(label).Style(s.TextColor(fg), s.FontSize(13), s.MaxLines(1), s.FontWeight(s.Semibold))
		})
	})
}

func (h *handsetMode) sheet() {
	mobile.Sheet(h.open, mobile.SheetOptions{Label: "抬手即说", Detents: []float32{0.58, 0.92}, NoDismiss: true}, func() {
		th := remotePalette(ui.Current().Theme().Dark)
		ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.Background(th.Canvas)).Children(func() {
			h.remote.dynamic(func() {
				hint := ""
				if h.practice {
					hint = h.hint()
				}
				handsetGuide(hint, h.enable, func() { h.practice = false; h.open.Set(false); h.refresh() }, func() { h.practice = !h.practice; h.refresh() })
			})
		})
	})
}

func (h *handsetMode) banner() {
	hint := h.hint()
	if hint == "" {
		return
	}
	th := remotePalette(ui.Current().Theme().Dark)
	bg, border, fg := th.Surface, th.BorderSubtle, th.Text
	if h.arming && !h.gate.practice {
		bg, border, fg = th.AccentSoft, th.Accent.Alpha(0.32), th.AccentText
	} else if h.celebrating && !h.gate.practice {
		bg, border, fg = th.SuccessSoft, th.Success.Alpha(0.32), th.SuccessText
	}
	ui.Text(hint).Style(
		s.Width(s.Fill), s.TextAlign(s.Center), s.FontSize(13.5), s.FontWeight(s.Medium),
		s.TextColor(fg), s.Padding(9, 12), s.Background(bg),
		s.BorderWidth(1), s.BorderColor(border), s.Radius(radiusControl),
	)
}

// drawRaiseIcon draws a clean upright smartphone with speech waves, replacing
// the confusing rotary telephone icon in the top bar.
func drawRaiseIcon(p *ui.Painter, r ui.Rect, color s.Color) {
	cx := r.X + r.W/2
	cy := r.Y + r.H/2
	p.Border(ui.Rect{X: cx - 7.2, Y: cy - 6.5, W: 8.2, H: 13}, color, 1.6, 2.2)
	p.Line(cx-4.6, cy+4.0, cx-1.6, cy+4.0, 1.4, color)
	w1 := new(ui.Path).MoveTo(cx+2.6, cy-3.2).QuadTo(cx+5.0, cy-0.8, cx+2.6, cy+1.6)
	w2 := new(ui.Path).MoveTo(cx+4.8, cy-5.2).QuadTo(cx+7.8, cy-0.8, cx+4.8, cy+3.6)
	p.StrokePath(w1, 1.5, color)
	p.StrokePath(w2, 1.5, color)
}

func handsetGuide(hint string, enable, decline, practice func()) {
	th := remotePalette(ui.Current().Theme().Dark)
	ui.Column().Style(s.Width(s.Fill), s.Padding(16, 18, 20, 18), s.Gap(12), s.Align(s.Center), s.Background(th.Canvas), s.TextColor(th.Text)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).Children(func() {
			ui.Text("抬手即说").Style(s.FontSize(22), s.FontWeight(s.Bold), s.TextColor(th.Text))
			ui.Text("抬到嘴边开口即说，或贴近耳边自动开始").Style(s.FontSize(14), s.TextColor(th.TextMuted), s.TextAlign(s.Center))
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			handsetPanel(true, "抬起开口 · 开始", "开口自动锁定并轻震")
			ui.Text("→").Style(s.FontSize(18), s.FontWeight(s.Semibold), s.TextColor(th.TextMuted), s.NoShrink(true))
			handsetPanel(false, "放下或停顿 · 上屏", "放下或静音自动发送")
		})
		ui.Text("抬起不说话会自动退出，不误录；点静音可随时停传。").Style(
			s.FontSize(12.5), s.LineHeight(1.4), s.TextColor(th.TextMuted), s.TextAlign(s.Center), s.Width(s.Fill),
		)
		trial := "试一下"
		if hint != "" {
			trial = "结束演练"
			ui.Text(hint).Style(
				s.Width(s.Fill), s.TextAlign(s.Center), s.FontSize(13.5), s.FontWeight(s.Medium),
				s.TextColor(th.Text), s.Padding(8, 12), s.Background(th.Surface),
				s.BorderWidth(1), s.BorderColor(th.BorderSubtle), s.Radius(radiusControl),
			)
		}
		row(func() {
			button(trial, practice).Style(
				s.Background(th.ControlBg), s.BorderColor(th.BorderSubtle), s.TextColor(th.Text),
			)
			button("开启抬手即说", enable).Style(
				s.Grow(2), s.Background(th.LiveLocked), s.BorderWidth(0), s.TextColor(th.White),
			)
		})
		row(func() {
			button("暂不开启", decline).Style(
				s.Height(38), s.Background(s.Transparent), s.BorderWidth(0), s.TextColor(th.TextMuted),
			)
		})
	})
}

func handsetPanel(raise bool, title, detail string) {
	th := remotePalette(ui.Current().Theme().Dark)
	ui.Column().Style(
		s.Grow(1), s.Basis(0), s.Padding(12, 10), s.Gap(6), s.Align(s.Center),
		s.Background(th.Surface), s.BorderWidth(1), s.BorderColor(th.BorderSubtle), s.Radius(radiusSubrow),
	).Children(func() {
		ui.Box().Style(s.Width(92), s.Height(58)).Draw(func(p *ui.Painter, r ui.Rect) {
			x, y := r.X+r.W/2, r.Y+r.H/2
			ink := th.Text
			muted := th.TextMuted
			live := th.LiveLocked
			if raise {
				// Upright smartphone raised toward speech waves.
				p.Border(ui.Rect{X: x - 26, Y: y - 18, W: 22, H: 36}, ink, 2, 5)
				p.Line(x-19, y+13, x-11, y+13, 1.8, muted)
				// Subtle upward motion arrow below-left.
				p.StrokePath(new(ui.Path).MoveTo(x-33, y+10).LineTo(x-33, y-6).MoveTo(x-37, y-2).LineTo(x-33, y-6).LineTo(x-29, y-2), 1.8, live)
				// Voice wave arcs toward mouth.
				for _, dx := range []float32{3, 9, 15} {
					h := 5 + (dx-3)*0.55
					p.StrokePath(new(ui.Path).MoveTo(x+dx, y-h).QuadTo(x+dx+5, y, x+dx, y+h), 2, live)
				}
			} else {
				// Lowered phone sending text bubble to desktop.
				p.Border(ui.Rect{X: x - 34, Y: y + 4, W: 30, H: 14}, ink, 2, 4)
				p.Line(x-24, y+11, x-14, y+11, 1.8, muted)
				// Desktop caption bubble with checkmark/send line.
				p.Border(ui.Rect{X: x + 2, Y: y - 20, W: 32, H: 20}, live, 2, 6)
				p.Line(x+9, y-12, x+27, y-12, 2, live)
				p.Line(x+9, y-6, x+21, y-6, 2, muted)
				// Send trajectory arrow.
				p.StrokePath(new(ui.Path).MoveTo(x-10, y).QuadTo(x-4, y-8, x+1, y-8), 1.8, ink)
			}
		})
		ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(th.Text), s.TextAlign(s.Center), s.MaxLines(1))
		ui.Text(detail).Style(s.FontSize(11.5), s.TextColor(th.TextMuted), s.TextAlign(s.Center), s.MaxLines(1))
	})
}
