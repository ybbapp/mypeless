// Package hotkey manages macOS global shortcuts and their press/release state.
package hotkey

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

type eventTap interface {
	check() error
	stop()
}

type openTap func(context.Context, func(keyEvent) bool, func()) (eventTap, error)

type manager struct {
	mu                 sync.Mutex
	open               openTap
	session            *session
	polishSkipEnabled  bool
	quickCommitEnabled bool
}

type session struct {
	tap    eventTap
	mu     sync.Mutex
	state  matcher
	queue  []domain.HotkeyEvent
	notify chan struct{}
	stop   chan struct{}
	done   chan struct{}
	events chan domain.HotkeyEvent
}

// NewManager creates a global hotkey manager. Start registers the event tap.
func NewManager() domain.HotkeyManager {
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
	s := &session{
		state: newMatcher(bindings), notify: make(chan struct{}, 1),
		stop: make(chan struct{}), done: make(chan struct{}), events: make(chan domain.HotkeyEvent),
	}
	s.state.polishSkipEnabled = m.polishSkipEnabled
	s.state.quickCommitEnabled = m.quickCommitEnabled
	s.tap, err = m.open(ctx, s.handle, s.reset)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		s.tap.stop()
		return err
	}
	m.session = s
	m.polishSkipEnabled = false
	m.quickCommitEnabled = false
	go s.deliver()
	return nil
}

func (m *manager) Stop(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.session; s != nil {
		s.tap.stop()
		close(s.stop)
		<-s.done
		m.session = nil
	}
	return ctx.Err()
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
	if s.state.active != nil && !slices.Contains(bindings, *s.state.active) {
		s.enqueue(s.state.cancel(time.Now()))
	}
	if s.state.tap != nil && !slices.Contains(bindings, s.state.tap.binding) {
		s.state.tap = nil
	}
	s.state.bindings = bindings
	return nil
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
	event, swallow := s.state.match(input)
	s.enqueue(event)
	return swallow
}

func (s *session) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.enqueue(s.state.cancel(time.Now()))
	state := newMatcher(s.state.bindings)
	state.polishSkipEnabled = s.state.polishSkipEnabled
	state.quickCommitEnabled = s.state.quickCommitEnabled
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

// SetQuickCommitEnabled arms or disarms the double-tap plain Space shortcut
// that commits the current live transcript immediately during recording.
func (m *manager) SetQuickCommitEnabled(enabled bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.session; s != nil {
		s.mu.Lock()
		s.state.quickCommitEnabled = enabled
		if !enabled {
			s.state.resetQuickCommit()
		}
		s.mu.Unlock()
	} else {
		m.quickCommitEnabled = enabled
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
		s.state.doubleTapStarting = false
		s.state.swallowFn = false
		s.state.resetQuickCommit()
		s.mu.Unlock()
	}
}
