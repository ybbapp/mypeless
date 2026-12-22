//go:build darwin

package native

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	// kCGHIDEventTap (0) injects into the global HID stream so Dock/WindowServer
	// receives the held Command+Tab lifecycle. Tunable against kCGSessionEventTap (1).
	cgEventTapHID              uint32 = 0
	cgEventTapSession          uint32 = 1
	appSwitchDefaultTapLocation       = cgEventTapHID

	cgEventSourceStatePrivate         int32 = -1 // kCGEventSourceStatePrivate
	cgEventSourceStateCombinedSession int32 = 0  // kCGEventSourceStateCombinedSessionState
	cgEventSourceStateHIDSystem       int32 = 1  // kCGEventSourceStateHIDSystemState

	cgEventKeyDown      uint32 = 10 // kCGEventKeyDown
	cgEventKeyUp        uint32 = 11 // kCGEventKeyUp
	cgEventFlagsChanged uint32 = 12 // kCGEventFlagsChanged

	cgFlagMaskDeviceLeftCmd uint64 = 1 << 3  // NX_DEVICELCMDKEYMASK (0x00000008)
	cgFlagMaskShift         uint64 = 1 << 17 // kCGEventFlagMaskShift
	cgFlagMaskControl       uint64 = 1 << 18 // kCGEventFlagMaskControl
	cgFlagMaskOption        uint64 = 1 << 19 // kCGEventFlagMaskAlternate
	cgFlagMaskCommand       uint64 = 1 << 20 // kCGEventFlagMaskCommand
	cgFlagMaskNumericPad    uint64 = 1 << 21 // kCGEventFlagMaskNumericPad
	cgFlagMaskSecondaryFn   uint64 = 1 << 23 // kCGEventFlagMaskSecondaryFn
	cgFlagMaskModifiers            = cgFlagMaskShift | cgFlagMaskControl | cgFlagMaskOption | cgFlagMaskCommand
	cgFlagMaskLeftCmd              = cgFlagMaskCommand | cgFlagMaskDeviceLeftCmd
	cgFlagMaskArrowCmd             = cgFlagMaskLeftCmd | cgFlagMaskNumericPad | cgFlagMaskSecondaryFn

	keyCodeTab        uint16 = 48
	keyCodeEscape     uint16 = 53
	keyCodeLeftCmd    uint16 = 55
	keyCodeLeftArrow  uint16 = 123
	keyCodeRightArrow uint16 = 124

	appSwitchInactivityTimeout  = 1500 * time.Millisecond
	appSwitchHardLimit          = 30 * time.Second
	appSwitchMaxStepDelta       = 16
	appSwitchKeyPressDelay      = 8 * time.Millisecond
	appSwitchBeginSettleDelay   = 20 * time.Millisecond
	appSwitchStepHoldDelay      = 10 * time.Millisecond
	appSwitchStepGapDelay       = 10 * time.Millisecond
	appSwitchCancelKeyDelay     = 8 * time.Millisecond
	appSwitchReleaseVerifyDelay = 10 * time.Millisecond
	appSwitchConflictPollDelay  = 10 * time.Millisecond
	appSwitchConflictPollMax    = 3
)

var (
	errAppSwitchNotActive = errors.New("app switcher is not active")
	errAppSwitchExpired   = errors.New("app switcher session expired")
	errAppSwitchBusy      = errors.Join(domain.ErrBusy, errors.New("app switcher busy"))
	errAppSwitchConflict  = errors.Join(domain.ErrBusy, errors.New("physical modifier conflict"))
)

type appSwitchEventAPI interface {
	axTrusted() bool
	preflightPost() bool
	createSource(stateID int32) uintptr
	sourceFlagsState(stateID int32) uint64
	createKey(source uintptr, keyCode uint16, down bool) uintptr
	getEventType(ev uintptr) uint32
	setEventType(ev uintptr, kind uint32)
	setFlags(ev uintptr, flags uint64)
	setInt(ev uintptr, field uint32, value int64)
	postEvent(tap uint32, ev uintptr)
	release(ref uintptr)
}

type macAppSwitchAPI struct {
	api *macAPI
}

func (m macAppSwitchAPI) axTrusted() bool {
	return m.api != nil && m.api.axTrusted != nil && m.api.axTrusted()
}

func (m macAppSwitchAPI) preflightPost() bool {
	if m.api == nil {
		return false
	}
	if m.api.preflightPost == nil {
		return true
	}
	return m.api.preflightPost()
}

func (m macAppSwitchAPI) createSource(stateID int32) uintptr {
	if m.api == nil || m.api.createSource == nil {
		return 0
	}
	return m.api.createSource(stateID)
}

func (m macAppSwitchAPI) sourceFlagsState(stateID int32) uint64 {
	if m.api == nil || m.api.sourceFlagsState == nil {
		return 0
	}
	return m.api.sourceFlagsState(stateID)
}

func (m macAppSwitchAPI) createKey(source uintptr, keyCode uint16, down bool) uintptr {
	if m.api == nil || m.api.createKey == nil {
		return 0
	}
	return m.api.createKey(source, keyCode, down)
}

func (m macAppSwitchAPI) getEventType(ev uintptr) uint32 {
	if m.api == nil || m.api.getEventType == nil {
		return 0
	}
	return m.api.getEventType(ev)
}

func (m macAppSwitchAPI) setEventType(ev uintptr, kind uint32) {
	if m.api != nil && m.api.setEventType != nil {
		m.api.setEventType(ev, kind)
	}
}

func (m macAppSwitchAPI) setFlags(ev uintptr, flags uint64) {
	if m.api != nil && m.api.setFlags != nil {
		m.api.setFlags(ev, flags)
	}
}

func (m macAppSwitchAPI) setInt(ev uintptr, field uint32, value int64) {
	if m.api != nil && m.api.setInt != nil {
		m.api.setInt(ev, field, value)
	}
}

func (m macAppSwitchAPI) postEvent(tap uint32, ev uintptr) {
	if m.api != nil && m.api.postEvent != nil {
		m.api.postEvent(tap, ev)
	}
}

func (m macAppSwitchAPI) release(ref uintptr) {
	if ref != 0 && m.api != nil && m.api.release != nil {
		m.api.release(ref)
	}
}

type appSwitchTimer interface {
	Stop() bool
	Reset(time.Duration) bool
}

type appSwitchClock interface {
	Now() time.Time
	AfterFunc(time.Duration, func()) appSwitchTimer
	Sleep(time.Duration)
}

type realAppSwitchClock struct{}

func (realAppSwitchClock) Now() time.Time { return time.Now() }
func (realAppSwitchClock) AfterFunc(d time.Duration, fn func()) appSwitchTimer {
	return time.AfterFunc(d, fn)
}
func (realAppSwitchClock) Sleep(d time.Duration) {
	if d > 0 {
		time.Sleep(d)
	}
}

// appSwitcher serializes macOS Cmd+Tab hold/step/commit/cancel with built-in
// inactivity and hard-limit watchdogs so Command can never remain stuck.
type appSwitcher struct {
	mu                sync.Mutex
	api               appSwitchEventAPI
	clock             appSwitchClock
	tapLocation       uint32
	inactivityTimeout time.Duration
	hardLimit         time.Duration
	onAutoCancel      func(reason string)

	active             bool
	gen                uint64
	source             uintptr
	cmdRelease         uintptr
	lastActivity       time.Time
	inactivityDeadline time.Time
	hardDeadline       time.Time
	inactivityTimer    appSwitchTimer
	hardTimer          appSwitchTimer
}

func newMacAppSwitcher(api *macAPI) *appSwitcher {
	return newAppSwitcher(macAppSwitchAPI{api: api}, realAppSwitchClock{})
}

func newAppSwitcher(api appSwitchEventAPI, clock appSwitchClock) *appSwitcher {
	if clock == nil {
		clock = realAppSwitchClock{}
	}
	return &appSwitcher{
		api:               api,
		clock:             clock,
		tapLocation:       appSwitchDefaultTapLocation,
		inactivityTimeout: appSwitchInactivityTimeout,
		hardLimit:         appSwitchHardLimit,
	}
}

func (s *appSwitcher) Available() bool {
	if s == nil || s.api == nil {
		return false
	}
	return s.api.axTrusted() && s.api.preflightPost()
}

func (s *appSwitcher) Active() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	active := s.active
	s.mu.Unlock()
	return active
}

func (s *appSwitcher) SetAutoCancelHandler(fn func(reason string)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.onAutoCancel = fn
	s.mu.Unlock()
}

func (s *appSwitcher) prepareEvent(ev uintptr, kind uint32, flags uint64) {
	if kind != 0 && s.api.getEventType(ev) != kind {
		s.api.setEventType(ev, kind)
	}
	s.api.setFlags(ev, flags)
	s.api.setInt(ev, cgEventSourceUserData, domain.InjectedEventMarker)
}

func (s *appSwitcher) postAndRelease(ev uintptr) {
	if ev == 0 {
		return
	}
	s.api.postEvent(s.tapLocation, ev)
	s.api.release(ev)
}

func (s *appSwitcher) releaseFlags() uint64 {
	// Preserve any non-Command physical modifiers held by the user; when no
	// physical modifiers are pressed, emit flagsChanged(0).
	return s.api.sourceFlagsState(cgEventSourceStateHIDSystem) & (cgFlagMaskModifiers &^ cgFlagMaskCommand)
}

func (s *appSwitcher) hasConflictingModifiersLocked() bool {
	if s.api.sourceFlagsState(cgEventSourceStateHIDSystem)&cgFlagMaskModifiers == 0 {
		return false
	}
	// Briefly wait for any just-posted synthetic modifier release (e.g. from a
	// preceding Cancel or ReleaseRemoteModifiers) to propagate through WindowServer.
	for range appSwitchConflictPollMax {
		s.clock.Sleep(appSwitchConflictPollDelay)
		if s.api.sourceFlagsState(cgEventSourceStateHIDSystem)&cgFlagMaskModifiers == 0 {
			return false
		}
	}
	return true
}

func (s *appSwitcher) Begin() error {
	if s == nil || s.api == nil {
		return errors.ErrUnsupported
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.api.axTrusted() || !s.api.preflightPost() {
		return domain.ErrPermissionRequired
	}
	if s.active {
		return errAppSwitchBusy
	}
	// Reject starting if the user is already physically holding modifiers.
	if s.hasConflictingModifiersLocked() {
		return errAppSwitchConflict
	}

	// Prefer kCGEventSourceStateCombinedSessionState so Dock's modal App Switcher
	// sees events bound to the active session state (fall back to Private if unavailable).
	source := s.api.createSource(cgEventSourceStateCombinedSession)
	if source == 0 {
		source = s.api.createSource(cgEventSourceStatePrivate)
	}
	if source == 0 {
		return errEvent
	}
	// Pre-allocate the Cmd release event before pressing Cmd down so release
	// can never fail due to allocation issues.
	cmdRelease := s.api.createKey(source, keyCodeLeftCmd, false)
	cmdDown := s.api.createKey(source, keyCodeLeftCmd, true)
	tabDown := s.api.createKey(source, keyCodeTab, true)
	tabUp := s.api.createKey(source, keyCodeTab, false)
	if cmdRelease == 0 || cmdDown == 0 || tabDown == 0 || tabUp == 0 {
		s.api.release(tabUp)
		s.api.release(tabDown)
		s.api.release(cmdDown)
		s.api.release(cmdRelease)
		s.api.release(source)
		return errEvent
	}

	s.prepareEvent(cmdRelease, cgEventFlagsChanged, 0)
	s.prepareEvent(cmdDown, cgEventFlagsChanged, cgFlagMaskLeftCmd)
	s.prepareEvent(tabDown, cgEventKeyDown, cgFlagMaskLeftCmd)
	s.prepareEvent(tabUp, cgEventKeyUp, cgFlagMaskLeftCmd)

	now := s.clock.Now()
	s.gen++
	gen := s.gen
	s.active = true
	s.source = source
	s.cmdRelease = cmdRelease
	s.lastActivity = now
	s.hardDeadline = now.Add(s.hardLimit)
	s.inactivityDeadline = now.Add(s.inactivityTimeout)
	if s.inactivityDeadline.After(s.hardDeadline) {
		s.inactivityDeadline = s.hardDeadline
	}

	// Arm both watchdogs BEFORE posting the first Cmd down event.
	s.inactivityTimer = s.clock.AfterFunc(s.inactivityDeadline.Sub(now), func() {
		s.onWatchdog(gen, false)
	})
	s.hardTimer = s.clock.AfterFunc(s.hardLimit, func() {
		s.onWatchdog(gen, true)
	})

	s.postAndRelease(cmdDown)
	s.clock.Sleep(appSwitchKeyPressDelay)
	s.postAndRelease(tabDown)
	s.clock.Sleep(appSwitchKeyPressDelay)
	s.postAndRelease(tabUp)
	s.clock.Sleep(appSwitchBeginSettleDelay)
	return nil
}

func (s *appSwitcher) Step(delta int) error {
	if s == nil || s.api == nil {
		return errors.ErrUnsupported
	}
	if delta == 0 || delta < -appSwitchMaxStepDelta || delta > appSwitchMaxStepDelta {
		return errRemote
	}

	var autoReason string
	var onAuto func(string)
	err := func() error {
		s.mu.Lock()
		defer s.mu.Unlock()

		if !s.active {
			return errAppSwitchNotActive
		}
		if !s.api.axTrusted() || !s.api.preflightPost() {
			s.cancelLocked()
			return domain.ErrPermissionRequired
		}
		now := s.clock.Now()
		if reason := s.expiredReasonLocked(now); reason != "" {
			s.cancelLocked()
			autoReason = reason
			onAuto = s.onAutoCancel
			return errAppSwitchExpired
		}
		s.renewLocked(now)

		// While macOS Dock's Cmd+Tab panel is open, RightArrow (124) and LeftArrow (123)
		// with Command held move the selection directly without toggling Shift flagsChanged.
		keyCode := keyCodeRightArrow
		count := delta
		if delta < 0 {
			keyCode = keyCodeLeftArrow
			count = -delta
		}
		for i := range count {
			keyDown := s.api.createKey(s.source, keyCode, true)
			keyUp := s.api.createKey(s.source, keyCode, false)
			if keyDown == 0 || keyUp == 0 {
				s.api.release(keyUp)
				s.api.release(keyDown)
				s.cancelLocked()
				return errEvent
			}
			s.prepareEvent(keyDown, cgEventKeyDown, cgFlagMaskArrowCmd)
			s.prepareEvent(keyUp, cgEventKeyUp, cgFlagMaskArrowCmd)
			s.postAndRelease(keyDown)
			s.clock.Sleep(appSwitchStepHoldDelay)
			s.postAndRelease(keyUp)
			if i+1 < count {
				s.clock.Sleep(appSwitchStepGapDelay)
			}
		}
		s.renewLocked(s.clock.Now())
		return nil
	}()
	if autoReason != "" && onAuto != nil {
		onAuto(autoReason)
	}
	return err
}

func (s *appSwitcher) Keepalive() error {
	if s == nil || s.api == nil {
		return errors.ErrUnsupported
	}
	var autoReason string
	var onAuto func(string)
	err := func() error {
		s.mu.Lock()
		defer s.mu.Unlock()

		if !s.active {
			return errAppSwitchNotActive
		}
		if !s.api.axTrusted() || !s.api.preflightPost() {
			s.cancelLocked()
			return domain.ErrPermissionRequired
		}
		now := s.clock.Now()
		if reason := s.expiredReasonLocked(now); reason != "" {
			s.cancelLocked()
			autoReason = reason
			onAuto = s.onAutoCancel
			return errAppSwitchExpired
		}
		s.renewLocked(now)
		return nil
	}()
	if autoReason != "" && onAuto != nil {
		onAuto(autoReason)
	}
	return err
}

func (s *appSwitcher) Commit() error {
	if s == nil || s.api == nil {
		return errors.ErrUnsupported
	}
	var autoReason string
	var onAuto func(string)
	err := func() error {
		s.mu.Lock()
		defer s.mu.Unlock()

		if !s.active {
			return errAppSwitchNotActive
		}
		now := s.clock.Now()
		if reason := s.expiredReasonLocked(now); reason != "" {
			s.cancelLocked()
			autoReason = reason
			onAuto = s.onAutoCancel
			return errAppSwitchExpired
		}
		s.releaseCmdLocked()
		return nil
	}()
	if autoReason != "" && onAuto != nil {
		onAuto(autoReason)
	}
	return err
}

// Cancel sends Escape while Command is still held, then unconditionally releases
// Command even if Escape fails. Completely idempotent and independent of caller ctx.
func (s *appSwitcher) Cancel() error {
	if s == nil || s.api == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.active {
		return nil
	}
	s.cancelLocked()
	return nil
}

func (s *appSwitcher) expiredReasonLocked(now time.Time) string {
	if !now.Before(s.hardDeadline) {
		return "hard_timeout"
	}
	if !now.Before(s.inactivityDeadline) {
		return "timeout"
	}
	return ""
}

func (s *appSwitcher) renewLocked(now time.Time) {
	s.lastActivity = now
	next := now.Add(s.inactivityTimeout)
	if next.After(s.hardDeadline) {
		next = s.hardDeadline
	}
	s.inactivityDeadline = next
	if s.inactivityTimer != nil {
		s.inactivityTimer.Reset(max(time.Nanosecond, next.Sub(now)))
	}
}

func (s *appSwitcher) onWatchdog(gen uint64, hard bool) {
	var reason string
	var onAuto func(string)

	s.mu.Lock()
	if !s.active || s.gen != gen {
		s.mu.Unlock()
		return
	}
	now := s.clock.Now()
	if hard {
		if now.Before(s.hardDeadline) {
			if s.hardTimer != nil {
				s.hardTimer.Reset(s.hardDeadline.Sub(now))
			}
			s.mu.Unlock()
			return
		}
		reason = "hard_timeout"
	} else {
		if now.Before(s.inactivityDeadline) && now.Before(s.hardDeadline) {
			next := s.inactivityDeadline
			if next.After(s.hardDeadline) {
				next = s.hardDeadline
			}
			if s.inactivityTimer != nil {
				s.inactivityTimer.Reset(next.Sub(now))
			}
			s.mu.Unlock()
			return
		}
		if !now.Before(s.hardDeadline) {
			reason = "hard_timeout"
		} else {
			reason = "timeout"
		}
	}
	s.cancelLocked()
	onAuto = s.onAutoCancel
	s.mu.Unlock()

	if onAuto != nil {
		onAuto(reason)
	}
}

func (s *appSwitcher) cancelLocked() {
	// Best-effort Escape while Command is still held to dismiss Dock switcher.
	if s.source != 0 {
		escDown := s.api.createKey(s.source, keyCodeEscape, true)
		escUp := s.api.createKey(s.source, keyCodeEscape, false)
		if escDown != 0 && escUp != 0 {
			s.prepareEvent(escDown, cgEventKeyDown, cgFlagMaskLeftCmd)
			s.prepareEvent(escUp, cgEventKeyUp, cgFlagMaskLeftCmd)
			s.postAndRelease(escDown)
			s.clock.Sleep(appSwitchCancelKeyDelay)
			s.postAndRelease(escUp)
			s.clock.Sleep(appSwitchCancelKeyDelay)
		} else {
			s.api.release(escUp)
			s.api.release(escDown)
		}
	}
	// Unconditionally release Command regardless of whether Escape succeeded.
	s.releaseCmdLocked()
}

func (s *appSwitcher) releaseCmdLocked() {
	s.active = false
	s.gen++
	if s.inactivityTimer != nil {
		s.inactivityTimer.Stop()
		s.inactivityTimer = nil
	}
	if s.hardTimer != nil {
		s.hardTimer.Stop()
		s.hardTimer = nil
	}
	flags := s.releaseFlags()
	released := false
	// Prefer a freshly created release event so its CGEvent timestamp is strictly
	// newer than any preceding Tab/Arrow/Escape events; macOS WindowServer can
	// reorder or drop a pre-allocated event carrying Begin()'s stale timestamp.
	if s.source != 0 {
		if fresh := s.api.createKey(s.source, keyCodeLeftCmd, false); fresh != 0 {
			s.prepareEvent(fresh, cgEventFlagsChanged, flags)
			s.postAndRelease(fresh)
			released = true
			if s.cmdRelease != 0 {
				s.api.release(s.cmdRelease)
				s.cmdRelease = 0
			}
		}
	}
	if !released && s.cmdRelease != 0 {
		s.prepareEvent(s.cmdRelease, cgEventFlagsChanged, flags)
		s.postAndRelease(s.cmdRelease)
		s.cmdRelease = 0
		released = true
	}
	// Verify HIDSystem no longer reports Command stuck after release (e.g. after
	// Cmd+Esc cancel); if it is still set, emit one fresh follow-up flagsChanged.
	if released {
		s.clock.Sleep(appSwitchReleaseVerifyDelay)
		if s.api.sourceFlagsState(cgEventSourceStateHIDSystem)&cgFlagMaskCommand != 0 {
			retryFlags := s.releaseFlags()
			if retry := s.api.createKey(s.source, keyCodeLeftCmd, false); retry != 0 {
				s.prepareEvent(retry, cgEventFlagsChanged, retryFlags)
				s.postAndRelease(retry)
				s.clock.Sleep(appSwitchReleaseVerifyDelay)
			}
		}
	}
	if s.source != 0 {
		s.api.release(s.source)
		s.source = 0
	}
	s.lastActivity = time.Time{}
	s.inactivityDeadline = time.Time{}
	s.hardDeadline = time.Time{}
}

func (b *bridge) appSwitcher(ctx context.Context) (*appSwitcher, error) {
	backend, err := b.backend(ctx)
	if err != nil {
		return nil, err
	}
	desk, ok := backend.(*macDesktop)
	if !ok {
		return nil, errors.ErrUnsupported
	}
	if desk.appSwitch == nil {
		desk.appSwitch = newMacAppSwitcher(desk.api)
	}
	return desk.appSwitch, nil
}

// Optional interface methods probed by internal/phonemic without changing
// the cross-platform domain.RemoteDesktop interface.

func (b *bridge) AppSwitcherAvailable(ctx context.Context) bool {
	sw, err := b.appSwitcher(ctx)
	if err != nil {
		return false
	}
	return sw.Available()
}

func (b *bridge) SetAppSwitchAutoCancel(ctx context.Context, fn func(reason string)) {
	sw, err := b.appSwitcher(ctx)
	if err != nil {
		return
	}
	sw.SetAutoCancelHandler(fn)
}

func (b *bridge) AppSwitchBegin(ctx context.Context) error {
	sw, err := b.appSwitcher(ctx)
	if err != nil {
		return err
	}
	return sw.Begin()
}

func (b *bridge) AppSwitchStep(ctx context.Context, delta int) error {
	sw, err := b.appSwitcher(ctx)
	if err != nil {
		return err
	}
	return sw.Step(delta)
}

func (b *bridge) AppSwitchKeepalive(ctx context.Context) error {
	sw, err := b.appSwitcher(ctx)
	if err != nil {
		return err
	}
	return sw.Keepalive()
}

func (b *bridge) AppSwitchCommit(ctx context.Context) error {
	sw, err := b.appSwitcher(ctx)
	if err != nil {
		return err
	}
	return sw.Commit()
}

// AppSwitchCancel does not depend on caller ctx cancellation so cleanup always runs.
func (b *bridge) AppSwitchCancel(_ context.Context) error {
	backend, err := b.platform()
	if err != nil {
		return nil
	}
	desk, ok := backend.(*macDesktop)
	if !ok || desk.appSwitch == nil {
		return nil
	}
	return desk.appSwitch.Cancel()
}
