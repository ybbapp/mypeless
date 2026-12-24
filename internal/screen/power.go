package screen

import (
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

const defaultWakeAssertInterval = 10 * time.Second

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
// interactions don't spam IOKit.
type wakeRateLimiter struct {
	mu       sync.Mutex
	lastAt   time.Time
	interval time.Duration
	now      func() time.Time
}

func (l *wakeRateLimiter) allow() bool {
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
	if !l.lastAt.IsZero() && now.Sub(l.lastAt) < interval {
		return false
	}
	l.lastAt = now
	return true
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
