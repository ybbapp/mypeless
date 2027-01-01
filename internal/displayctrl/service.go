package displayctrl

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

// Service serializes display mutations and owns session recovery until Close.
type Service struct {
	mu         sync.Mutex
	b          backend
	path       string
	state      journal
	displays   []Display
	watchers   map[chan struct{}]func() bool
	running    bool
	stop       func()
	events     chan struct{}
	guard      map[string]*attempt
	timer      *time.Timer
	cancelMode func() bool
	trial      *modeTrial
}

func NewService() *Service { return &Service{b: platform()} }

func (s *Service) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.b == nil {
		return ErrUnsupported
	}
	if s.running {
		return nil
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	if s.state.Pending != nil || len(s.state.Disabled)+len(s.state.Dim) > 0 {
		if e := s.restore(); e != nil {
			return e
		}
	}
	if e := s.load(); e != nil {
		return e
	}
	s.guard = make(map[string]*attempt)
	events := make(chan struct{}, 1)
	s.events = events
	notify := func() {
		select {
		case events <- struct{}{}:
		default:
		}
	}
	unregister, e := s.b.subscribe(notify)
	if e != nil {
		return e
	}
	if e = s.refresh(); e != nil {
		unregister()
		return e
	}
	done := make(chan struct{})
	s.stop = func() { close(done); unregister() }
	s.running = true
	go s.monitor(ctx, events, done)
	notify()
	return nil
}

func (s *Service) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeLocked()
}

func (s *Service) closeLocked() error {
	if s.b == nil {
		return ErrUnsupported
	}
	if !s.running {
		if s.state.Pending != nil || len(s.state.Disabled)+len(s.state.Dim) > 0 {
			return s.restore()
		}
		return nil
	}
	s.running = false
	s.stop()
	s.resetGuards()
	for c, stop := range s.watchers {
		stop()
		delete(s.watchers, c)
		close(c)
	}
	return s.restore()
}

func (s *Service) Watch(ctx context.Context) <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := make(chan struct{}, 1)
	if s.b == nil {
		close(c)
		return c
	}
	if s.watchers == nil {
		s.watchers = make(map[chan struct{}]func() bool)
	}
	s.watchers[c] = context.AfterFunc(ctx, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := s.watchers[c]; ok {
			delete(s.watchers, c)
			close(c)
		}
	})
	return c
}

func (s *Service) notify() {
	for c := range s.watchers {
		select {
		case c <- struct{}{}:
		default:
		}
	}
}

func (s *Service) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out Snapshot
	if p := s.state.Pending; p != nil {
		v := *p
		out.Pending = &v
	}
	for _, d := range s.displays {
		d.Modes = slices.Clone(d.Modes)
		d.Profiles = slices.Clone(d.Profiles)
		d.Locked = s.state.Rules[d.UUID].Locked
		if a := s.guard[d.UUID]; a != nil {
			d.LockPaused = a.paused
		}
		_, d.Dimmed = s.state.Dim[d.UUID]
		out.Displays = append(out.Displays, d)
	}
	return out
}

func (s *Service) check(ctx context.Context) error {
	if s.b == nil {
		return ErrUnsupported
	}
	if !s.running {
		return ErrClosed
	}
	return ctx.Err()
}

func (s *Service) Refresh(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.check(ctx); e != nil {
		return e
	}
	return s.refresh()
}

func (s *Service) refresh() error {
	return s.inventory(true)
}

func (s *Service) inventory(probeDDC bool) error {
	ds, e := s.b.list(probeDDC)
	if e != nil {
		return e
	}
	previous := s.displays
	s.displays = slices.Clone(ds)
	if !probeDDC {
		// A VCP read requires a bus write. Preserve the last reading on passive polls.
		for i, d := range s.displays {
			if !d.Active || d.Asleep || d.BrightnessSource != "" {
				continue
			}
			for _, old := range previous {
				if old.ID == d.ID && old.UUID == d.UUID && old.BrightnessSource == "DDC/CI" {
					s.displays[i].BrightnessSource = old.BrightnessSource
					s.displays[i].Brightness = old.Brightness
					break
				}
			}
		}
	}
	for id, d := range s.state.Disabled {
		found := false
		for i, x := range s.displays {
			if x.UUID == id {
				s.displays[i].Disabled = !x.Active
				found = true
			}
		}
		if !found {
			d.Active = false
			d.Online = false
			d.Disabled = true
			s.displays = append(s.displays, d)
		}
	}
	s.notify()
	return nil
}

func (s *Service) find(id string) (Display, error) {
	var d Display
	for _, x := range s.displays {
		if x.UUID == id {
			if d.ID != 0 {
				return Display{}, ErrDisplay
			}
			d = x
		}
	}
	if id == "" || d.ID == 0 {
		return Display{}, ErrDisplay
	}
	for _, x := range s.displays {
		if x.ID == d.ID && x.UUID != id {
			return Display{}, ErrDisplay
		}
	}
	return d, nil
}

func (s *Service) target(ctx context.Context, id string) (Display, error) {
	if e := s.check(ctx); e != nil {
		return Display{}, e
	}
	if s.state.Pending != nil {
		return Display{}, ErrModeSwitch
	}
	if e := s.refresh(); e != nil {
		return Display{}, e
	}
	d, e := s.find(id)
	if e != nil || !d.Active {
		return Display{}, ErrDisplay
	}
	return d, nil
}

func (s *Service) backup(id string) bool {
	for _, d := range s.displays {
		if d.UUID != id && d.Physical && d.Active && !d.Mirrored && !d.Asleep && !d.Dimmed {
			if _, err := s.find(d.UUID); err != nil {
				continue
			}
			if _, dim := s.state.Dim[d.UUID]; !dim {
				return true
			}
		}
	}
	return false
}

func (s *Service) SetEnabled(ctx context.Context, id string, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.check(ctx); e != nil {
		return e
	}
	if s.state.Pending != nil {
		return ErrModeSwitch
	}
	if on {
		return s.open(id)
	}
	d, e := s.target(ctx, id)
	if e != nil {
		return e
	}
	if !s.backup(id) {
		return ErrLastActiveDisplay
	}
	d.Modes = nil
	d.Profiles = nil
	s.state.Disabled[id] = d
	if e = s.save(); e != nil {
		delete(s.state.Disabled, id)
		return e
	}
	e = s.b.enable(d, false)
	if e == nil {
		e = s.refresh()
		if e == nil {
			now, err := s.find(id)
			if err == nil && !now.Active && s.backup(id) {
				return nil
			}
			e = ErrVerify
		}
	}
	return errors.Join(e, s.open(id))
}

func (s *Service) open(id string) error {
	if e := s.refresh(); e != nil {
		return e
	}
	d, e := s.find(id)
	if e != nil {
		return e
	}
	if !d.Active {
		if e = s.b.enable(d, true); e != nil {
			return e
		}
		if e = s.refresh(); e != nil {
			return e
		}
		d, e = s.find(id)
		if e != nil || !d.Active {
			return ErrVerify
		}
	}
	delete(s.state.Disabled, id)
	return s.save()
}

func validBrightness(code int32, v float32) bool { return code == 0 && v >= 0 && v <= 1 }

func (s *Service) SetBrightness(ctx context.Context, id string, v float32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, e := s.target(ctx, id)
	if e != nil {
		return e
	}
	if !validBrightness(0, v) {
		return ErrInvalid
	}
	if _, ok := s.state.Dim[id]; ok {
		return ErrInvalid
	}
	if d.BrightnessSource == "" || d.BrightnessSource == "gamma" {
		return ErrUnsupported
	}
	if e = s.b.brightness(d, v); e != nil {
		return e
	}
	return s.refresh()
}

// SetDimToZero saves the hardware level or, if unavailable, temporarily
// scales the original gamma table to a visible 5% floor.
func (s *Service) SetDimToZero(ctx context.Context, id string, dim bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, e := s.target(ctx, id)
	if e != nil {
		return e
	}
	if !dim {
		return s.undim(id)
	}
	if _, ok := s.state.Dim[id]; ok {
		return nil
	}
	if d.BrightnessSource == "" {
		if s.state.Rules[id].Locked {
			return ErrUnsupported
		}
		d.BrightnessSource = "gamma"
		d.Brightness = 1
	}
	d.Modes = nil
	d.Profiles = nil
	s.state.Dim[id] = d
	if e = s.save(); e != nil {
		delete(s.state.Dim, id)
		return e
	}
	if d.BrightnessSource == "gamma" {
		e = s.b.gamma(d, 0.05)
	} else {
		e = s.b.brightness(d, 0)
	}
	if e != nil {
		return errors.Join(e, s.undim(id))
	}
	return s.refresh()
}

func (s *Service) undim(id string) error {
	old, ok := s.state.Dim[id]
	if !ok {
		return nil
	}
	if e := s.refresh(); e != nil {
		return e
	}
	d, e := s.find(id)
	if e != nil || !d.Active {
		return ErrDisplay
	}
	if old.BrightnessSource == "gamma" {
		e = s.b.gamma(d, 1)
	} else if old.BrightnessSource != d.BrightnessSource {
		return ErrUnsupported
	} else if d.Brightness == 0 {
		e = s.b.brightness(d, old.Brightness)
	}
	if e != nil {
		return e
	}
	delete(s.state.Dim, id)
	return errors.Join(s.save(), s.refresh())
}

func (s *Service) RestoreAll(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.check(ctx); e != nil {
		return e
	}
	return s.restore()
}

func (s *Service) restore() error {
	var e error
	for id := range s.state.Disabled {
		e = errors.Join(e, s.open(id))
	}
	if s.state.Pending != nil {
		e = errors.Join(e, s.revert())
	}
	for id := range s.state.Dim {
		e = errors.Join(e, s.undim(id))
	}
	return e
}
