package displayctrl

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"time"
)

func canonical(raw string) (string, string, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "file" || u.Host != "" || !filepath.IsAbs(u.Path) {
		return "", "", ErrInvalid
	}
	path, e := filepath.EvalSymlinks(u.Path)
	if e != nil {
		return "", "", e
	}
	data, e := os.ReadFile(path)
	if e != nil {
		return "", "", e
	}
	return (&url.URL{Scheme: "file", Path: path}).String(), fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

type attempt struct {
	count     int
	paused    bool
	retry     *time.Timer
	lastWrite time.Time
}

func (s *Service) reset(id string) {
	if a := s.guard[id]; a != nil && a.retry != nil {
		a.retry.Stop()
	}
	delete(s.guard, id)
}

func (s *Service) resetGuards() {
	for id := range s.guard {
		s.reset(id)
	}
}

func (s *Service) monitor(ctx context.Context, events, done <-chan struct{}) {
	poll := time.NewTicker(30 * time.Second)
	defer poll.Stop()
	var debounce *time.Timer
	var ready <-chan time.Time
	for {
		select {
		case <-done:
			return
		case <-ctx.Done():
			s.mu.Lock()
			if s.events == events {
				s.closeLocked()
			}
			s.mu.Unlock()
			return
		case <-events:
			if debounce == nil {
				debounce = time.NewTimer(500 * time.Millisecond)
				ready = debounce.C
			} else {
				debounce.Reset(500 * time.Millisecond)
			}
			continue
		case <-ready:
		case <-poll.C:
		}
		s.mu.Lock()
		if s.running && s.events == events && s.inventory(false) == nil {
			if p := s.state.Pending; p != nil {
				d, e := s.find(p.DisplayUUID)
				if e != nil || !d.Active || !time.Now().Before(p.Deadline) {
					s.revert()
				}
			} else {
				if len(s.state.Disabled) > 0 && !s.backup("") {
					s.restore()
				}
				for id, r := range s.state.Rules {
					if r.Locked {
						s.enforce(id)
					}
				}
			}
		}
		s.mu.Unlock()
	}
}

func (s *Service) SetProfileLocked(ctx context.Context, id string, locked bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.check(ctx); e != nil {
		return e
	}
	r := s.state.Rules[id]
	if locked {
		d, e := s.target(ctx, id)
		if e != nil {
			return e
		}
		if old, ok := s.state.Dim[id]; ok && old.BrightnessSource == "gamma" {
			if e = s.undim(id); e != nil {
				return e
			}
		}
		u, h, e := canonical(d.ProfileURL)
		if e != nil || d.Slot == "" {
			return ErrInvalid
		}
		r = rule{id, d.Slot, u, h, true}
	} else if r.UUID == "" {
		return nil
	} else {
		r.Locked = false
	}
	return s.update(r)
}

func (s *Service) update(r rule) error {
	old, ok := s.state.Rules[r.UUID]
	s.state.Rules[r.UUID] = r
	if e := s.save(); e != nil {
		if ok {
			s.state.Rules[r.UUID] = old
		} else {
			delete(s.state.Rules, r.UUID)
		}
		return e
	}
	s.reset(r.UUID)
	s.notify()
	return nil
}

func (s *Service) SetProfile(ctx context.Context, id, raw string) error {
	if s.b == nil {
		return ErrUnsupported
	}
	if raw == "" {
		return ErrInvalid
	}
	return s.selectProfile(ctx, id, raw)
}

func (s *Service) RestoreFactoryProfile(ctx context.Context, id string) error {
	return s.selectProfile(ctx, id, "")
}

func (s *Service) selectProfile(ctx context.Context, id, raw string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, e := s.target(ctx, id)
	if e != nil {
		return e
	}
	want := raw
	if raw == "" {
		want = d.FactoryURL
	}
	u, h, e := canonical(want)
	if e != nil || d.Slot == "" || !slices.Contains(d.Profiles, u) {
		return ErrInvalid
	}
	if raw != "" {
		raw = u
	}
	if e = s.applyProfile(d, raw, u); e != nil {
		return e
	}
	return s.update(rule{id, d.Slot, u, h, s.state.Rules[id].Locked})
}

func (s *Service) applyProfile(d Display, raw, want string) error {
	if old, ok := s.state.Dim[d.UUID]; ok && old.BrightnessSource == "gamma" {
		if e := s.undim(d.UUID); e != nil {
			return e
		}
	}
	if e := s.b.profile(d, raw); e != nil {
		return e
	}
	if e := s.refresh(); e != nil {
		return e
	}
	now, e := s.find(d.UUID)
	if e != nil || now.Slot != d.Slot || now.ProfileURL != want {
		return ErrVerify
	}
	return nil
}

func (s *Service) enforce(id string) {
	r := s.state.Rules[id]
	a := s.guard[id]
	if a == nil {
		a = &attempt{}
		s.guard[id] = a
	}
	if a.paused || a.retry != nil {
		return
	}
	d, e := s.find(id)
	if e != nil || !d.Active {
		return
	}
	u, h, e := canonical(r.URL)
	if e != nil || u != r.URL || h != r.Digest || r.UUID != id || r.Slot != d.Slot {
		a.paused = true
		s.notify()
		return
	}
	if time.Since(a.lastWrite) >= 30*time.Second {
		a.count = 0
	}
	if d.ProfileURL == r.URL {
		return
	}
	delays := []time.Duration{time.Second, 3 * time.Second, 10 * time.Second}
	if a.count > len(delays) {
		a.paused = true
		s.notify()
		return
	}
	a.lastWrite = time.Now()
	a.count++
	e = s.applyProfile(d, r.URL, r.URL)
	if a.count > len(delays) {
		a.paused = e != nil
		s.notify()
		return
	}
	// A queued callback belongs only to this lock generation. Coalesce self notifications.
	a.retry = time.AfterFunc(delays[a.count-1], func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.running || s.guard[id] != a {
			return
		}
		a.retry = nil
		if s.state.Pending == nil && s.inventory(false) == nil {
			s.enforce(id)
		}
	})
}
