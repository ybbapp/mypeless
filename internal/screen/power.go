package screen

import (
	"context"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	defaultWakeAssertInterval     = 10 * time.Second
	defaultDisplayWakeWaitBudget  = 1000 * time.Millisecond
	defaultDisplayWakePoll        = 80 * time.Millisecond
	defaultStaticKeepaliveInterval = 2 * time.Second
)

// reconcileDisplaysAfterWake reconciles the tracked session-disabled displays
// against the currently online physical displays after macOS wakes from sleep.
//
// Any display that macOS brought back online on its own is returned in pruned.
// When no remote session is active, all remaining disabled displays are
// returned in toRestore so they are never left stranded in a soft-disconnected
// state.
func reconcileDisplaysAfterWake(online []displayInfo, disabled map[uint32]domain.ScreenDisplay, hasActiveSession bool) (toRestore map[uint32]bool, pruned []uint32) {
	if len(disabled) == 0 {
		return nil, nil
	}
	onlineSet := make(map[uint32]bool, len(online))
	for _, d := range online {
		onlineSet[d.ID] = true
	}
	for id := range disabled {
		if onlineSet[id] {
			pruned = append(pruned, id)
			continue
		}
		if !hasActiveSession {
			if toRestore == nil {
				toRestore = make(map[uint32]bool)
			}
			toRestore[id] = true
		}
	}
	return toRestore, pruned
}

// resolveFallbackDisplayID picks a surviving online display if currentID is no
// longer present after wake or hot-unplug.
func resolveFallbackDisplayID(currentID uint32, mainID uint32, online []displayInfo) (uint32, bool) {
	if len(online) == 0 {
		return 0, false
	}
	for _, d := range online {
		if d.ID == currentID {
			return currentID, false
		}
	}
	for _, d := range online {
		if d.ID == mainID {
			return mainID, true
		}
	}
	return online[0].ID, true
}

// wakeRateLimiter coalesces bursts of display-wake assertions so rapid remote
// interactions don't spam IOKit, while letting genuinely sleeping displays
// bypass the long cooldown so wake happens immediately.
type wakeRateLimiter struct {
	mu       sync.Mutex
	lastAt   time.Time
	interval time.Duration
	now      func() time.Time
}

func (l *wakeRateLimiter) allow() bool {
	return l.allowWithAsleep(false)
}

func (l *wakeRateLimiter) allowWithAsleep(displayAsleep bool) bool {
	nowFn := l.now
	if nowFn == nil {
		nowFn = time.Now
	}
	interval := l.interval
	if interval <= 0 {
		interval = defaultWakeAssertInterval
	}
	now := nowFn()
	l.mu.Lock()
	defer l.mu.Unlock()
	if !displayAsleep && !l.lastAt.IsZero() && now.Sub(l.lastAt) < interval {
		return false
	}
	l.lastAt = now
	return true
}

// displaySleepAssertion reference-counts a single persistent OS assertion
// (PreventUserIdleDisplaySleep) so overlapping acquire/release callers never
// leak or double-release the underlying IOKit assertion ID.
type displaySleepAssertion struct {
	mu      sync.Mutex
	refs    int
	id      uint32
	create  func(reason string) (uint32, error)
	release func(id uint32) error
}

func (a *displaySleepAssertion) Acquire(reason string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.refs > 0 {
		a.refs++
		return nil
	}
	if a.create == nil {
		a.refs = 1
		return nil
	}
	id, err := a.create(reason)
	if err != nil {
		return err
	}
	a.id = id
	a.refs = 1
	return nil
}

func (a *displaySleepAssertion) Release() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.refs <= 0 {
		return nil
	}
	a.refs--
	if a.refs > 0 {
		return nil
	}
	id := a.id
	a.id = 0
	if a.release == nil || id == 0 {
		return nil
	}
	return a.release(id)
}

func (a *displaySleepAssertion) active() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.refs > 0
}

// waitForDisplay returns immediately (0ms overhead) when the display is awake
// and fetch succeeds on the first try. When the display is asleep or the first
// fetch fails, it wakes synchronously and polls up to budget before returning
// the last error.
func waitForDisplay[T any](
	ctx context.Context,
	budget, poll time.Duration,
	isAsleep func() bool,
	wake func() error,
	fetch func(context.Context) (T, error),
	isZero func(T) bool,
) (T, error) {
	var zero T
	if isZero == nil {
		isZero = func(T) bool { return false }
	}
	asleep := isAsleep != nil && isAsleep()
	if asleep && wake != nil {
		_ = wake()
	}
	val, err := fetch(ctx)
	if err == nil && !isZero(val) {
		return val, nil
	}
	if budget <= 0 || ctx.Err() != nil {
		return zero, err
	}
	if !asleep && wake != nil {
		_ = wake()
	}
	if poll <= 0 {
		poll = defaultDisplayWakePoll
	}
	deadline := time.Now().Add(budget)
	lastErr := err
	for time.Now().Before(deadline) {
		wait := min(poll, time.Until(deadline))
		if wait <= 0 {
			break
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return zero, ctx.Err()
		case <-timer.C:
		}
		val, err = fetch(ctx)
		if err == nil && !isZero(val) {
			return val, nil
		}
		lastErr = err
	}
	return zero, lastErr
}

// shouldSendStaticKeepalive reports whether a static, healthy capture stream
// should re-submit its last encoded frame to keep the remote viewer alive
// without tearing down an idle lock-screen session.
func shouldSendStaticKeepalive(lastEncoded, now time.Time, interval time.Duration) bool {
	if lastEncoded.IsZero() {
		return false
	}
	if interval <= 0 {
		interval = defaultStaticKeepaliveInterval
	}
	return now.Sub(lastEncoded) >= interval
}

// wakeRecoveryDeps allows deterministic headless unit tests for system wake
// recovery without touching real hardware, sleep state, or display topology.
type wakeRecoveryDeps struct {
	listOnline         func() []displayInfo
	mainDisplayID      func() uint32
	applyEnabled       func(changes map[uint32]bool) error
	switchDisplay      func(targetID uint32)
	refreshAndKeyframe func()
	onWakeRestoreError func(error)
}

type wakeState struct {
	mu       sync.Mutex
	disabled map[uint32]domain.ScreenDisplay
	current  uint32 // 0 when no active capture session
}

// handleSystemWake runs the pure reconciliation sequence used by the Darwin
// NSWorkspace.didWakeNotification callback.
func (s *wakeState) handleSystemWake(hasActiveSession bool, deps wakeRecoveryDeps) error {
	var online []displayInfo
	if deps.listOnline != nil {
		online = deps.listOnline()
	}

	s.mu.Lock()
	toRestore, pruned := reconcileDisplaysAfterWake(online, s.disabled, hasActiveSession)
	for _, id := range pruned {
		delete(s.disabled, id)
	}
	currentID := s.current
	s.mu.Unlock()

	var restoreErr error
	if len(toRestore) > 0 && deps.applyEnabled != nil {
		if err := deps.applyEnabled(toRestore); err != nil {
			restoreErr = err
			if deps.onWakeRestoreError != nil {
				deps.onWakeRestoreError(err)
			}
		} else {
			s.mu.Lock()
			for id := range toRestore {
				delete(s.disabled, id)
			}
			s.mu.Unlock()
			if deps.listOnline != nil {
				online = deps.listOnline()
			}
		}
	}

	if hasActiveSession && currentID != 0 {
		var mainID uint32
		if deps.mainDisplayID != nil {
			mainID = deps.mainDisplayID()
		}
		if nextID, changed := resolveFallbackDisplayID(currentID, mainID, online); changed && nextID != 0 {
			if deps.switchDisplay != nil {
				deps.switchDisplay(nextID)
			}
		} else if deps.refreshAndKeyframe != nil {
			deps.refreshAndKeyframe()
		}
	}
	return restoreErr
}
