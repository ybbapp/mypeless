package phonemic

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	defaultInputMirrorPollInterval = 180 * time.Millisecond
	defaultInputMirrorIdleInterval = 450 * time.Millisecond
	defaultInputMirrorEchoWindow   = 260 * time.Millisecond
	inputMirrorIdleBackoffPolls    = 5
)

var errInputMirrorStaleRevision = errors.New("input mirror edit based on stale revision")

type inputMirrorStateMessage struct {
	Type string `json:"type"`
	domain.InputMirrorSnapshot
}

// inputMirrorCoordinator manages desktop-to-client focused input mirroring and
// client-to-desktop write-back.
//
// Its mutex (mu) is strictly a leaf lock: it must never acquire Service.mu or
// remoteSession.mu, and must never invoke backend AX I/O, network sendFn, or
// wait on goroutine shutdown while locked.
type inputMirrorCoordinator struct {
	mu               sync.Mutex
	editMu           sync.Mutex
	backend          domain.RemoteInputMirrorController
	stateConfigured  bool
	enabled          bool
	accessibility    bool
	pollInterval     time.Duration
	idlePollInterval time.Duration
	echoWindow       time.Duration
	clockNow         func() time.Time

	gen             uint64
	cancel          context.CancelFunc
	done            chan struct{}
	sessionCtx      context.Context
	sendFn          func(string) error
	revision        uint64
	desktopRevision uint64
	last            domain.InputMirrorSnapshot
	echoUntil       time.Time
}

func (c *inputMirrorCoordinator) now() time.Time {
	if c.clockNow != nil {
		return c.clockNow()
	}
	return time.Now()
}

func (c *inputMirrorCoordinator) activePollDuration() time.Duration {
	if c.pollInterval > 0 {
		return c.pollInterval
	}
	return defaultInputMirrorPollInterval
}

func (c *inputMirrorCoordinator) idlePollDuration() time.Duration {
	if c.idlePollInterval > 0 {
		return c.idlePollInterval
	}
	if c.pollInterval > 0 {
		return c.pollInterval
	}
	return defaultInputMirrorIdleInterval
}

func (c *inputMirrorCoordinator) echoWindowDuration() time.Duration {
	if c.echoWindow > 0 {
		return c.echoWindow
	}
	return defaultInputMirrorEchoWindow
}

func (c *inputMirrorCoordinator) allowedLocked() error {
	if c.stateConfigured {
		if !c.enabled {
			return domain.ErrRemoteDisabled
		}
		if !c.accessibility {
			return domain.ErrPermissionRequired
		}
	}
	if c.backend == nil {
		return errors.ErrUnsupported
	}
	return nil
}

// Available reports whether input mirroring can operate given remote control
// and accessibility state.
func (c *inputMirrorCoordinator) Available(enabled, accessibility bool) bool {
	if !enabled || !accessibility {
		return false
	}
	c.mu.Lock()
	ok := c.backend != nil
	c.mu.Unlock()
	return ok
}

// SetBackend probes desktop for domain.RemoteInputMirrorController and updates
// the active backend. If the new backend does not support input mirroring, any
// active polling loop is stopped.
func (c *inputMirrorCoordinator) SetBackend(desktop domain.RemoteDesktop) {
	ctrl, _ := desktop.(domain.RemoteInputMirrorController)

	c.mu.Lock()
	c.backend = ctrl
	var cancel context.CancelFunc
	var done chan struct{}
	if ctrl == nil {
		c.gen++
		cancel, done = c.detachLoopLocked()
	}
	c.mu.Unlock()

	stopLoopHandles(cancel, done)
}

// SetEnabled updates remote-control and accessibility gates. Disabling either
// stops any active polling loop synchronously.
func (c *inputMirrorCoordinator) SetEnabled(enabled, accessibility bool) {
	c.mu.Lock()
	c.stateConfigured = true
	c.enabled = enabled
	c.accessibility = accessibility
	var cancel context.CancelFunc
	var done chan struct{}
	if !enabled || !accessibility {
		c.gen++
		cancel, done = c.detachLoopLocked()
	}
	c.mu.Unlock()

	stopLoopHandles(cancel, done)
}

func (c *inputMirrorCoordinator) detachLoopLocked() (context.CancelFunc, chan struct{}) {
	cancel := c.cancel
	done := c.done
	c.cancel = nil
	c.done = nil
	c.sessionCtx = nil
	c.sendFn = nil
	return cancel, done
}

func stopLoopHandles(cancel context.CancelFunc, done chan struct{}) {
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// Start begins adaptive polling of the focused desktop input and pushes
// input-mirror-state messages whenever content, selection, or focus activity
// changes. Calling Start stops any previously running polling loop first.
func (c *inputMirrorCoordinator) Start(ctx context.Context, sendFn func(string) error) {
	c.Stop()
	if ctx == nil || sendFn == nil {
		return
	}

	c.mu.Lock()
	if c.allowedLocked() != nil {
		c.mu.Unlock()
		return
	}
	loopCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	c.gen++
	gen := c.gen
	c.cancel = cancel
	c.done = done
	c.sessionCtx = loopCtx
	c.sendFn = sendFn
	c.last = domain.InputMirrorSnapshot{}
	c.echoUntil = time.Time{}
	c.mu.Unlock()

	go c.pollLoop(loopCtx, gen, done)
}

// Stop halts polling and waits until the background polling goroutine exits.
func (c *inputMirrorCoordinator) Stop() {
	c.mu.Lock()
	c.gen++
	cancel, done := c.detachLoopLocked()
	c.mu.Unlock()

	stopLoopHandles(cancel, done)
}

func (c *inputMirrorCoordinator) pollLoop(ctx context.Context, gen uint64, done chan struct{}) {
	defer close(done)

	idlePolls := 0
	// Perform an initial poll immediately so an already-focused field is
	// mirrored without waiting a full interval.
	if changed, active := c.pollOnce(ctx, gen); changed || active {
		idlePolls = 0
	} else {
		idlePolls++
	}

	timer := time.NewTimer(c.nextPollInterval(idlePolls))
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}

		if changed, active := c.pollOnce(ctx, gen); changed || active {
			idlePolls = 0
		} else {
			idlePolls++
		}

		timer.Reset(c.nextPollInterval(idlePolls))
	}
}

func (c *inputMirrorCoordinator) nextPollInterval(idlePolls int) time.Duration {
	if idlePolls >= inputMirrorIdleBackoffPolls {
		return c.idlePollDuration()
	}
	return c.activePollDuration()
}

func (c *inputMirrorCoordinator) pollOnce(ctx context.Context, gen uint64) (changed, active bool) {
	c.mu.Lock()
	if c.gen != gen || c.allowedLocked() != nil {
		c.mu.Unlock()
		return false, false
	}
	backend := c.backend
	c.mu.Unlock()

	snap, err := backend.ReadFocusedInput(ctx)
	if err != nil {
		if errors.Is(err, domain.ErrPermissionRequired) {
			return c.publishPollSnapshot(gen, domain.InputMirrorSnapshot{Active: false})
		}
		return false, false
	}
	return c.publishPollSnapshot(gen, snap)
}

func (c *inputMirrorCoordinator) publishPollSnapshot(gen uint64, snap domain.InputMirrorSnapshot) (changed, active bool) {
	var sendFn func(string) error
	var toSend domain.InputMirrorSnapshot
	shouldSend := false

	c.mu.Lock()
	if c.gen != gen || c.sendFn == nil {
		c.mu.Unlock()
		return false, false
	}

	now := c.now()
	inEchoWindow := !c.echoUntil.IsZero() && now.Before(c.echoUntil)
	if inEchoWindow && snap.Active && !snap.Secure && c.last.Active && snap.BundleID == c.last.BundleID {
		// Suppress self-echo jitter while the target app commits our recent write.
		c.mu.Unlock()
		return false, true
	}

	if !inputMirrorSnapshotEqual(c.last, snap) {
		c.revision++
		c.desktopRevision = c.revision
		snap.Revision = c.revision
		c.last = snap
		sendFn = c.sendFn
		toSend = snap
		shouldSend = true
		changed = true
	}
	active = c.last.Active
	c.mu.Unlock()

	if shouldSend {
		_ = sendInputMirrorState(sendFn, toSend)
	}
	return changed, active
}

// ForceSync responds to an explicit client input-mirror-request by reading the
// current focused input and immediately pushing the authoritative state.
func (c *inputMirrorCoordinator) ForceSync() error {
	c.mu.Lock()
	if err := c.allowedLocked(); err != nil {
		c.mu.Unlock()
		return err
	}
	backend := c.backend
	sendFn := c.sendFn
	ctx := c.sessionCtx
	gen := c.gen
	c.mu.Unlock()

	if sendFn == nil {
		return domain.ErrNotFound
	}
	if ctx == nil {
		ctx = context.Background()
	}

	snap, err := backend.ReadFocusedInput(ctx)
	if err != nil {
		return err
	}

	c.mu.Lock()
	if c.gen != gen || c.sendFn == nil {
		c.mu.Unlock()
		return nil
	}
	if !inputMirrorSnapshotEqual(c.last, snap) {
		c.revision++
		c.desktopRevision = c.revision
	}
	snap.Revision = c.revision
	c.last = snap
	c.echoUntil = time.Time{}
	sendFn = c.sendFn
	c.mu.Unlock()

	return sendInputMirrorState(sendFn, snap)
}

// ApplyEdit validates and writes a client input-mirror-edit to the focused
// desktop input, records the self-echo suppression window, and immediately
// pushes the authoritative post-write state.
func (c *inputMirrorCoordinator) ApplyEdit(ctx context.Context, edit domain.InputMirrorEdit) (domain.InputMirrorSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return domain.InputMirrorSnapshot{}, err
	}
	if !utf8.ValidString(edit.Text) || strings.ContainsRune(edit.Text, 0) {
		return domain.InputMirrorSnapshot{}, domain.ErrInvalidConfig
	}
	runeCount := utf8.RuneCountInString(edit.Text)
	if runeCount > domain.MaxInputMirrorRunes {
		return domain.InputMirrorSnapshot{}, domain.ErrInvalidConfig
	}
	edit.SelStart = max(0, min(edit.SelStart, runeCount))
	edit.SelEnd = max(edit.SelStart, min(edit.SelEnd, runeCount))

	c.editMu.Lock()
	defer c.editMu.Unlock()

	c.mu.Lock()
	if err := c.allowedLocked(); err != nil {
		c.mu.Unlock()
		return domain.InputMirrorSnapshot{}, err
	}
	if edit.BaseRevision > 0 && edit.BaseRevision < c.desktopRevision {
		staleSnap := c.last
		sendFn := c.sendFn
		c.mu.Unlock()
		if sendFn != nil {
			_ = sendInputMirrorState(sendFn, staleSnap)
		}
		return staleSnap, errInputMirrorStaleRevision
	}
	backend := c.backend
	gen := c.gen
	c.mu.Unlock()

	snap, err := backend.WriteFocusedInput(ctx, edit)
	if err != nil {
		if errors.Is(err, domain.ErrInputMirrorReadOnly) {
			// Target app rejected or failed to reflect AXValue write; immediately drop mirror
			// so the client exits mirror editing cleanly instead of looping broken writes.
			var sendFn func(string) error
			inactive := domain.InputMirrorSnapshot{
				Active:   false,
				Editable: false,
				AppName:  snap.AppName,
				BundleID: snap.BundleID,
				Role:     snap.Role,
			}
			c.mu.Lock()
			c.revision++
			inactive.Revision = c.revision
			c.last = inactive
			c.echoUntil = time.Time{}
			if c.gen == gen {
				sendFn = c.sendFn
			}
			c.mu.Unlock()
			if sendFn != nil {
				_ = sendInputMirrorState(sendFn, inactive)
			}
		}
		return domain.InputMirrorSnapshot{}, err
	}

	var sendFn func(string) error
	c.mu.Lock()
	c.revision++
	snap.Revision = c.revision
	c.last = snap
	c.echoUntil = c.now().Add(c.echoWindowDuration())
	if c.gen == gen {
		sendFn = c.sendFn
	}
	c.mu.Unlock()

	if sendFn != nil {
		_ = sendInputMirrorState(sendFn, snap)
	}
	return snap, nil
}

func inputMirrorSnapshotEqual(a, b domain.InputMirrorSnapshot) bool {
	if a.ScreenLocked != b.ScreenLocked {
		return false
	}
	if !a.Active && !b.Active {
		return true
	}
	return a.Active == b.Active &&
		a.Editable == b.Editable &&
		a.Secure == b.Secure &&
		a.Text == b.Text &&
		a.SelStart == b.SelStart &&
		a.SelEnd == b.SelEnd &&
		a.AppName == b.AppName &&
		a.BundleID == b.BundleID &&
		a.Role == b.Role &&
		a.Truncated == b.Truncated
}

func sendInputMirrorState(sendFn func(string) error, snap domain.InputMirrorSnapshot) error {
	if sendFn == nil {
		return nil
	}
	data, err := json.Marshal(inputMirrorStateMessage{
		Type:                "input-mirror-state",
		InputMirrorSnapshot: snap,
	})
	if err != nil {
		return err
	}
	return sendFn(string(data))
}
