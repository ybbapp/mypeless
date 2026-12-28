// Package hotkey manages macOS global shortcuts and their press/release state.
package hotkey

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/ybbapp/mypeless/internal/domain"
)

type eventTap interface {
	check() error
	stop()
}

type openTap func(context.Context, func(keyEvent) bool, func()) (eventTap, error)

type manager struct {
	failure                 domain.ListenerFailure
	failedOptions           domain.ListenerOptions
	mu                      sync.Mutex
	open                    openTap
	session                 *session
	polishSkipEnabled       bool
	externalRecordingActive bool
}

type session struct {
	verifying, verified, ready bool
	tap                        eventTap
	mu                         sync.Mutex
	state                      matcher
	queue                      []domain.HotkeyEvent
	notify                     chan struct{}
	stop                       chan struct{}
	done                       chan struct{}
	events                     chan domain.HotkeyEvent
}

// NewManager creates a global hotkey manager. Start registers the event tap.
func NewManager() domain.HotkeyListener {
	return &manager{open: openEventTap}
}

func (m *manager) Start(ctx context.Context, config domain.HotkeyConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.session != nil {
		return domain.ErrBusy
	}
	bindings, err := compile(config)
	if err != nil {
		return err
	}
	err = m.startLocked(ctx, bindings, false)
	if err != nil {
		m.failure = failureOf(err)
	}
	return err
}

func failureOf(err error) domain.ListenerFailure {
	var failure domain.ListenerFailure
	switch {
	case errors.As(err, &failure):
		return failure
	case errors.Is(err, context.Canceled):
		return domain.TapCancelled
	case errors.Is(err, context.DeadlineExceeded):
		return domain.TapTimeout
	default:
		return domain.TapTechnical
	}
}

func (m *manager) Health() domain.ListenerHealth {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.session
	if s == nil {
		return domain.ListenerHealth{Failure: m.failure}
	}
	if err := s.tap.check(); err != nil {
		return domain.ListenerHealth{Failure: failureOf(err)}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return domain.ListenerHealth{Active: true, Verifying: s.verifying, Verified: s.verified}
}

// Ensure reuses a working tap. Only a user retry or changed permissions
// may reattempt a failed registration.
func (m *manager) Ensure(ctx context.Context, config domain.HotkeyConfig, opts domain.ListenerOptions) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	bindings, err := compile(config)
	if err != nil {
		return err
	}
	if s := m.session; s != nil {
		if s.tap.check() == nil {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.updateBindings(bindings)
			if opts.Retry || opts.Verify {
				polishSkip := s.state.polishSkipEnabled
				externalActive := s.state.externalRecordingActive || s.state.active != nil
				s.state = newMatcher(bindings)
				s.state.polishSkipEnabled = polishSkip
				s.state.externalRecordingActive = externalActive
				s.verifying = opts.Verify
				s.verified = false
			}
			return nil
		}
		s.mu.Lock()
		if !opts.Retry {
			opts.Verify = opts.Verify || s.verifying
		}
		s.mu.Unlock()
		m.stopLocked()
		s.mu.Lock()
		m.polishSkipEnabled = s.state.polishSkipEnabled
		m.externalRecordingActive = s.state.externalRecordingActive || s.state.active != nil
		s.mu.Unlock()
	}
	if opts.Accessibility != domain.PermissionGranted && opts.InputMonitoring != domain.PermissionGranted {
		return domain.ErrPermissionRequired
	}
	if !opts.Retry && m.failure != "" && m.failure != domain.TapCancelled && opts.Accessibility == m.failedOptions.Accessibility && opts.InputMonitoring == m.failedOptions.InputMonitoring {
		return m.failure
	}
	err = m.startLocked(ctx, bindings, opts.Verify)
	if err != nil {
		m.failure = failureOf(err)
		m.failedOptions = opts
	}
	return err
}

func (m *manager) startLocked(ctx context.Context, bindings []binding, verify bool) error {
	var err error
	s := &session{
		state: newMatcher(bindings), notify: make(chan struct{}, 1),
		stop: make(chan struct{}), done: make(chan struct{}), events: make(chan domain.HotkeyEvent),
	}
	s.state.polishSkipEnabled = m.polishSkipEnabled
	s.state.externalRecordingActive = m.externalRecordingActive
	s.tap, err = m.open(ctx, s.handle, s.reset)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		s.tap.stop()
		return err
	}
	s.mu.Lock()
	s.ready = true
	s.verifying = verify
	s.mu.Unlock()
	m.failure = ""
	m.session = s
	m.polishSkipEnabled = false
	m.externalRecordingActive = false
	go s.deliver()
	return nil
}

func (m *manager) Stop(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopLocked()
	m.failure = ""
	return ctx.Err()
}

func (m *manager) stopLocked() {
	if s := m.session; s != nil {
		s.tap.stop()
		close(s.stop)
		<-s.done
		m.session = nil
	}
}

func (m *manager) UpdateConfig(ctx context.Context, config domain.HotkeyConfig) error {
	bindings, err := compile(config)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	s := m.session
	if s == nil {
		// Settings can be saved before macOS grants permission to start the tap.
		// The next Start receives the persisted bindings from the controller.
		return nil
	}
	// The tap listens for every keyboard transition, so updates can verify
	// it is still working and exchange the matcher configuration in place.
	if err := s.tap.check(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	s.updateBindings(bindings)
	return nil
}

func (s *session) updateBindings(bindings []binding) {
	if !slices.Equal(s.state.bindings, bindings) {
		s.verified = false
	}
	if s.state.active != nil && !slices.Contains(bindings, *s.state.active) {
		// Hand off active recording tracking instead of emitting a cancel event
		// so the user can still finish with the new primary shortcut or Capsule UI.
		s.state.active = nil
		s.state.doubleTapStarting = false
		s.state.externalRecordingActive = true
	}
	if s.state.tap != nil && !slices.Contains(bindings, s.state.tap.binding) {
		s.state.tap = nil
	}
	if s.state.stopBinding != nil && !slices.Contains(bindings, *s.state.stopBinding) {
		s.state.stopTap = false
		s.state.stopBinding = nil
	}
	s.state.bindings = bindings

}

func (m *manager) Events() <-chan domain.HotkeyEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.session == nil {
		return nil
	}
	return m.session.events
}

func (s *session) handle(input keyEvent) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ready {
		return false
	}
	event, swallow := s.state.match(input)
	if s.verifying {
		if event.Type == domain.HotkeyPress {
			polishSkip := s.state.polishSkipEnabled
			externalActive := s.state.externalRecordingActive
			s.state = newMatcher(s.state.bindings)
			s.state.polishSkipEnabled = polishSkip
			s.state.externalRecordingActive = externalActive
			s.verifying = false
			s.verified = true
			return true
		}
		return false
	}
	s.enqueue(event)
	return swallow
}

func (s *session) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Never emit HotkeyCancel on CGEventTap timeout/reset; preserve active
	// recording state so a system dialog or brief stall cannot silently kill speech.
	externalActive := s.state.externalRecordingActive || s.state.active != nil
	polishSkip := s.state.polishSkipEnabled
	state := newMatcher(s.state.bindings)
	state.polishSkipEnabled = polishSkip
	state.externalRecordingActive = externalActive
	s.state = state
}

func (s *session) enqueue(event domain.HotkeyEvent) {
	if event.Type == "" {
		return
	}
	s.queue = append(s.queue, event)
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

func (s *session) deliver() {
	defer close(s.done)
	defer close(s.events)
	for {
		s.mu.Lock()
		var event domain.HotkeyEvent
		if len(s.queue) != 0 {
			event = s.queue[0]
			s.queue[0] = domain.HotkeyEvent{}
			s.queue = s.queue[1:]
			if len(s.queue) == 0 {
				s.queue = nil
			}
		}
		s.mu.Unlock()

		if event.Type == "" {
			select {
			case <-s.stop:
				return
			case <-s.notify:
			}
		} else {
			select {
			case <-s.stop:
				return
			case s.events <- event:
			}
		}
	}
}

// SetPolishSkipEnabled arms or disarms the one-shot plain Space shortcut.
func (m *manager) SetPolishSkipEnabled(enabled bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.session; s != nil {
		s.mu.Lock()
		s.state.polishSkipEnabled = enabled
		s.mu.Unlock()
	} else {
		m.polishSkipEnabled = enabled
	}
}

// SetExternalRecordingActive enables single-tap stopping via the primary
// dictation hotkey for recordings started outside the keyboard (phone remote or
// in-app button). It never intercepts Esc or Space.
func (m *manager) SetExternalRecordingActive(enabled bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.session; s != nil {
		s.mu.Lock()
		s.state.externalRecordingActive = enabled
		if enabled && s.state.active == nil {
			s.state.tap = nil
		}
		if !enabled && s.state.active == nil {
			s.state.stopTap = false
			s.state.stopBinding = nil
		}
		s.mu.Unlock()
	} else {
		m.externalRecordingActive = enabled
	}
}

// ResetActive clears any latched hotkey recording state (such as double-tap
// or toggle) without emitting a cancel event. Call when recording ends outside
// of a keyboard event (e.g. silence auto-stop, UI button, or audio start error).
func (m *manager) ResetActive() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.session; s != nil {
		s.mu.Lock()
		s.state.active = nil
		s.state.tap = nil
		s.state.stopTap = false
		s.state.stopBinding = nil
		s.state.doubleTapStarting = false
		s.state.swallowFn = false
		s.mu.Unlock()
	}
}
