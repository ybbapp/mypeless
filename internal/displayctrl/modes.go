package displayctrl

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"sync"
	"time"
)

// Own the exact original native mode independently of the service lock.
// A blocked commit or a slow inventory must not delay the deadline callback.
type modeTrial struct {
	mu      sync.Mutex
	restore func()
	release func()
}

func (t *modeTrial) expire() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.restore != nil {
		t.restore()
		t.restore = nil
	}
}

func (t *modeTrial) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.restore = nil
	if t.release != nil {
		t.release()
		t.release = nil
	}
}

func (s *Service) SwitchMode(ctx context.Context, id string, modeID int32) (PendingModeSwitch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var p PendingModeSwitch
	d, e := s.target(ctx, id)
	if e != nil {
		return p, e
	}
	if _, dim := s.state.Dim[id]; dim {
		return p, ErrInvalid
	}
	index := slices.IndexFunc(d.Modes, func(m Mode) bool { return m.ID == modeID })
	if index < 0 || d.Mode.Width == 0 {
		return p, ErrInvalid
	}
	trial, e := s.b.prepare(d)
	if e != nil {
		return p, e
	}
	s.trial = trial
	p = PendingModeSwitch{rand.Text(), id, d.Mode, d.Modes[index], time.Now().Round(0).Add(15 * time.Second)}
	s.state.Pending = &p
	if e = s.save(); e != nil {
		s.state.Pending = nil
		trial.close()
		return PendingModeSwitch{}, e
	}
	rollback := func() { trial.expire(); s.RevertModeSwitch(p.OpID) }
	s.timer = time.AfterFunc(time.Until(p.Deadline), rollback)
	s.cancelMode = context.AfterFunc(ctx, rollback)
	if e = ctx.Err(); e == nil && time.Now().Before(p.Deadline) {
		e = s.b.mode(d, p.Target)
	}
	if e == nil {
		e = s.verifyMode(p.Target)
	}
	if e == nil {
		e = ctx.Err()
	}
	if e == nil && !time.Now().Before(p.Deadline) {
		e = ErrModeSwitch
	}
	if e != nil {
		return PendingModeSwitch{}, errors.Join(e, s.revert())
	}
	return p, nil
}

func (s *Service) verifyMode(m Mode) error {
	if e := s.refresh(); e != nil {
		return e
	}
	d, e := s.find(s.state.Pending.DisplayUUID)
	if e != nil || !d.Active || d.Mode != m {
		return ErrVerify
	}
	return nil
}

func (s *Service) finish() error {
	p := s.state.Pending
	s.state.Pending = nil
	if e := s.save(); e != nil {
		s.state.Pending = p
		return e
	}
	s.trial.close()
	s.timer.Stop()
	s.cancelMode()
	s.notify()
	return nil
}

func (s *Service) ConfirmModeSwitch(opID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.b == nil {
		return ErrUnsupported
	}
	p := s.state.Pending
	if p == nil || p.OpID != opID {
		return ErrModeSwitch
	}
	if e := s.verifyMode(p.Target); e != nil {
		return errors.Join(e, s.revert())
	}
	if !time.Now().Before(p.Deadline) || !s.cancelMode() || !s.timer.Stop() {
		return errors.Join(ErrModeSwitch, s.revert())
	}
	if e := s.finish(); e != nil {
		return errors.Join(e, s.revert())
	}
	return nil
}

func (s *Service) RevertModeSwitch(opID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.b == nil {
		return ErrUnsupported
	}
	if s.state.Pending == nil || s.state.Pending.OpID != opID {
		return ErrModeSwitch
	}
	return s.revert()
}

func (s *Service) revert() error {
	p := s.state.Pending
	s.trial.expire()
	if e := s.refresh(); e != nil {
		return e
	}
	d, e := s.find(p.DisplayUUID)
	if e != nil || !d.Active {
		return ErrDisplay
	}
	if d.Mode != p.Original {
		if e = s.b.mode(d, p.Original); e != nil {
			return e
		}
		if e = s.verifyMode(p.Original); e != nil {
			return e
		}
	}
	return s.finish()
}
