package mobileapp

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo"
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

type preferences struct {
	EdgeArrowsEnabled bool   `json:"edgeArrowsEnabled"`
	Theme             string `json:"theme"`
	KeyboardHeight    string `json:"keyboardHeight,omitempty"`
	KeepAlive         bool   `json:"keepAlive"`
	CallKitKeepAlive  bool   `json:"callKitKeepAlive"`
	ProximityAudio    bool   `json:"proximityAudio"`
	KeepScreenOn      bool   `json:"keepScreenOn"`
	HapticsEnabled    bool   `json:"hapticsEnabled"`
	OLEDAutoBlackout  bool   `json:"oledAutoBlackout"`
	NaturalScroll     bool   `json:"naturalScroll"`
}

func decodePreferences(data []byte) preferences {
	defaults := preferences{Theme: "auto", KeyboardHeight: keyboardHeightStandard, KeepAlive: true, CallKitKeepAlive: true, ProximityAudio: true, KeepScreenOn: true, HapticsEnabled: true, NaturalScroll: true}
	prefs := defaults
	if json.Unmarshal(data, &prefs) != nil {
		return defaults
	}
	if prefs.Theme != "dark" && prefs.Theme != "light" {
		prefs.Theme = "auto"
	}
	prefs.KeyboardHeight = normalizeKeyboardHeight(prefs.KeyboardHeight)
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
	remote.syncIMEPrefs()
}

func (remote *app) savePreferences() {
	remote.prefs.KeyboardHeight = normalizeKeyboardHeight(remote.prefs.KeyboardHeight)
	remote.applyHaptics()
	remote.pad.directions = remote.prefs.EdgeArrowsEnabled
	remote.pad.invertScroll = !remote.prefs.NaturalScroll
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
	alive, callKit, proximity, screen bool
	host                              string
}

func (remote *app) syncPower() {
	if remote.power == nil {
		return
	}
	active := remote.connected || remote.connecting
	select {
	case <-remote.power:
	default:
	}
	remote.power <- powerState{
		alive:     active && remote.prefs.KeepAlive,
		callKit:   active && remote.prefs.KeepAlive && remote.prefs.CallKitKeepAlive,
		proximity: active && remote.prefs.ProximityAudio,
		screen:    active && remote.prefs.KeepScreenOn,
		host:      remote.info.HostName,
	}
}

func (remote *app) managePower(states <-chan powerState) {
	plugin := mygo.Native("remoteinput")
	for state := range states {
		err := plugin.Call(context.Background(), "keepAlive", map[string]any{
			"enabled":   state.alive,
			"callKit":   state.callKit,
			"proximity": state.proximity,
			"host":      state.host,
		}, nil)
		remote.window.Update(func() { remote.powerFailed = state.alive && err != nil; remote.refresh() })
		_ = plugin.Call(context.Background(), "keepScreenOn", map[string]bool{"enabled": state.screen}, nil)
	}
}

func (remote *app) hide() {
	remote.hostMenuOpen = false
	remote.dismissKeyboard()
	remote.releaseModifiers()
	remote.backgrounded = true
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
	remote.pad.velocity = point{}
	remote.pad.scrollVelocity = point{}
	remote.pad.released = time.Time{}
	remote.lock()
	remote.closeCamera()
	remote.refresh()
}

func (remote *app) failed(err error) {
	if errors.Is(err, errPending) || errors.Is(err, errDenied) {
		remote.disconnect()
		remote.status = err.Error()
		return
	}
	remote.generation++
	remote.resetPeer()
	remote.clearModifiers()
	remote.reconnecting = true
	remote.status = ""
	remote.backoff = min(15*time.Second, max(time.Second, remote.backoff*2))
	generation := remote.generation
	if remote.window != nil {
		remote.retry = time.AfterFunc(remote.backoff, func() {
			remote.window.Update(func() {
				if generation == remote.generation {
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
		remote.pad.release(now, true)
		remote.pad.released = time.Time{}
		remote.pad.velocity = point{}
		remote.pad.scrollVelocity = point{}
		remote.lock()
		remote.cleanupVoice()
		remote.finishTransfer("")
	} else if !hadControl {
		remote.packRefresh(false)
		remote.status = ""
		remote.pad.haptic.Success()
		remote.setMuted(remote.muted)
	}
	remote.syncMic()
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
	remote.lastActivity = now
	remote.suppressUntil = now.Add(180 * time.Millisecond)
	remote.pad.release(now, true)
	remote.pad.twoFingers(delta, tap)
	if !tap {
		remote.pad.coolArrows(now, scrollCooldown)
		remote.pad.twoFingerScrollUntil = now.Add(360 * time.Millisecond)
	}
	if remote.padLoop != nil {
		remote.padLoop.Start()
	}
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
	remote.pad.send(command{Type: "key", Key: key, Modifiers: mods})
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

const modifierDoubleTapWindow = 400 * time.Millisecond

func isValidModifier(mod string) bool {
	for _, allowed := range modifierOrder {
		if mod == allowed {
			return true
		}
	}
	return false
}

func (remote *app) canControl() bool {
	return remote.connected && !remote.reconnecting && remote.hasControl() && remote.pad.send != nil
}

func (remote *app) syncModifiers() bool {
	if !remote.canControl() {
		return false
	}
	mods := remote.activeModifiers()
	if mods == nil {
		mods = []string{}
	}
	return remote.pad.send(command{Type: "modifiers", Modifiers: mods})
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
	if remote.modStates == nil {
		remote.modStates = make(map[string]string)
	}
	if remote.modLastTap == nil {
		remote.modLastTap = make(map[string]time.Time)
	}
	now := remote.now()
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
	if !remote.syncModifiers() {
		if hadPrev {
			remote.modStates[mod] = prevState
		} else {
			delete(remote.modStates, mod)
		}
		if hadTap {
			remote.modLastTap[mod] = prevTap
		} else {
			delete(remote.modLastTap, mod)
		}
		if len(remote.modStates) == 0 {
			remote.modStates = nil
		}
		remote.refresh()
		return
	}
	remote.lastActivity = now
	if remote.pad.haptic != nil {
		remote.pad.haptic.Selection()
	}
	remote.refresh()
}

func (remote *app) modifierState(mod string) string {
	if remote.modStates == nil {
		return ""
	}
	return remote.modStates[mod]
}

func (remote *app) activeModifiers() []string {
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

func (remote *app) activeModifierGlyphs() string {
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
	if changed {
		remote.syncModifiers()
		remote.refresh()
	}
}

func (remote *app) clearModifiers() {
	had := len(remote.modStates) > 0
	remote.modStates = nil
	remote.modLastTap = nil
	if had {
		remote.refresh()
	}
}

func (remote *app) releaseModifiers() {
	had := len(remote.modStates) > 0
	remote.modStates = nil
	remote.modLastTap = nil
	if had {
		remote.syncModifiers()
		remote.refresh()
	}
}

func (remote *app) applyRemoteModifiersState(mods []string) bool {
	remoteSet := make(map[string]struct{}, len(mods))
	for _, mod := range mods {
		if isValidModifier(mod) {
			remoteSet[mod] = struct{}{}
		}
	}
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
	if changed {
		remote.refresh()
	}
	return changed
}

func (remote *app) releaseBackspace() {
	remote.backspace.release()
}
