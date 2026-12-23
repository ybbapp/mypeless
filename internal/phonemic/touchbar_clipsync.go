package phonemic

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/clipsync"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/native"
	"github.com/ybbapp/mypeless/internal/touchbar"
)

const (
	defaultClipboardPollInterval = 450 * time.Millisecond
	maxExtendedControlBytes      = 96 * 1024
)

type touchBarStateMessage struct {
	Type string `json:"type"`
	domain.TouchBarState
}

type clipboardSyncMessage struct {
	Type           string                   `json:"type"`
	Mode           domain.ClipboardSyncMode `json:"mode"`
	AutoWrite      bool                     `json:"autoWrite"`
	ID             string                   `json:"id"`
	SHA256         string                   `json:"sha256"`
	Text           string                   `json:"text"`
	Preview        string                   `json:"preview"`
	OriginDeviceID string                   `json:"originDeviceId"`
	OriginName     string                   `json:"originName,omitempty"`
	OriginPlatform string                   `json:"originPlatform,omitempty"`
	CreatedAtMs    int64                    `json:"createdAtMs"`
	ByteLen        int                      `json:"byteLen"`
}

type clipboardHistoryMessage struct {
	Type  string                     `json:"type"`
	Mode  domain.ClipboardSyncMode   `json:"mode"`
	Items []domain.ClipboardSyncItem `json:"items"`
}

type clipboardPushCommand struct {
	ID             string
	SHA256         string
	Text           string
	OriginDeviceID string
	OriginName     string
	OriginPlatform string
	CreatedAtMs    int64
	ByteLen        int
	Manual         bool
}

type touchBarCoordinator struct {
	resolver      *touchbar.Resolver
	settings      domain.TouchBarSettings
	actionHandler func(ctx context.Context, kind, action string) error
	lastState     domain.TouchBarState
	hasState      bool
	revision      uint64
}

func (tb *touchBarCoordinator) getResolver() *touchbar.Resolver {
	if tb.resolver == nil {
		tb.resolver = touchbar.NewResolver()
	}
	return tb.resolver
}

func cloneTouchBarSettings(cfg domain.TouchBarSettings) domain.TouchBarSettings {
	out := domain.TouchBarSettings{
		Disabled: cfg.Disabled,
	}
	if len(cfg.CustomProfiles) > 0 {
		out.CustomProfiles = make([]domain.TouchBarProfile, len(cfg.CustomProfiles))
		for i, p := range cfg.CustomProfiles {
			cp := p
			cp.MatchApps = slices.Clone(p.MatchApps)
			if len(p.Items) > 0 {
				cp.Items = make([]domain.TouchBarItem, len(p.Items))
				for j, item := range p.Items {
					ci := item
					ci.Modifiers = slices.Clone(item.Modifiers)
					cp.Items[j] = ci
				}
			}
			out.CustomProfiles[i] = cp
		}
	}
	return out
}

func activeRemoteApp(apps []domain.RemoteAppInfo) (name, bundleID string, pid int) {
	for _, app := range apps {
		if app.Active {
			return app.Name, app.BundleID, app.PID
		}
	}
	return "", "", 0
}

// SetTouchBarSettings updates dynamic Touch Bar settings and immediately pushes
// an updated touchbar-state to connected peers when the resolved state changes.
func (s *Service) SetTouchBarSettings(cfg domain.TouchBarSettings) {
	cloned := cloneTouchBarSettings(cfg)
	remote := &s.remote
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if reflect.DeepEqual(remote.touchBar.settings, cloned) {
		return
	}
	remote.touchBar.settings = cloned
	if remote.control != nil && remote.enabled {
		s.refreshTouchBarLocked(context.Background(), remote.apps, false)
	}
}

// SetTouchBarActionHandler installs the callback invoked for client
// touchbar-action messages with kind "ai" or "action".
func (s *Service) SetTouchBarActionHandler(fn func(ctx context.Context, kind, action string) error) {
	remote := &s.remote
	remote.mu.Lock()
	remote.touchBar.actionHandler = fn
	remote.mu.Unlock()
}

func (s *Service) refreshTouchBarLocked(ctx context.Context, apps []domain.RemoteAppInfo, force bool) {
	remote := &s.remote
	if remote.control == nil || !remote.enabled {
		return
	}
	appName, bundleID, pid := activeRemoteApp(apps)
	resolver := remote.touchBar.getResolver()
	cfg := cloneTouchBarSettings(remote.touchBar.settings)
	remote.touchBar.revision++
	rev := remote.touchBar.revision

	remote.mu.Unlock()
	state := resolver.Resolve(ctx, appName, bundleID, pid, cfg)
	remote.mu.Lock()

	if rev != remote.touchBar.revision || remote.control == nil || !remote.enabled {
		return
	}
	if !force && remote.touchBar.hasState && touchbar.Equal(remote.touchBar.lastState, state) {
		return
	}
	remote.touchBar.lastState = state
	remote.touchBar.hasState = true
	data, err := json.Marshal(touchBarStateMessage{
		Type:          "touchbar-state",
		TouchBarState: state,
	})
	if err != nil {
		return
	}
	s.broadcastPayloadLocked(string(data), remote.control)
}

func (s *Service) broadcastPayloadLocked(payload string, primary *webrtc.DataChannel) {
	sentPrimary := false
	for _, channel := range s.openChannels() {
		if channel == primary {
			sentPrimary = true
		}
		_ = channel.SendText(payload)
	}
	if !sentPrimary && primary != nil && primary.ReadyState() == webrtc.DataChannelStateOpen {
		_ = primary.SendText(payload)
	}
}

func (s *Service) replayTouchBarLocked(channel *webrtc.DataChannel) {
	remote := &s.remote
	if !remote.touchBar.hasState || channel == nil || channel.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	data, err := json.Marshal(touchBarStateMessage{
		Type:          "touchbar-state",
		TouchBarState: remote.touchBar.lastState,
	})
	if err == nil {
		_ = channel.SendText(string(data))
	}
}

func (remote *remoteSession) syncInputMirrorLocked(current *peer) {
	want := current != nil && remote.enabled && remote.accessibility && remote.inputMirror.Available(remote.enabled, remote.accessibility)
	if !want {
		if remote.mirrorControl != nil {
			remote.inputMirror.Stop()
			remote.mirrorControl = nil
		}
		return
	}
	if remote.mirrorControl == current.control {
		return
	}
	dc := current.control
	remote.mirrorControl = dc
	remote.inputMirror.Start(current.ctx, func(payload string) error {
		if dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen {
			return errControl
		}
		return dc.SendText(payload)
	})
}

func (remote *remoteSession) dispatchTouchBarActionLocked(sender *peer, msg remoteCommand) {
	if remote.touchBar.settings.Disabled || sender.ctx.Err() != nil {
		return
	}
	handler := remote.touchBar.actionHandler
	dictate := remote.dictate
	dc := remote.control
	peerCtx := sender.ctx
	kind, action := msg.TouchBarKind, msg.Action

	go func() {
		var err error
		if handler != nil {
			err = handler(peerCtx, kind, action)
		} else if kind == string(domain.TouchBarKindAction) && action == domain.TouchBarActionVoice && dictate != nil {
			err = dictate(peerCtx, domain.RemoteStart)
		}
		if errors.Is(err, domain.ErrPermissionRequired) && dc != nil && dc.ReadyState() == webrtc.DataChannelStateOpen {
			_ = dc.SendText(`{"type":"remote-error","code":"permission_required"}`)
		}
	}()
}

// clipboardOps abstracts native pasteboard access so unit tests can inject
// deterministic fakes without touching the host macOS pasteboard.
type clipboardOps struct {
	changeCount func(context.Context) (int, error)
	read        func(context.Context) (native.ClipboardSnapshotMeta, error)
	write       func(context.Context, string) (int, error)
}

func (o clipboardOps) changeCountFn() func(context.Context) (int, error) {
	if o.changeCount != nil {
		return o.changeCount
	}
	return native.ClipboardChangeCount
}

func (o clipboardOps) readFn() func(context.Context) (native.ClipboardSnapshotMeta, error) {
	if o.read != nil {
		return o.read
	}
	return native.ReadClipboardForSync
}

func (o clipboardOps) writeFn() func(context.Context, string) (int, error) {
	if o.write != nil {
		return o.write
	}
	return native.WriteClipboardForSync
}

// clipboardCoordinator manages cross-device clipboard sync state and the
// lightweight macOS pasteboard watcher loop.
//
// Its mutex (mu) is strictly a leaf lock: it must never acquire Service.mu or
// remoteSession.mu, and must never invoke pasteboard I/O, network sends, or
// wait on goroutine shutdown while locked.
type clipboardCoordinator struct {
	mu                sync.Mutex
	engine            *clipsync.Engine
	settings          domain.ClipboardSyncSettings
	configured        bool
	ops               clipboardOps
	pollInterval      time.Duration
	now               func() time.Time
	peerPlatforms     map[string]string
	modeChangeHandler func(domain.ClipboardSyncMode) error

	gen           uint64
	cancel        context.CancelFunc
	done          chan struct{}
	activeControl *webrtc.DataChannel
	hasLastChange bool
	lastChange    int
}

func (c *clipboardCoordinator) mode() domain.ClipboardSyncMode {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.settings.Normalized().Mode
}

func (c *clipboardCoordinator) ensureEngineLocked(deviceID, hostName, platform string) *clipsync.Engine {
	if c.engine != nil {
		return c.engine
	}
	if strings.TrimSpace(deviceID) == "" {
		deviceID = "desktop"
	}
	if strings.TrimSpace(hostName) == "" {
		hostName = "Mac"
	}
	if strings.TrimSpace(platform) == "" {
		platform = runtime.GOOS
	}
	c.engine = clipsync.NewEngine(clipsync.Config{
		SelfDeviceID: deviceID,
		SelfName:     hostName,
		SelfPlatform: platform,
		Mode:         c.settings.Normalized().Mode,
		Now:          c.now,
	})
	return c.engine
}

func (c *clipboardCoordinator) setSettings(cfg domain.ClipboardSyncSettings, deviceID, hostName, platform string) bool {
	cfg = cfg.Normalized()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.configured && c.settings.Normalized() == cfg {
		return false
	}
	c.configured = true
	c.settings = cfg
	eng := c.ensureEngineLocked(deviceID, hostName, platform)
	eng.SetMode(cfg.Mode)
	return true
}

func (c *clipboardCoordinator) setPeerPlatform(deviceID, platform string) {
	deviceID = strings.TrimSpace(deviceID)
	platform = domain.NormalizeClipboardPlatform(platform)
	if deviceID == "" || platform == "" {
		return
	}
	c.mu.Lock()
	if c.peerPlatforms == nil {
		c.peerPlatforms = make(map[string]string)
	}
	c.peerPlatforms[deviceID] = platform
	c.mu.Unlock()
}

func (c *clipboardCoordinator) cachedPeerPlatform(deviceID string) string {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.peerPlatforms[deviceID]
}

func (c *clipboardCoordinator) history() (domain.ClipboardSyncMode, []domain.ClipboardSyncItem) {
	c.mu.Lock()
	mode := c.settings.Normalized().Mode
	eng := c.engine
	c.mu.Unlock()
	if eng == nil {
		return mode, []domain.ClipboardSyncItem{}
	}
	items := eng.History()
	if items == nil {
		items = []domain.ClipboardSyncItem{}
	}
	return mode, items
}

func (c *clipboardCoordinator) isRunningFor(dc *webrtc.DataChannel) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cancel != nil && c.activeControl == dc
}

func (c *clipboardCoordinator) detachLocked() (context.CancelFunc, chan struct{}) {
	cancel := c.cancel
	done := c.done
	c.cancel = nil
	c.done = nil
	c.activeControl = nil
	return cancel, done
}

func (c *clipboardCoordinator) stop() {
	c.mu.Lock()
	c.gen++
	cancel, done := c.detachLocked()
	c.mu.Unlock()
	stopLoopHandles(cancel, done)
}

func (c *clipboardCoordinator) pollDuration() time.Duration {
	if c.pollInterval > 0 {
		return c.pollInterval
	}
	return defaultClipboardPollInterval
}

func (c *clipboardCoordinator) start(
	ctx context.Context,
	dc *webrtc.DataChannel,
	deviceID, hostName, platform string,
	onLocalItem func(domain.ClipboardSyncItem),
) {
	c.stop()
	if ctx == nil || dc == nil || onLocalItem == nil {
		return
	}
	c.mu.Lock()
	if c.settings.Normalized().Mode == domain.ClipboardSyncOff {
		c.mu.Unlock()
		return
	}
	c.ensureEngineLocked(deviceID, hostName, platform)
	loopCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	c.gen++
	gen := c.gen
	c.cancel = cancel
	c.done = done
	c.activeControl = dc
	interval := c.pollDuration()
	ops := c.ops
	c.mu.Unlock()

	go c.watchLoop(loopCtx, gen, done, interval, ops, onLocalItem)
}

func (c *clipboardCoordinator) watchLoop(
	ctx context.Context,
	gen uint64,
	done chan struct{},
	interval time.Duration,
	ops clipboardOps,
	onLocalItem func(domain.ClipboardSyncItem),
) {
	defer close(done)

	changeCountFn := ops.changeCountFn()
	readFn := ops.readFn()

	// Seed the initial pasteboard changeCount so stale pre-connect clipboard
	// contents are not spuriously pushed; clients can request it via clipboard-pull.
	if cc, err := changeCountFn(ctx); err == nil {
		c.mu.Lock()
		if c.gen == gen && !c.hasLastChange {
			c.lastChange = cc
			c.hasLastChange = true
		}
		c.mu.Unlock()
	} else if errors.Is(err, errors.ErrUnsupported) {
		return
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if stop := c.pollClipboardOnce(ctx, gen, changeCountFn, readFn, onLocalItem); stop {
			return
		}
	}
}

func (c *clipboardCoordinator) pollClipboardOnce(
	ctx context.Context,
	gen uint64,
	changeCountFn func(context.Context) (int, error),
	readFn func(context.Context) (native.ClipboardSnapshotMeta, error),
	onLocalItem func(domain.ClipboardSyncItem),
) (stopLoop bool) {
	cc, err := changeCountFn(ctx)
	if err != nil {
		return errors.Is(err, errors.ErrUnsupported)
	}

	c.mu.Lock()
	if c.gen != gen || c.settings.Normalized().Mode == domain.ClipboardSyncOff {
		c.mu.Unlock()
		return true
	}
	if c.hasLastChange && cc == c.lastChange {
		c.mu.Unlock()
		return false
	}
	eng := c.engine
	c.mu.Unlock()

	meta, err := readFn(ctx)
	if err != nil {
		return errors.Is(err, errors.ErrUnsupported)
	}

	c.mu.Lock()
	if c.gen != gen {
		c.mu.Unlock()
		return true
	}
	c.lastChange = meta.ChangeCount
	c.hasLastChange = true
	c.mu.Unlock()

	if eng == nil {
		return false
	}
	item, ok := eng.ObserveLocal(meta.Text, meta.Concealed)
	if ok {
		onLocalItem(item)
	}
	return false
}

func (c *clipboardCoordinator) noteChangeCount(cc int) {
	c.mu.Lock()
	c.lastChange = cc
	c.hasLastChange = true
	c.mu.Unlock()
}

func (c *clipboardCoordinator) getOps() clipboardOps {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ops
}

func (c *clipboardCoordinator) receiveRemote(
	deviceID, hostName, platform string,
	item domain.ClipboardSyncItem,
	localCurrentText string,
	peerPlatform string,
	manual bool,
) (applyToLocal bool, accepted bool, latest domain.ClipboardSyncItem) {
	c.mu.Lock()
	eng := c.ensureEngineLocked(deviceID, hostName, platform)
	c.mu.Unlock()

	applyToLocal, accepted = eng.ReceiveRemote(item, localCurrentText, peerPlatform)
	if !accepted {
		return false, false, domain.ClipboardSyncItem{}
	}
	if !applyToLocal && manual {
		if localCurrentText == "" || clipsync.HashText(localCurrentText) != clipsync.HashText(item.Text) {
			applyToLocal = true
			eng.MarkAppliedToLocal(item.Text)
		}
	}
	latest, _ = eng.Latest()
	return applyToLocal, true, latest
}

func (c *clipboardCoordinator) prepareManualSend(deviceID, hostName, platform, text string) (domain.ClipboardSyncItem, bool) {
	c.mu.Lock()
	eng := c.ensureEngineLocked(deviceID, hostName, platform)
	c.mu.Unlock()
	return eng.PrepareManualSend(text)
}

func (s *Service) clipboardIdentity() (deviceID, hostName, platform string) {
	s.mu.Lock()
	deviceID = s.state.DeviceID
	hostName = s.state.HostName
	s.mu.Unlock()
	return deviceID, hostName, runtime.GOOS
}

func parseClipboardSyncMode(raw string) (domain.ClipboardSyncMode, bool) {
	switch domain.ClipboardSyncMode(strings.ToLower(strings.TrimSpace(raw))) {
	case domain.ClipboardSyncSmart:
		return domain.ClipboardSyncSmart, true
	case domain.ClipboardSyncAuto:
		return domain.ClipboardSyncAuto, true
	case domain.ClipboardSyncManual:
		return domain.ClipboardSyncManual, true
	case domain.ClipboardSyncOff:
		return domain.ClipboardSyncOff, true
	default:
		return "", false
	}
}

// SetClipboardSyncModeChangeHandler installs the callback invoked when a remote
// controller updates the clipboard sync mode via clipboard-set-mode.
func (s *Service) SetClipboardSyncModeChangeHandler(fn func(domain.ClipboardSyncMode) error) {
	c := &s.remote.clipSync
	c.mu.Lock()
	c.modeChangeHandler = fn
	c.mu.Unlock()
}

// SetClipboardSyncSettings updates cross-device clipboard sync preferences,
// toggles the background pasteboard watcher accordingly, and notifies peers.
func (s *Service) SetClipboardSyncSettings(cfg domain.ClipboardSyncSettings) {
	s.setClipboardSyncSettings(cfg, false)
}

func (s *Service) setClipboardSyncSettings(cfg domain.ClipboardSyncSettings, forceBroadcast bool) bool {
	cfg = cfg.Normalized()
	deviceID, hostName, platform := s.clipboardIdentity()

	remote := &s.remote
	remote.mu.Lock()
	defer remote.mu.Unlock()
	changed := remote.clipSync.setSettings(cfg, deviceID, hostName, platform)
	if !changed && !forceBroadcast {
		return false
	}
	if changed {
		s.mu.Lock()
		current := s.remotePeerLocked()
		s.mu.Unlock()
		s.syncClipboardWatcherLocked(current)
	}
	s.broadcastClipboardHistoryLocked()
	return changed
}

func (s *Service) syncClipboardWatcherLocked(current *peer) {
	remote := &s.remote
	mode := remote.clipSync.mode()
	want := current != nil && remote.enabled && mode != domain.ClipboardSyncOff
	if !want {
		remote.clipSync.stop()
		return
	}
	if remote.clipSync.isRunningFor(current.control) {
		return
	}
	deviceID, hostName, platform := s.clipboardIdentity()
	remote.clipSync.start(current.ctx, current.control, deviceID, hostName, platform, func(item domain.ClipboardSyncItem) {
		s.broadcastClipboardSyncItem(item, "")
	})
}

func (s *Service) sendClipboardHistory(dc *webrtc.DataChannel) {
	if dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	mode, items := s.remote.clipSync.history()
	data, err := json.Marshal(clipboardHistoryMessage{
		Type:  "clipboard-history",
		Mode:  mode,
		Items: items,
	})
	if err == nil {
		_ = dc.SendText(string(data))
	}
}

func (s *Service) broadcastClipboardHistoryLocked() {
	mode, items := s.remote.clipSync.history()
	data, err := json.Marshal(clipboardHistoryMessage{
		Type:  "clipboard-history",
		Mode:  mode,
		Items: items,
	})
	if err != nil {
		return
	}
	s.broadcastPayloadLocked(string(data), s.remote.control)
}

func (s *Service) sendClipboardSyncToChannel(
	dc *webrtc.DataChannel,
	mode domain.ClipboardSyncMode,
	peerPlatform string,
	item domain.ClipboardSyncItem,
) {
	if dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	msg := clipboardSyncMessage{
		Type:           "clipboard-sync",
		Mode:           mode,
		AutoWrite:      clipsync.ShouldAutoWriteForPeer(mode, peerPlatform),
		ID:             item.ID,
		SHA256:         item.SHA256,
		Text:           item.Text,
		Preview:        item.Preview,
		OriginDeviceID: item.OriginDeviceID,
		OriginName:     item.OriginName,
		OriginPlatform: item.OriginPlatform,
		CreatedAtMs:    item.CreatedAtMs,
		ByteLen:        item.ByteLen,
	}
	if data, err := json.Marshal(msg); err == nil {
		_ = dc.SendText(string(data))
	}
}

type clipboardPeerTarget struct {
	deviceID   string
	deviceName string
	dc         *webrtc.DataChannel
}

func (s *Service) broadcastClipboardSyncItem(item domain.ClipboardSyncItem, excludeClientID string) {
	mode := s.remote.clipSync.mode()
	if mode == domain.ClipboardSyncOff {
		return
	}

	s.mu.Lock()
	var targets []clipboardPeerTarget
	if s.room != nil {
		for _, current := range s.room.peers {
			if current.clientID == excludeClientID || !current.connected || !channelOpen(current.control) {
				continue
			}
			targets = append(targets, clipboardPeerTarget{
				deviceID:   current.deviceID,
				deviceName: current.deviceName,
				dc:         current.control,
			})
		}
	}
	s.mu.Unlock()

	for _, target := range targets {
		platform := s.inferPeerPlatform(target.deviceID, target.deviceName)
		s.sendClipboardSyncToChannel(target.dc, mode, platform, item)
	}
}

func (s *Service) handleClipboardPush(sender *peer, push clipboardPushCommand) {
	mode := s.remote.clipSync.mode()
	if mode == domain.ClipboardSyncOff || sender == nil || sender.ctx.Err() != nil {
		return
	}

	peerPlatform := domain.NormalizeClipboardPlatform(push.OriginPlatform)
	if peerPlatform != "" {
		s.remote.clipSync.setPeerPlatform(sender.deviceID, peerPlatform)
	} else {
		peerPlatform = s.inferPeerPlatform(sender.deviceID, sender.deviceName)
	}

	ops := s.remote.clipSync.getOps()
	var localText string
	if meta, err := ops.readFn()(sender.ctx); err == nil && !meta.Concealed {
		localText = meta.Text
	}

	originDeviceID := strings.TrimSpace(push.OriginDeviceID)
	if originDeviceID == "" {
		originDeviceID = sender.deviceID
	}
	originName := strings.TrimSpace(push.OriginName)
	if originName == "" {
		originName = sender.deviceName
	}

	item := domain.ClipboardSyncItem{
		ID:             strings.TrimSpace(push.ID),
		SHA256:         strings.TrimSpace(push.SHA256),
		Text:           push.Text,
		OriginDeviceID: originDeviceID,
		OriginName:     originName,
		OriginPlatform: peerPlatform,
		CreatedAtMs:    push.CreatedAtMs,
		ByteLen:        len(push.Text),
	}

	deviceID, hostName, selfPlatform := s.clipboardIdentity()
	applyToLocal, accepted, latest := s.remote.clipSync.receiveRemote(
		deviceID, hostName, selfPlatform,
		item, localText, peerPlatform, push.Manual,
	)
	if !accepted {
		return
	}

	if applyToLocal {
		if cc, err := ops.writeFn()(sender.ctx, latest.Text); err == nil {
			s.remote.clipSync.noteChangeCount(cc)
		}
	}

	s.broadcastClipboardSyncItem(latest, sender.clientID)
}

func (s *Service) handleClipboardPull(sender *peer, dc *webrtc.DataChannel) {
	mode := s.remote.clipSync.mode()
	if mode == domain.ClipboardSyncOff || sender == nil || dc == nil || sender.ctx.Err() != nil {
		return
	}

	ops := s.remote.clipSync.getOps()
	if meta, err := ops.readFn()(sender.ctx); err == nil {
		s.remote.clipSync.noteChangeCount(meta.ChangeCount)
		if !meta.Concealed && domain.ValidClipboardSyncText(meta.Text) {
			deviceID, hostName, selfPlatform := s.clipboardIdentity()
			if item, ok := s.remote.clipSync.prepareManualSend(deviceID, hostName, selfPlatform, meta.Text); ok {
				platform := s.inferPeerPlatform(sender.deviceID, sender.deviceName)
				s.sendClipboardSyncToChannel(dc, mode, platform, item)
			}
		}
	}

	s.sendClipboardHistory(dc)
}

func (s *Service) handleClipboardSetMode(sender *peer, rawMode domain.ClipboardSyncMode) {
	if sender == nil || sender.ctx.Err() != nil {
		return
	}
	mode, ok := parseClipboardSyncMode(string(rawMode))
	if !ok {
		return
	}
	s.setClipboardSyncSettings(domain.ClipboardSyncSettings{Mode: mode}, true)

	c := &s.remote.clipSync
	c.mu.Lock()
	handler := c.modeChangeHandler
	c.mu.Unlock()
	if handler != nil {
		go func() {
			_ = handler(mode)
		}()
	}
}

func (s *Service) inferPeerPlatform(deviceID, deviceName string) string {
	if cached := s.remote.clipSync.cachedPeerPlatform(deviceID); cached != "" {
		return cached
	}

	s.mu.Lock()
	for id, mob := range s.discovery.mobiles {
		if (deviceID != "" && id == deviceID) || (deviceName != "" && strings.EqualFold(mob.name, deviceName)) {
			if p := domain.NormalizeClipboardPlatform(mob.platform); p != "" {
				s.mu.Unlock()
				return p
			}
		}
	}
	s.mu.Unlock()

	return inferPlatformFromDeviceName(deviceName)
}

func inferPlatformFromDeviceName(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return ""
	}
	switch {
	case strings.Contains(lower, "ipad") || strings.Contains(lower, "ipados"):
		return "ipados"
	case strings.Contains(lower, "iphone") || strings.Contains(lower, "ios"):
		return "ios"
	case containsAny(lower, "android", "pixel", "galaxy", "xiaomi", "redmi", "meizu", "oppo", "vivo", "oneplus", "huawei", "honor", "samsung", "motorola", "nothing"):
		return "android"
	case containsAny(lower, "web", "browser", "chrome", "firefox", "edge", "safari"):
		return "web"
	case containsAny(lower, "windows", "win10", "win11", "surface"):
		return "windows"
	case containsAny(lower, "macbook", "imac", "mac mini", "mac studio", "mac pro", "macos"):
		return "macos"
	default:
		return ""
	}
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
