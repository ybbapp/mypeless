package phonemic

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"log"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
)

var errRemoteDisabled = domain.ErrRemoteDisabled

const (
	defaultModifierLeaseTimeout      = 4 * time.Second
	defaultModifierOnceIdleTimeout   = 8 * time.Second
	defaultModifierLockedIdleTimeout = 25 * time.Second
	defaultVolumeReadDelay           = 25 * time.Millisecond
	wakeDisplayThrottle              = 2 * time.Second

	modifierModeOnce   = "once"
	modifierModeLocked = "locked"
)

type modifiersStateMessage struct {
	Type      string                  `json:"type"`
	Modifiers []domain.RemoteModifier `json:"modifiers"`
}

func sendModifiersState(dc *webrtc.DataChannel, mods []domain.RemoteModifier) bool {
	if dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen {
		return false
	}
	if mods == nil {
		mods = []domain.RemoteModifier{}
	}
	data, err := json.Marshal(modifiersStateMessage{
		Type:      "modifiers-state",
		Modifiers: mods,
	})
	return err == nil && dc.SendText(string(data)) == nil
}

type volumeStateMessage struct {
	Type  string  `json:"type"`
	Level float64 `json:"level"`
	Muted bool    `json:"muted"`
}

func sendVolumeState(dc *webrtc.DataChannel, status domain.RemoteVolumeStatus) bool {
	if dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen {
		return false
	}
	level := status.Level
	if math.IsNaN(level) || math.IsInf(level, 0) {
		return false
	}
	level = math.Round(max(0, min(1, level))*1000) / 1000
	data, err := json.Marshal(volumeStateMessage{
		Type:  "volume-state",
		Level: level,
		Muted: status.Muted,
	})
	return err == nil && dc.SendText(string(data)) == nil
}

func isVolumeMediaAction(action domain.RemoteMediaAction) bool {
	switch action {
	case domain.RemoteVolumeUp, domain.RemoteVolumeDown, domain.RemoteMute:
		return true
	default:
		return false
	}
}

type textInjector interface {
	InjectText(context.Context, domain.InjectionRequest) (domain.InjectionResult, error)
}

type clipboardWriter interface {
	ClipboardWrite(context.Context, string) error
}

func (s *Service) remoteInjectInfo() (remoteEnabled, injectEnabled bool) {
	remote := &s.remote
	remote.mu.Lock()
	defer remote.mu.Unlock()
	return remote.enabled, remote.enabled && remote.accessibility && remote.desktop != nil
}

func (s *Service) checkRemoteInject() (domain.RemoteDesktop, error) {
	remote := &s.remote
	remote.mu.Lock()
	desktop, enabled, accessibility := remote.desktop, remote.enabled, remote.accessibility
	remote.mu.Unlock()
	if !enabled {
		return nil, errRemoteDisabled
	}
	if !accessibility {
		return nil, domain.ErrPermissionRequired
	}
	if desktop == nil {
		return nil, domain.ErrInvalidConfig
	}
	if remote.appSwitch.isActive() {
		return nil, domain.ErrBusy
	}
	return desktop, nil
}

func (s *Service) injectRemoteTextResult(ctx context.Context, text string) (domain.InjectionResult, error) {
	desktop, err := s.checkRemoteInject()
	if err != nil {
		return domain.InjectionResult{}, err
	}
	if injector, ok := desktop.(textInjector); ok {
		return injector.InjectText(ctx, domain.InjectionRequest{
			Text:             text,
			Mode:             domain.InjectAtCursor,
			Method:           domain.OutputAuto,
			ProtectClipboard: true,
		})
	}
	if err := desktop.TypeRemoteText(ctx, text); err != nil {
		return domain.InjectionResult{}, err
	}
	return domain.InjectionResult{Status: domain.OutputInserted}, nil
}

func (s *Service) copyRemoteFallback(ctx context.Context, text string) bool {
	s.remote.mu.Lock()
	desktop := s.remote.desktop
	s.remote.mu.Unlock()
	writer, ok := desktop.(clipboardWriter)
	if !ok {
		return false
	}
	return writer.ClipboardWrite(ctx, text) == nil
}

func (s *Service) injectRemoteText(ctx context.Context, text string) error {
	_, err := s.injectRemoteTextResult(ctx, text)
	return err
}

type remoteSession struct {
	screen                 screenSession
	controlEpoch           atomic.Uint64
	lastWakeAt             atomic.Int64
	appSwitch              appSwitchCoordinator
	inputMirror            inputMirrorCoordinator
	touchBar               touchBarCoordinator
	clipSync               clipboardCoordinator
	mu                     sync.Mutex
	shareBackend           atomic.Pointer[shareBackend]
	desktop                domain.RemoteDesktop
	dictate                func(context.Context, domain.RemoteDictationAction) error
	control                *webrtc.DataChannel
	mirrorControl          *webrtc.DataChannel
	input                  bool
	enabled, accessibility bool
	trackpad               domain.RemoteTrackpadSettings
	apps                   []domain.RemoteAppInfo
	appRevision            uint64
	heldMods               []domain.RemoteModifier
	modMode                string
	modLeaseEnabled        bool
	modLeaseTimer          *time.Timer
	modLeaseGen            uint64
	modLeaseDur            time.Duration
	modIdleTimer           *time.Timer
	modIdleGen             uint64
	modOnceIdleDur         time.Duration
	modLockedIdleDur       time.Duration
	volTimer               *time.Timer
	volGen                 uint64
	volReadDelay           time.Duration
}

func (s *Service) SetRemote(desktop domain.RemoteDesktop, dictate func(context.Context, domain.RemoteDictationAction) error) {
	remote := &s.remote
	remote.mu.Lock()
	defer remote.mu.Unlock()
	remote.reset()
	remote.desktop, remote.dictate = desktop, dictate
	remote.updateShareBackend()
	remote.appSwitch.setBackend(desktop)
	remote.inputMirror.SetBackend(desktop)
	remote.inputMirror.SetEnabled(remote.enabled, remote.accessibility)
	s.syncRemoteLocked(true)
}

func (s *Service) SetRemoteState(enabled, accessibility bool) {
	remote := &s.remote
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if remote.enabled == enabled && remote.accessibility == accessibility {
		return
	}
	if remote.enabled && (!enabled || remote.accessibility && !accessibility) {
		reason := "disabled"
		if enabled && !accessibility {
			reason = "permission_required"
		}
		remote.appSwitch.cancelAndNotify(reason, false)
		remote.release()
	}
	remote.enabled, remote.accessibility = enabled, accessibility
	remote.updateShareBackend()
	remote.inputMirror.SetEnabled(enabled, accessibility)
	if !enabled || !accessibility {
		remote.mirrorControl = nil
	}
	s.mu.Lock()
	s.state.RemoteEnabled = enabled
	s.notifyLocked()
	s.mu.Unlock()
	s.syncRemoteLocked(true)
}

func (s *Service) SetRemoteTrackpad(cfg domain.RemoteTrackpadSettings) {
	cfg = cfg.Normalized()
	remote := &s.remote
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if remote.trackpad.Normalized() == cfg {
		return
	}
	remote.trackpad = cfg
	s.syncRemoteLocked(true)
}

func (remote *remoteSession) modifierLeaseTimeout() time.Duration {
	if remote.modLeaseDur > 0 {
		return remote.modLeaseDur
	}
	return defaultModifierLeaseTimeout
}

func (remote *remoteSession) modifierIdleTimeout(mode string) time.Duration {
	if mode == modifierModeOnce {
		if remote.modOnceIdleDur > 0 {
			return remote.modOnceIdleDur
		}
		return defaultModifierOnceIdleTimeout
	}
	if remote.modLockedIdleDur > 0 {
		return remote.modLockedIdleDur
	}
	return defaultModifierLockedIdleTimeout
}

func (remote *remoteSession) stopModifierLeaseLocked() {
	remote.modLeaseGen++
	if remote.modLeaseTimer != nil {
		remote.modLeaseTimer.Stop()
		remote.modLeaseTimer = nil
	}
}

func (remote *remoteSession) stopModifierIdleLocked() {
	remote.modIdleGen++
	if remote.modIdleTimer != nil {
		remote.modIdleTimer.Stop()
		remote.modIdleTimer = nil
	}
}

func (remote *remoteSession) stopModifierTimersLocked() {
	remote.stopModifierLeaseLocked()
	remote.stopModifierIdleLocked()
}

func (remote *remoteSession) clearModifierStateLocked() {
	remote.stopModifierTimersLocked()
	remote.heldMods = nil
	remote.modMode = ""
	remote.modLeaseEnabled = false
}

func (remote *remoteSession) armModifierLeaseLocked() {
	if len(remote.heldMods) == 0 || !remote.modLeaseEnabled {
		remote.stopModifierLeaseLocked()
		return
	}
	remote.modLeaseGen++
	gen := remote.modLeaseGen
	if remote.modLeaseTimer != nil {
		remote.modLeaseTimer.Stop()
	}
	remote.modLeaseTimer = time.AfterFunc(remote.modifierLeaseTimeout(), func() {
		remote.onModifierLeaseTimeout(gen)
	})
}

func (remote *remoteSession) armModifierIdleLocked() {
	if len(remote.heldMods) == 0 {
		remote.stopModifierIdleLocked()
		return
	}
	remote.modIdleGen++
	gen := remote.modIdleGen
	if remote.modIdleTimer != nil {
		remote.modIdleTimer.Stop()
	}
	remote.modIdleTimer = time.AfterFunc(remote.modifierIdleTimeout(remote.modMode), func() {
		remote.onModifierIdleTimeout(gen)
	})
}

func (remote *remoteSession) armModifierTimersLocked() {
	remote.armModifierLeaseLocked()
	remote.armModifierIdleLocked()
}

func (remote *remoteSession) renewModifierLeaseLocked() {
	if len(remote.heldMods) > 0 && remote.modLeaseEnabled {
		remote.armModifierLeaseLocked()
	}
}

func (remote *remoteSession) renewModifierActivityLocked() {
	if len(remote.heldMods) > 0 {
		remote.armModifierTimersLocked()
	}
}

func (remote *remoteSession) expireModifiersLocked() {
	remote.clearModifierStateLocked()
	if remote.desktop != nil {
		if mc, ok := remote.desktop.(domain.RemoteModifierController); ok {
			_ = mc.ReleaseRemoteModifiers(context.Background())
		}
	}
	sendModifiersState(remote.control, nil)
}

func (remote *remoteSession) onModifierLeaseTimeout(gen uint64) {
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if remote.modLeaseGen != gen || len(remote.heldMods) == 0 {
		return
	}
	remote.expireModifiersLocked()
}

func (remote *remoteSession) onModifierIdleTimeout(gen uint64) {
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if remote.modIdleGen != gen || len(remote.heldMods) == 0 {
		return
	}
	remote.expireModifiersLocked()
}

func (remote *remoteSession) releaseModifiersLocked(forceDesktop, notify bool) {
	hadMods := len(remote.heldMods) > 0
	remote.clearModifierStateLocked()
	if (hadMods || forceDesktop) && remote.desktop != nil {
		if mc, ok := remote.desktop.(domain.RemoteModifierController); ok {
			_ = mc.ReleaseRemoteModifiers(context.Background())
		}
	}
	if notify && (hadMods || forceDesktop) && remote.control != nil {
		sendModifiersState(remote.control, nil)
	}
}

func (remote *remoteSession) handleModifiersLocked(ctx context.Context, dc *webrtc.DataChannel, mods []domain.RemoteModifier, mode string, lease bool) {
	if !remote.accessibility {
		remote.releaseModifiersLocked(false, false)
		remote.send(map[string]string{"type": "remote-error", "code": "permission_required"})
		sendModifiersState(dc, nil)
		return
	}
	mc, ok := remote.desktop.(domain.RemoteModifierController)
	if !ok {
		remote.clearModifierStateLocked()
		sendModifiersState(dc, nil)
		return
	}
	if mode != modifierModeOnce {
		mode = modifierModeLocked
	}
	active, err := mc.SetRemoteModifiers(ctx, mods)
	if err != nil {
		if errors.Is(err, domain.ErrPermissionRequired) {
			remote.clearModifierStateLocked()
			remote.send(map[string]string{"type": "remote-error", "code": "permission_required"})
			sendModifiersState(dc, nil)
			return
		}
		if len(active) > 0 {
			remote.heldMods = slices.Clone(active)
			remote.modMode = mode
			remote.modLeaseEnabled = lease
			remote.armModifierTimersLocked()
		} else {
			remote.clearModifierStateLocked()
		}
		sendModifiersState(dc, remote.heldMods)
		return
	}
	if len(active) > 0 {
		remote.heldMods = slices.Clone(active)
		remote.modMode = mode
		remote.modLeaseEnabled = lease
		remote.armModifierTimersLocked()
	} else {
		remote.clearModifierStateLocked()
	}
	sendModifiersState(dc, remote.heldMods)
}

func (remote *remoteSession) handleModifiersKeepaliveLocked() {
	if !remote.accessibility {
		remote.releaseModifiersLocked(false, true)
		return
	}
	remote.renewModifierLeaseLocked()
}

func (remote *remoteSession) volumeReadDelay() time.Duration {
	if remote.volReadDelay > 0 {
		return remote.volReadDelay
	}
	return defaultVolumeReadDelay
}

func (remote *remoteSession) stopVolumeTimerLocked() {
	remote.volGen++
	if remote.volTimer != nil {
		remote.volTimer.Stop()
		remote.volTimer = nil
	}
}

func (remote *remoteSession) scheduleVolumeStateLocked(ctx context.Context, control *webrtc.DataChannel) {
	reader, ok := remote.desktop.(domain.RemoteVolumeReader)
	if !ok || control == nil || !remote.enabled || ctx.Err() != nil {
		return
	}
	remote.volGen++
	gen := remote.volGen
	if remote.volTimer != nil {
		remote.volTimer.Stop()
	}
	remote.volTimer = time.AfterFunc(remote.volumeReadDelay(), func() {
		if ctx.Err() != nil {
			return
		}
		status, err := reader.SystemVolume(ctx)
		if err != nil {
			return
		}
		remote.mu.Lock()
		defer remote.mu.Unlock()
		if remote.volGen != gen || !remote.enabled || remote.control != control || ctx.Err() != nil {
			return
		}
		sendVolumeState(control, status)
	})
}

func (remote *remoteSession) release() {
	remote.stopVolumeTimerLocked()
	remote.appSwitch.cancelAndNotify("released", false)
	remote.releaseModifiersLocked(false, true)
	if remote.desktop != nil && remote.control != nil {
		_ = remote.desktop.ReleaseMouseButtons(context.Background())
	}
}

func (remote *remoteSession) reset() {
	remote.appRevision++
	remote.touchBar.revision++
	remote.touchBar.hasState = false
	remote.touchBar.lastState = domain.TouchBarState{}
	remote.inputMirror.Stop()
	remote.mirrorControl = nil
	remote.clipSync.stop()
	remote.appSwitch.cancelAndNotify("disconnected", false)
	remote.release()
	remote.control = nil
	remote.apps = nil
	remote.input = false
}

func (s *Service) syncRemote() {
	s.remote.mu.Lock()
	defer s.remote.mu.Unlock()
	s.syncRemoteLocked(false)
	s.broadcastControlState()
}

func (s *Service) remotePeerLocked() *peer {
	if !s.state.Control || s.room == nil || s.room.controller == nil {
		return nil
	}
	current := s.room.controller
	if current.ctx.Err() != nil || current.pc.ConnectionState() != webrtc.PeerConnectionStateConnected || current.control.ReadyState() != webrtc.DataChannelStateOpen {
		return nil
	}
	return current
}

func (s *Service) syncRemoteLocked(changed bool) {
	remote := &s.remote
	s.mu.Lock()
	current, input := s.remotePeerLocked(), s.state.InputChannel
	s.mu.Unlock()
	s.syncScreenLocked(current)
	if current == nil || remote.desktop == nil {
		remote.reset()
		return
	}
	takeover := false
	if remote.control != current.control {
		remote.reset()
		remote.control = current.control
		changed = true
		takeover = true
	}
	if takeover {
		remote.releaseModifiersLocked(true, false)
	}
	if remote.input && !input {
		remote.release()
	}
	remote.input = input
	remote.syncInputMirrorLocked(current)
	s.syncClipboardWatcherLocked(current)
	if changed {
		s.broadcastRemoteStateLocked(remote)
		if takeover {
			sendModifiersState(remote.control, nil)
			if remote.enabled {
				s.sendClipboardHistory(remote.control)
			}
		}
		s.refreshAppsLocked(current.ctx)
		s.mu.Lock()
		snapFn := s.clusterSnapshot
		s.mu.Unlock()
		if snapFn != nil {
			if snap := snapFn(); snap != nil {
				_ = s.broadcast(snap)
			}
		}
	}
}

func (remote *remoteSession) stateMessage() map[string]any {
	trackpad := remote.trackpad.Normalized()
	return map[string]any{
		"type":            "remote-state",
		"enabled":         remote.enabled,
		"accessibility":   remote.accessibility,
		"appSwitcher":     remote.appSwitch.available(remote.enabled, remote.accessibility),
		"inputMirror":     remote.inputMirror.Available(remote.enabled, remote.accessibility),
		"threeFingerDrag": trackpad.ThreeFingerDragEnabled(),
		"doubleTapDrag":   trackpad.DoubleTapDragEnabled(),
	}
}

func (s *Service) broadcastRemoteStateLocked(remote *remoteSession) {
	data, err := json.Marshal(remote.stateMessage())
	if err != nil {
		return
	}
	payload := string(data)
	sentControl := false
	for _, channel := range s.openChannels() {
		if channel == remote.control {
			sentControl = true
		}
		_ = channel.SendText(payload)
	}
	if !sentControl && remote.control != nil && remote.control.ReadyState() == webrtc.DataChannelStateOpen {
		_ = remote.control.SendText(payload)
	}
}

func (remote *remoteSession) send(message any) bool {
	data, err := json.Marshal(message)
	return err == nil && remote.control.SendText(string(data)) == nil
}

// SetClusterHandlers wires optional multi-host cluster callbacks for switch-host
// requests and initial cluster-state broadcasts.
func (s *Service) SetClusterHandlers(snapshot func() *domain.ClusterStateSnapshot, onSwitch func(context.Context, string, string) error) {
	s.mu.Lock()
	s.clusterSnapshot = snapshot
	s.onSwitchHost = onSwitch
	s.mu.Unlock()
}

func (s *Service) PublishClusterState(snap domain.ClusterStateSnapshot) {
	_ = s.broadcast(snap)
}

func (s *Service) PublishClusterSwitch(ev domain.ClusterSwitchEvent) {
	_ = s.broadcast(ev)
}

func (s *Service) replayObserver(channel *webrtc.DataChannel) {
	s.remote.mu.Lock()
	defer s.remote.mu.Unlock()
	if channel == s.remote.control {
		return
	}
	if s.remote.desktop != nil {
		if data, err := json.Marshal(s.remote.stateMessage()); err == nil {
			_ = channel.SendText(string(data))
		}
	}
	if s.remote.apps != nil {
		data, _ := json.Marshal(map[string]any{"type": "apps", "items": s.remote.apps})
		_ = channel.SendText(string(data))
	}
	s.replayTouchBarLocked(channel)
	if s.remote.enabled {
		s.sendClipboardHistory(channel)
	}
	s.mu.Lock()
	snapshot := s.clusterSnapshot
	s.mu.Unlock()
	if snapshot != nil {
		if state := snapshot(); state != nil {
			data, _ := json.Marshal(state)
			_ = channel.SendText(string(data))
		}
	}
}

func (s *Service) RefreshRemoteApps() {
	s.remote.mu.Lock()
	defer s.remote.mu.Unlock()
	s.mu.Lock()
	current := s.remotePeerLocked()
	s.mu.Unlock()
	if current != nil && current.control == s.remote.control && s.remote.enabled {
		s.refreshAppsLocked(current.ctx)
	}
}

func (s *Service) refreshAppsLocked(ctx context.Context) {
	remote := &s.remote
	remote.appRevision++
	items := []domain.RemoteAppInfo{}
	if remote.enabled {
		desk, revision := remote.desktop, remote.appRevision
		remote.mu.Unlock()
		apps, err := desk.ListRunningApps(ctx)
		remote.mu.Lock()
		if err != nil || revision != remote.appRevision {
			return
		}
		items = apps
	}
	if remote.apps != nil && slices.Equal(remote.apps, items) {
		if remote.enabled && !remote.touchBar.hasState {
			s.refreshTouchBarLocked(ctx, items, true)
		}
		return
	}
	if s.broadcast(map[string]any{"type": "apps", "items": items}) == nil {
		remote.apps = append([]domain.RemoteAppInfo{}, items...)
	}
	if remote.enabled {
		s.refreshTouchBarLocked(ctx, items, false)
	} else {
		remote.touchBar.hasState = false
	}
}

type inputLimit struct {
	start time.Time
	count int
}

func (limit *inputLimit) allow(now time.Time, maximum int) bool {
	if now.Sub(limit.start) >= time.Second {
		limit.start, limit.count = now, 0
	}
	if limit.count >= maximum {
		return false
	}
	limit.count++
	return true
}

type remoteCommand struct {
	ShareID, BatchID            string
	Index                       int
	Stats                       domain.ScreenClientStats
	Type                        string
	Muted                       bool
	Button                      domain.RemoteMouseButton
	Count                       int
	Key, Text, Action, BundleID string
	HostID, Reason              string
	Transport                   string
	Modifiers                   []domain.RemoteModifier
	ModifierMode                string
	ModifierLease               bool
	PID                         int
	DX, DY                      float64
	Zoom                        float64
	Follow                      bool
	CursorSep                   bool
	HasCursorSep                bool
	MaxEdge                     int
	ManualQuality               bool
	HasManualQuality            bool
	DisplayID                   uint32
	SwitchID                    uint32
	SwitchSeq                   uint32
	SwitchDelta                 int
	ControlEpoch                uint64
	MirrorEdit                  domain.InputMirrorEdit
	TouchBarKind                string
	ClipPush                    clipboardPushCommand
	ClipSyncMode                domain.ClipboardSyncMode
	IMEDecode                   imeDecodeCommand
	ComputeProxy                computeProxyCommand
	SelectX, SelectY            float64
	SelectW, SelectH            float64
}

type fields map[string]jsontext.Value

func (values fields) take(name string, target any) bool {
	value := values[name]
	delete(values, name)
	return len(value) > 0 && value.Kind() != 'n' && json.Unmarshal(value, target) == nil
}

func parseControl(data []byte) (remoteCommand, bool) {
	var values fields
	var msg remoteCommand
	if len(data) > maxComputeProxyControlBytes || json.Unmarshal(data, &values) != nil || !values.take("type", &msg.Type) {
		return msg, false
	}
	if len(data) > maxExtendedControlBytes && msg.Type != "compute-proxy" {
		return msg, false
	}
	if len(data) > 4096 && msg.Type != "clipboard-push" && msg.Type != "input-mirror-edit" && msg.Type != "compute-proxy" {
		return msg, false
	}
	valid := false
	switch msg.Type {
	case "share-text":
		valid = values.take("id", &msg.ShareID) && len(msg.ShareID) > 0 && len(msg.ShareID) <= 64 &&
			values.take("batchId", &msg.BatchID) && domain.ValidShareID(msg.BatchID) &&
			values.take("index", &msg.Index) && values.take("count", &msg.Count) &&
			msg.Index >= 0 && msg.Index < msg.Count && msg.Count <= 128 &&
			values.take("text", &msg.Text) && domain.ValidRemoteText(msg.Text)
	case "request-control", "cancel-control-request", "yield-control":
		valid = true
	case "screen":
		if !values.take("action", &msg.Action) {
			return msg, false
		}
		switch msg.Action {
		case "stop", "keyframe", "restore-displays":
			valid = true
		case "transport":
			valid = values.take("transport", &msg.Transport) && (msg.Transport == "webrtc" || msg.Transport == "udp_fec")
			if valid && msg.Transport == "udp_fec" {
				// Legacy UDP·FEC transport has been retired; normalize to WebRTC.
				msg.Transport = "webrtc"
			}
		case "select-display", "solo-display":
			if _, exists := values["displayId"]; exists {
				valid = values.take("displayId", &msg.DisplayID)
			} else {
				valid = msg.Action == "solo-display"
			}
		case "start", "zoom":
			msg.Zoom = 1
			if _, exists := values["zoom"]; exists || msg.Action == "zoom" {
				if !values.take("zoom", &msg.Zoom) || !(msg.Zoom >= 1 && msg.Zoom <= 4) {
					return msg, false
				}
			}
			msg.Follow = msg.Zoom > 1
			_, exists := values["follow"]
			valid = !exists || values.take("follow", &msg.Follow)
			if valid {
				if _, hasEdge := values["maxEdge"]; hasEdge {
					valid = values.take("maxEdge", &msg.MaxEdge) && msg.MaxEdge >= 720 && msg.MaxEdge <= 4096
				}
			}
			if valid {
				if _, hasManual := values["manualQuality"]; hasManual {
					msg.HasManualQuality = true
					valid = values.take("manualQuality", &msg.ManualQuality)
				}
			}
			if valid {
				if _, hasCursorSep := values["cursorSep"]; hasCursorSep {
					msg.HasCursorSep = true
					valid = values.take("cursorSep", &msg.CursorSep)
				}
			}
			if valid {
				if _, hasTransport := values["transport"]; hasTransport {
					valid = values.take("transport", &msg.Transport) && (msg.Transport == "webrtc" || msg.Transport == "udp_fec")
					if valid && msg.Transport == "udp_fec" {
						// Legacy UDP·FEC transport has been retired; normalize to WebRTC.
						msg.Transport = "webrtc"
					}
				}
			}
		}
	case "screen-select":
		valid = values.take("x", &msg.SelectX) &&
			values.take("y", &msg.SelectY) &&
			values.take("w", &msg.SelectW) &&
			values.take("h", &msg.SelectH) &&
			validNormalizedRect(msg.SelectX, msg.SelectY, msg.SelectW, msg.SelectH)
	case "screen-stats":
		stats := &msg.Stats
		valid = values.take("fps", &stats.FPS) && (stats.FPS == -1 || stats.FPS >= 0 && stats.FPS <= 240) &&
			values.take("dropped", &stats.Dropped) && stats.Dropped >= 0 && stats.Dropped <= 100000 &&
			values.take("rttMs", &stats.RTTMs) && stats.RTTMs >= 0 && stats.RTTMs <= 60000 &&
			values.take("width", &stats.Width) && stats.Width >= 0 && stats.Width <= 16384 &&
			values.take("height", &stats.Height) && stats.Height >= 0 && stats.Height <= 16384
		if valid {
			if _, ok := values["zeroCopy"]; ok {
				valid = values.take("zeroCopy", &stats.ZeroCopy)
			}
			if _, ok := values["maxRefreshHz"]; ok {
				valid = valid && values.take("maxRefreshHz", &stats.MaxRefreshHz) && stats.MaxRefreshHz >= 0 && stats.MaxRefreshHz <= 240
			}
			if _, ok := values["hevcMain10"]; ok {
				valid = valid && values.take("hevcMain10", &stats.HEVCMain10)
			}
			if _, ok := values["hevcMain444"]; ok {
				valid = valid && values.take("hevcMain444", &stats.HEVCMain444)
			}
		}
	case "mute-state":
		valid = values.take("muted", &msg.Muted)
	case "mouse-down", "mouse-up", "mouse-click":
		valid = values.take("button", &msg.Button) && (msg.Button == domain.RemoteLeft || msg.Button == domain.RemoteRight)
		if msg.Type == "mouse-click" {
			valid = valid && values.take("count", &msg.Count) && (msg.Count == 1 || msg.Count == 2)
		}
	case "key":
		valid = values.take("key", &msg.Key) && validKey(msg.Key)
		if _, exists := values["modifiers"]; exists {
			valid = valid && values.take("modifiers", &msg.Modifiers) && validModifiers(msg.Modifiers)
		}
	case "modifiers":
		msg.ModifierMode = modifierModeLocked
		valid = true
		if _, exists := values["modifiers"]; exists {
			valid = values.take("modifiers", &msg.Modifiers) && validModifiers(msg.Modifiers)
		}
		if valid {
			if _, exists := values["mode"]; exists {
				var mode string
				if !values.take("mode", &mode) {
					valid = false
				} else {
					switch mode {
					case "", modifierModeLocked:
						msg.ModifierMode = modifierModeLocked
					case modifierModeOnce:
						msg.ModifierMode = modifierModeOnce
					default:
						valid = false
					}
				}
			}
		}
		if valid {
			if _, exists := values["lease"]; exists {
				valid = values.take("lease", &msg.ModifierLease)
			}
		}
	case "modifiers-keepalive":
		valid = true
	case "text":
		valid = values.take("text", &msg.Text) && domain.ValidRemoteText(msg.Text)
	case "dictation":
		if values.take("action", &msg.Action) {
			switch domain.RemoteDictationAction(msg.Action) {
			case domain.RemoteStart, domain.RemoteStop, domain.RemoteCancel, domain.RemoteSkipPolish, domain.RemoteQuickCommit:
				valid = true
			}
		}
	case "media":
		if values.take("action", &msg.Action) {
			switch domain.RemoteMediaAction(msg.Action) {
			case domain.RemotePlayPause,
				domain.RemoteVolumeUp,
				domain.RemoteVolumeDown,
				domain.RemoteMute,
				domain.RemoteMediaPrev,
				domain.RemoteMediaNext,
				domain.RemoteBrightnessUp,
				domain.RemoteBrightnessDown:
				valid = true
			}
		}
	case "activate-app":
		valid = values.take("pid", &msg.PID) && msg.PID > 0 && msg.PID <= math.MaxInt32
		if _, exists := values["bundleId"]; exists {
			valid = valid && values.take("bundleId", &msg.BundleID) && !strings.ContainsRune(msg.BundleID, 0)
		}
	case "app-switch":
		if !values.take("id", &msg.SwitchID) || msg.SwitchID == 0 ||
			!values.take("seq", &msg.SwitchSeq) ||
			!values.take("action", &msg.Action) {
			return msg, false
		}
		switch msg.Action {
		case "step":
			valid = values.take("delta", &msg.SwitchDelta) && msg.SwitchDelta != 0 &&
				msg.SwitchDelta >= -maxAppSwitchDelta && msg.SwitchDelta <= maxAppSwitchDelta
		case "begin", "keepalive", "commit", "cancel":
			if _, exists := values["delta"]; exists {
				valid = values.take("delta", &msg.SwitchDelta) && msg.SwitchDelta == 0
			} else {
				valid = true
			}
		}
	case "switch-host":
		valid = values.take("hostId", &msg.HostID) && msg.HostID != "" && len(msg.HostID) <= 128 && !strings.ContainsRune(msg.HostID, 0)
		if _, exists := values["reason"]; exists {
			valid = valid && values.take("reason", &msg.Reason) && (msg.Reason == "" || msg.Reason == "manual" || msg.Reason == "sensor" || msg.Reason == "edge")
		}
	case "input-mirror-request":
		valid = true
	case "input-mirror-edit":
		if values.take("text", &msg.MirrorEdit.Text) &&
			utf8.ValidString(msg.MirrorEdit.Text) &&
			!strings.ContainsRune(msg.MirrorEdit.Text, 0) &&
			utf8.RuneCountInString(msg.MirrorEdit.Text) <= domain.MaxInputMirrorRunes {
			valid = true
			if _, exists := values["selStart"]; exists {
				valid = valid && values.take("selStart", &msg.MirrorEdit.SelStart) && msg.MirrorEdit.SelStart >= 0
			}
			if valid {
				if _, exists := values["selEnd"]; exists {
					valid = valid && values.take("selEnd", &msg.MirrorEdit.SelEnd) && msg.MirrorEdit.SelEnd >= 0
				}
			}
			if valid {
				if _, exists := values["baseRev"]; exists {
					valid = valid && values.take("baseRev", &msg.MirrorEdit.BaseRevision)
				}
			}
		}
	case "touchbar-action":
		if values.take("kind", &msg.TouchBarKind) && values.take("action", &msg.Action) {
			switch domain.TouchBarItemKind(msg.TouchBarKind) {
			case domain.TouchBarKindAI:
				valid = domain.ValidTouchBarAIAction(msg.Action)
			case domain.TouchBarKindAction:
				valid = domain.ValidTouchBarAction(msg.Action)
			}
		}
	case "clipboard-push":
		if values.take("text", &msg.ClipPush.Text) &&
			!strings.ContainsRune(msg.ClipPush.Text, 0) &&
			domain.ValidClipboardSyncText(msg.ClipPush.Text) {
			valid = true
			if _, exists := values["originName"]; exists {
				valid = valid && values.take("originName", &msg.ClipPush.OriginName) && len(msg.ClipPush.OriginName) <= 128 && !strings.ContainsRune(msg.ClipPush.OriginName, 0)
			}
			if valid {
				if _, exists := values["originPlatform"]; exists {
					valid = valid && values.take("originPlatform", &msg.ClipPush.OriginPlatform) && len(msg.ClipPush.OriginPlatform) <= 32 && !strings.ContainsRune(msg.ClipPush.OriginPlatform, 0)
				}
			}
			if valid {
				if _, exists := values["manual"]; exists {
					valid = valid && values.take("manual", &msg.ClipPush.Manual)
				}
			}
			if valid {
				if _, exists := values["sha256"]; exists {
					valid = valid && values.take("sha256", &msg.ClipPush.SHA256) && len(msg.ClipPush.SHA256) <= 64 && !strings.ContainsRune(msg.ClipPush.SHA256, 0)
				}
			}
			if valid {
				if _, exists := values["id"]; exists {
					valid = valid && values.take("id", &msg.ClipPush.ID) && len(msg.ClipPush.ID) <= 128 && !strings.ContainsRune(msg.ClipPush.ID, 0)
				}
			}
			if valid {
				if _, exists := values["originDeviceId"]; exists {
					valid = valid && values.take("originDeviceId", &msg.ClipPush.OriginDeviceID) && len(msg.ClipPush.OriginDeviceID) <= 128 && !strings.ContainsRune(msg.ClipPush.OriginDeviceID, 0)
				}
			}
			if valid {
				if _, exists := values["createdAtMs"]; exists {
					valid = valid && values.take("createdAtMs", &msg.ClipPush.CreatedAtMs) && msg.ClipPush.CreatedAtMs >= 0
				}
			}
			if valid {
				if _, exists := values["byteLen"]; exists {
					valid = valid && values.take("byteLen", &msg.ClipPush.ByteLen) && msg.ClipPush.ByteLen >= 0
				}
			}
		}
	case "clipboard-pull":
		valid = true
	case "clipboard-set-mode":
		var rawMode string
		if values.take("mode", &rawMode) {
			if mode, ok := parseClipboardSyncMode(rawMode); ok {
				msg.ClipSyncMode = mode
				valid = true
			}
		}
	case "ime-decode":
		if values.take("gen", &msg.IMEDecode.Gen) && msg.IMEDecode.Gen >= 0 &&
			values.take("mode", &msg.IMEDecode.Mode) &&
			(msg.IMEDecode.Mode == "zh" || msg.IMEDecode.Mode == "en" || msg.IMEDecode.Mode == "assoc") {
			valid = true
			if _, exists := values["raw"]; exists {
				valid = valid && values.take("raw", &msg.IMEDecode.Raw) && validIMEDecodeRaw(msg.IMEDecode.Raw)
			}
			if valid {
				if _, exists := values["prev"]; exists {
					valid = valid && values.take("prev", &msg.IMEDecode.Prev) &&
						utf8.ValidString(msg.IMEDecode.Prev) &&
						!strings.ContainsRune(msg.IMEDecode.Prev, 0) &&
						utf8.RuneCountInString(msg.IMEDecode.Prev) <= 16
				}
			}
			if valid {
				if _, exists := values["limit"]; exists {
					valid = valid && values.take("limit", &msg.IMEDecode.Limit) && msg.IMEDecode.Limit >= 0 && msg.IMEDecode.Limit <= 64
				}
			}
		}
	case "compute-proxy":
		var ok bool
		msg.ComputeProxy, ok = parseComputeProxy(values)
		return msg, ok
	}
	return msg, valid && len(values) == 0
}

func validModifiers(mods []domain.RemoteModifier) bool {
	if len(mods) > 4 {
		return false
	}
	for index, mod := range mods {
		switch mod {
		case domain.RemoteCmd, domain.RemoteOpt, domain.RemoteCtrl, domain.RemoteShift:
		default:
			return false
		}
		if slices.Contains(mods[:index], mod) {
			return false
		}
	}
	return true
}

func validKey(key string) bool {
	switch key {
	case "enter", "backspace", "delete", "escape", "tab", "space", "up", "down", "left", "right", "home", "end", "pageup", "pagedown":
		return true
	}
	return len(key) == 1 && strings.Contains("abcdefghijklmnopqrstuvwxyz0123456789-=[]\\;',./`", key)
}

func (s *Service) receiveInput(room *pairing, sender *peer, dc *webrtc.DataChannel, data []byte) {
	s.mu.Lock()
	allowed := s.room == room && room.controller == sender && sender.input == dc && sender.limit.allow(time.Now(), 150)
	s.mu.Unlock()
	if !allowed {
		return
	}
	var values fields
	var msg remoteCommand
	if json.Unmarshal(data, &values) != nil || len(values) != 3 || !values.take("t", &msg.Type) || (msg.Type != "m" && msg.Type != "s") || !values.take("dx", &msg.DX) || !values.take("dy", &msg.DY) {
		return
	}
	s.dispatchRemote(room, sender, dc, msg)
}

func (s *Service) dispatchRemote(room *pairing, sender *peer, dc *webrtc.DataChannel, msg remoteCommand) {
	if msg.Type == "share-text" {
		s.receiveShareText(room, sender, dc, msg)
		return
	}
	remote := &s.remote
	remote.mu.Lock()
	defer remote.mu.Unlock()
	s.mu.Lock()
	valid := s.room == room && s.remotePeerLocked() == sender && remote.control == sender.control
	if msg.Type == "m" || msg.Type == "s" {
		valid = valid && s.state.InputChannel && dc == sender.input
	} else {
		valid = valid && dc == sender.control
	}
	s.mu.Unlock()
	if !valid {
		if msg.Type == "dictation" {
			s.replayCaption(dc, msg.Action)
		}
		return
	}
	control := remote.control
	if msg.Type == "app-switch" {
		if msg.ControlEpoch != remote.controlEpoch.Load() {
			sendAppSwitchState(dc, msg.SwitchID, "error", "stale")
			return
		}
		if msg.Action == "begin" {
			remote.releaseModifiersLocked(false, true)
		}
		desk, enabled, accessibility := remote.desktop, remote.enabled, remote.accessibility
		remote.mu.Unlock()
		committed := remote.appSwitch.handle(sender.ctx, sender, dc, msg.ControlEpoch, enabled, accessibility, msg, func() {
			if desk != nil {
				_ = desk.ReleaseMouseButtons(context.Background())
			}
		})
		remote.mu.Lock()
		if committed && remote.control == control && remote.enabled && sender.ctx.Err() == nil {
			for _, delay := range []time.Duration{180 * time.Millisecond, 500 * time.Millisecond} {
				time.AfterFunc(delay, func() {
					if sender.ctx.Err() == nil {
						s.RefreshRemoteApps()
					}
				})
			}
			s.refreshAppsLocked(sender.ctx)
		}
		return
	}
	if !remote.enabled {
		if msg.Type == "modifiers-keepalive" {
			return
		}
		remote.send(map[string]string{"type": "remote-error", "code": "disabled"})
		if msg.Type == "modifiers" {
			sendModifiersState(control, nil)
		}
		if msg.Type == "dictation" {
			s.replayCaption(dc, msg.Action)
		}
		return
	}
	if msg.Type == "switch-host" {
		remote.appSwitch.cancelAndNotify("host_switched", false)
		remote.releaseModifiersLocked(false, true)
		s.mu.Lock()
		handler := s.onSwitchHost
		s.mu.Unlock()
		if handler != nil {
			remote.mu.Unlock()
			err := handler(sender.ctx, msg.HostID, msg.Reason)
			remote.mu.Lock()
			if err == nil && remote.control == control && remote.enabled && sender.ctx.Err() == nil {
				s.refreshAppsLocked(sender.ctx)
			}
		}
		return
	}
	if msg.Type == "clipboard-push" {
		remote.mu.Unlock()
		s.handleClipboardPush(sender, msg.ClipPush)
		remote.mu.Lock()
		return
	}
	if msg.Type == "clipboard-pull" {
		remote.mu.Unlock()
		s.handleClipboardPull(sender, control)
		remote.mu.Lock()
		return
	}
	if msg.Type == "clipboard-set-mode" {
		remote.mu.Unlock()
		s.handleClipboardSetMode(sender, msg.ClipSyncMode)
		remote.mu.Lock()
		return
	}
	if msg.Type == "ime-decode" {
		cmd := msg.IMEDecode
		go s.handleIMEDecode(control, cmd)
		return
	}
	if msg.Type != "dictation" && remote.appSwitch.isActive() {
		if msg.Type == "modifiers" {
			sendModifiersState(control, nil)
		}
		return
	}
	if msg.Type == "input-mirror-request" {
		if !remote.accessibility {
			remote.send(map[string]string{"type": "remote-error", "code": "permission_required"})
			return
		}
		remote.mu.Unlock()
		err := remote.inputMirror.ForceSync()
		remote.mu.Lock()
		if errors.Is(err, domain.ErrPermissionRequired) && remote.control == control && remote.enabled {
			remote.send(map[string]string{"type": "remote-error", "code": "permission_required"})
		}
		return
	}
	if msg.Type == "input-mirror-edit" {
		if !remote.accessibility {
			remote.send(map[string]string{"type": "remote-error", "code": "permission_required"})
			return
		}
		remote.mu.Unlock()
		_, err := remote.inputMirror.ApplyEdit(sender.ctx, msg.MirrorEdit)
		remote.mu.Lock()
		if errors.Is(err, domain.ErrPermissionRequired) && remote.control == control && remote.enabled {
			remote.send(map[string]string{"type": "remote-error", "code": "permission_required"})
		}
		return
	}
	if msg.Type == "touchbar-action" {
		remote.dispatchTouchBarActionLocked(sender, msg)
		return
	}
	if msg.Type == "modifiers" {
		remote.handleModifiersLocked(sender.ctx, control, msg.Modifiers, msg.ModifierMode, msg.ModifierLease)
		return
	}
	if msg.Type == "modifiers-keepalive" {
		remote.handleModifiersKeepaliveLocked()
		return
	}
	switch msg.Type {
	case "m", "s", "mouse-down", "mouse-up", "mouse-click", "key", "text":
		if remote.accessibility {
			remote.renewModifierActivityLocked()
		}
	}
	switch msg.Type {
	case "m", "s", "mouse-down", "mouse-click", "key", "text":
		remote.maybeWakeDisplay(time.Now())
	case "activate-app":
		if w, ok := remote.screen.streamer.(wakeRecoverer); ok {
			go func() { _ = w.WakeDisplay() }()
		}
	}
	err := remote.execute(sender.ctx, msg)
	if err != nil && msg.Type == "dictation" {
		s.replayCaption(dc, msg.Action)
	}
	if msg.Type == "activate-app" && err != nil {
		log.Printf("phonemic: activate app pid=%d: %v", msg.PID, err)
	}
	if remote.control != control || !remote.enabled || sender.ctx.Err() != nil {
		return
	}
	switch {
	case errors.Is(err, domain.ErrPermissionRequired):
		remote.releaseModifiersLocked(false, true)
		remote.send(map[string]string{"type": "remote-error", "code": "permission_required"})
	case errors.Is(err, domain.ErrScreenLocked):
		remote.send(map[string]string{"type": "remote-error", "code": "screen_locked"})
	case errors.Is(err, domain.ErrSecureInput):
		remote.send(map[string]string{"type": "remote-error", "code": "secure_input"})
	case errors.Is(err, domain.ErrSecureField):
		remote.send(map[string]string{"type": "remote-error", "code": "secure_field"})
	case err == nil && msg.Type == "activate-app":
		pid := msg.PID
		go func() {
			if sender.ctx.Err() != nil {
				return
			}
			if !s.focusScreenForApp(pid) {
				time.AfterFunc(180*time.Millisecond, func() {
					if sender.ctx.Err() == nil {
						s.focusScreenForApp(pid)
					}
				})
			}
		}()
		for _, delay := range []time.Duration{180 * time.Millisecond, 500 * time.Millisecond} {
			time.AfterFunc(delay, func() {
				if sender.ctx.Err() == nil {
					s.RefreshRemoteApps()
				}
			})
		}
		s.refreshAppsLocked(sender.ctx)
	case err == nil && msg.Type == "media" && isVolumeMediaAction(domain.RemoteMediaAction(msg.Action)):
		remote.scheduleVolumeStateLocked(sender.ctx, control)
	}
}

func (remote *remoteSession) maybeWakeDisplay(now time.Time) {
	w, ok := remote.screen.streamer.(wakeRecoverer)
	if !ok || w == nil {
		return
	}
	nowNs := now.UnixNano()
	prevNs := remote.lastWakeAt.Load()
	if prevNs > 0 && nowNs-prevNs < wakeDisplayThrottle.Nanoseconds() {
		return
	}
	if !remote.lastWakeAt.CompareAndSwap(prevNs, nowNs) {
		return
	}
	go func() { _ = w.WakeDisplay() }()
}

func (remote *remoteSession) execute(ctx context.Context, msg remoteCommand) error {
	desk, dictate, accessibility := remote.desktop, remote.dictate, remote.accessibility
	if msg.Type != "mouse-down" {
		remote.mu.Unlock()
		defer remote.mu.Lock()
	}
	switch msg.Type {
	case "dictation":
		if dictate != nil {
			return dictate(ctx, domain.RemoteDictationAction(msg.Action))
		}
		return domain.ErrInvalidConfig
	case "activate-app":
		return desk.ActivateApp(ctx, msg.PID, msg.BundleID)
	}
	if !accessibility {
		return domain.ErrPermissionRequired
	}
	switch msg.Type {
	case "m":
		return desk.MoveMouse(ctx, msg.DX, msg.DY)
	case "s":
		return desk.ScrollWheel(ctx, msg.DX, msg.DY)
	case "mouse-down":
		return desk.MouseDown(ctx, msg.Button)
	case "mouse-up":
		return desk.MouseUp(ctx, msg.Button)
	case "mouse-click":
		return desk.MouseClick(ctx, msg.Button, msg.Count)
	case "key":
		return desk.PressKey(ctx, msg.Key, msg.Modifiers)
	case "text":
		return desk.TypeRemoteText(ctx, msg.Text)
	case "media":
		return desk.SendMediaKey(ctx, domain.RemoteMediaAction(msg.Action))
	}
	return domain.ErrInvalidConfig
}
