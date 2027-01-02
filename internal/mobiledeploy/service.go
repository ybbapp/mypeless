package mobiledeploy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/updater"
)

type service struct {
	mu              sync.Mutex
	opts            Options
	state           Snapshot
	watch           map[chan struct{}]bool
	wake            chan struct{}
	ctx             context.Context
	stop, cancel    context.CancelFunc
	release         func()
	wg              sync.WaitGroup
	started, failed bool
	once            sync.Once
	helper          *helperManager
	headless        *headlessBackend
	loginCancel     context.CancelFunc
	factor          chan TwoFactorSubmission
	anisetteOwner   string
}

func New(options ...Options) (Service, error) {
	var o Options
	if len(options) > 0 {
		o = options[0]
	}
	if len(options) > 1 {
		return nil, ErrInvalid
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Path == "" {
		base, e := os.UserConfigDir()
		if e != nil {
			return nil, e
		}
		o.Path = filepath.Join(base, "Mypeless", "mobile-deploy.json")
	}
	if !filepath.IsAbs(o.Path) {
		return nil, ErrStore
	}
	dir := filepath.Dir(o.Path)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return nil, e
	}
	info, e := os.Lstat(dir)
	if e != nil || !info.IsDir() || os.Chmod(dir, 0700) != nil {
		return nil, ErrStore
	}
	if f, e := os.Lstat(o.Path); e == nil && (!f.Mode().IsRegular() || !privateMode(f)) {
		return nil, ErrStore
	}
	if o.Source == nil {
		o.Source = &githubSource{dir: filepath.Join(dir, "mobile-cache")}
	}
	s := &service{opts: o, watch: map[chan struct{}]bool{}, release: func() {}, wake: make(chan struct{}, 1)}
	if target := helperTarget(runtime.GOOS, runtime.GOARCH); target != "" || o.HelperSource != nil {
		pub, err := updater.ParsePublicKey(updater.DefaultPublicKey)
		if err != nil {
			return nil, err
		}
		source := o.HelperSource
		if source == nil {
			source = githubHelperSource{}
		}
		s.helper = &helperManager{dir: filepath.Join(dir, "ios-helper"), target: target, public: pub, source: source}
		s.headless = &headlessBackend{s: s, roots: appleProfileRoots}
	}
	if o.Backend == nil {
		s.opts.Backend, s.release, e = platform(o.Path, s.headless)
		if e != nil {
			return nil, e
		}
	}
	state, e := readState(o.Path)
	if e != nil {
		s.release()
		return nil, e
	}
	s.state = state
	if s.helper != nil && o.Secrets != nil {
		s.state.Headless.Helper = HelperStatus{State: "not_installed"}
		if path, pointer := s.helper.cached(); path != "" {
			s.state.Headless.Helper = HelperStatus{State: "ready", Version: pointer.Version, Progress: 100}
		}
	}
	s.ctx, s.stop = context.WithCancel(context.Background())
	return s, nil
}

func (s *service) Start(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started || s.ctx.Err() != nil || ctx.Err() != nil {
		return
	}
	s.started = true
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		timer := time.NewTicker(time.Minute)
		defer timer.Stop()
		var last time.Time
		for {
			now := s.opts.Now()
			cfg := s.Snapshot().Schedule
			if !cfg.allows(now, calendar()) {
				last = time.Time{}
			} else if now.Sub(last) >= 15*time.Minute && s.run(s.ctx, nil, false, false) == nil {
				last = now
			}
			select {
			case <-ctx.Done():
				s.stop()
				return
			case <-s.ctx.Done():
				return
			case <-timer.C:
			case <-s.wake:
				last = time.Time{}
			}
		}
	}()
}

func (s *service) Close() {
	s.once.Do(func() { s.mu.Lock(); s.stop(); s.mu.Unlock(); s.wg.Wait(); s.release() })
}

func clone[T any](v T) T {
	b, _ := json.Marshal(v)
	var copy T
	json.Unmarshal(b, &copy)
	return copy
}

func (s *service) Snapshot() Snapshot { s.mu.Lock(); defer s.mu.Unlock(); return clone(s.state) }

func (s *service) Watch(ctx context.Context) <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := make(chan struct{}, 1)
	s.watch[ch] = true
	go func() {
		select {
		case <-ctx.Done():
		case <-s.ctx.Done():
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.watch, ch)
		close(ch)
	}()
	return ch
}

func (s *service) notify() {
	s.state.Revision++
	for ch := range s.watch {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (s *service) save() error {
	s.notify()
	saved := s.state
	saved.Busy = false
	saved.Headless.Helper, saved.Headless.USBMux, saved.Headless.Pending2FA = HelperStatus{}, USBMuxStatus{}, nil
	saved.Devices = slices.Clone(saved.Devices)
	for i := range saved.Devices {
		d := &saved.Devices[i]
		d.Candidates = nil
		d.Online = false
		d.Transport = ""
	}
	b, e := json.Marshal(saved)
	if e != nil || atomicWrite(s.opts.Path, b) != nil {
		s.failed = true
		s.state.ErrorKey = ErrStore.Error()
		s.state.Schedule.Enabled = false
		if s.cancel != nil {
			s.cancel()
		}
		return ErrStore
	}
	return nil
}

func (s *service) change(fn func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil || s.failed {
		return ErrStore
	}
	if e := fn(); e != nil {
		return e
	}
	if s.cancel != nil {
		s.cancel()
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return s.save()
}

func (s *service) find(p, id string) *Device {
	for i, d := range s.state.Devices {
		if d.Platform == p && d.ID == id {
			return &s.state.Devices[i]
		}
	}
	return nil
}

func (s *service) SetManaged(p, id string, on bool) error {
	return s.change(func() error {
		d := s.find(p, id)
		if d == nil || on && !d.Online {
			return ErrDenied
		}
		d.Managed = on
		return nil
	})
}

func (s *service) SetSchedule(c ScheduleConfig) error {
	return s.change(func() error {
		if !c.valid() {
			return ErrInvalid
		}
		s.state.Schedule = c
		return nil
	})
}

func historyKey(d Device, c Channel) string {
	id := c.packageID()
	if d.Platform == IOS {
		if d.Binding == nil {
			return ""
		}
		id = d.Binding.BaseBundleID + ":" + d.Binding.TeamID + ":" + d.Binding.Prefix + ":" + d.Binding.CertSHA1 + ":" + d.Binding.Storage
		if d.Binding.EffectiveMode() == IOSModeHeadless {
			id += ":headless"
		}
	}
	return d.key() + ":" + string(c) + ":" + id
}

func (s *service) remember(d *Device) {
	key := historyKey(*d, s.state.Channel)
	if key == "" || d.Installed.VerifiedAt.IsZero() {
		return
	}
	if s.state.History == nil {
		s.state.History = map[string]Receipt{}
	}
	s.state.History[key] = d.Installed
}

func (s *service) SetChannel(c Channel) error {
	return s.change(func() error {
		if c != Release && c != Dev {
			return ErrInvalid
		}
		if s.state.Channel != c {
			for i := range s.state.Devices {
				s.remember(&s.state.Devices[i])
			}
			s.state.Channel = c
			for i := range s.state.Devices {
				d := &s.state.Devices[i]
				d.Managed = false
				d.Binding = nil
				d.Installed = s.state.History[historyKey(*d, c)]
				d.Candidates = nil
			}
		}
		return nil
	})
}

func (s *service) BindIdentity(p, id string, b *IOSBinding) error {
	return s.change(func() error {
		d := s.find(p, id)
		if p != IOS || d == nil || b != nil && !b.valid(s.state.Channel) {
			return ErrInvalid
		}
		if b != nil && b.EffectiveMode() == IOSModeHeadless {
			if s.headless == nil || s.opts.Secrets == nil {
				return ErrUnsupported
			}
			if account := s.state.Headless.Account; account == nil || account.Email != b.AccountID || account.TeamID != b.TeamID {
				return ErrAuthRequired
			}
		}
		if b == nil || d.Binding == nil || *d.Binding != *b {
			s.remember(d)
			d.Binding = clone(b)
			d.Installed = s.state.History[historyKey(*d, s.state.Channel)]
		}
		return nil
	})
}

func (s *service) Discover(ctx context.Context) error { return s.run(ctx, nil, true, true) }

// RunNow accepts hardware IDs or platform:id keys. Empty means no targets.
func (s *service) RunNow(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	return s.run(ctx, slices.Clone(ids), true, false)
}

func (s *service) run(parent context.Context, ids []string, manual, discover bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if parent.Err() != nil {
		return parent.Err()
	}
	if s.failed || s.ctx.Err() != nil {
		return ErrStore
	}
	if s.state.Busy {
		return ErrBusy
	}
	if !discover && !slices.ContainsFunc(s.state.Devices, func(d Device) bool {
		return d.Managed && (!manual || slices.Contains(ids, d.ID) || slices.Contains(ids, d.key()))
	}) {
		return nil
	}
	ctx, cancel := context.WithCancel(s.ctx)
	stop := context.AfterFunc(parent, cancel)
	s.cancel = cancel
	s.state.Busy = true
	s.notify()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer stop()
		defer cancel()
		s.execute(ctx, ids, manual, discover)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.cancel = nil
		s.state.Busy = false
		for i := range s.state.Devices {
			d := &s.state.Devices[i]
			if d.Status == "checking" {
				d.Status = "idle"
			}
		}
		s.notify()
	}()
	return nil
}

func (s *service) execute(ctx context.Context, ids []string, manual, discover bool) {
	channel := s.Snapshot().Channel
	list, e := s.opts.Backend.Discover(ctx, channel)
	s.mu.Lock()
	if ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	s.state.ErrorKey = errorKey(e)
	for i := range s.state.Devices {
		s.state.Devices[i].Online = false
	}
	for _, d := range list {
		if !validDevice(d.Platform, d.ID) {
			continue
		}
		existing := s.find(d.Platform, d.ID)
		if existing == nil {
			d.Managed = false
			s.state.Devices = append(s.state.Devices, d)
		} else {
			d.Managed, d.Binding, d.Installed = existing.Managed, existing.Binding, existing.Installed
			d.Status = existing.Status
			if d.ErrorKey == "" && d.Online {
				d.ErrorKey = existing.ErrorKey
			}
			*existing = d
		}
	}
	s.notify()
	s.mu.Unlock()
	if discover {
		return
	}
	snapshot := s.Snapshot()
	devices := snapshot.Devices
	slices.SortStableFunc(devices, func(a, b Device) int {
		if a.Role == b.Role {
			return 0
		}
		if a.Role == "watch" {
			return 1
		}
		if b.Role == "watch" {
			return -1
		}
		return 0
	})
	for _, d := range devices {
		if !d.Managed || !d.Online || manual && !slices.Contains(ids, d.ID) && !slices.Contains(ids, d.key()) {
			continue
		}
		job := Job{Device: d, Schedule: snapshot.Schedule, Channel: channel, Manual: manual, Now: s.opts.Now, Source: s.opts.Source, SessionState: s.opts.SessionState}
		if d.Platform == IOS {
			for _, other := range devices {
				if !other.Online || !other.Managed || other.Platform != IOS || manual && !slices.Contains(ids, other.ID) && !slices.Contains(ids, other.key()) {
					continue
				}
				if paired(d, other) || paired(other, d) {
					if job.Companion != nil {
						job.Companion = nil
						break
					}
					job.Companion = &other
				}
			}
		}
		job.Authorize = func(start bool) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			current := s.find(d.Platform, d.ID)
			if ctx.Err() != nil || s.failed || current == nil || !current.Managed || start && !manual && !s.state.Schedule.allows(s.opts.Now(), calendar()) {
				return ErrDenied
			}
			return nil
		}
		job.Reserve = func(key string) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			if ctx.Err() != nil {
				return ErrDenied
			}
			now := s.opts.Now()
			if now.Sub(s.state.Attempts[key]) < 6*time.Hour {
				return ErrCooldown
			}
			s.state.Attempts[key] = now
			return s.save()
		}
		if job.Authorize(true) != nil {
			return
		}
		s.mu.Lock()
		s.find(d.Platform, d.ID).Status = "checking"
		s.notify()
		s.mu.Unlock()
		receipt, err := s.opts.Backend.Deploy(ctx, job)
		s.mu.Lock()
		if ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		target := s.find(d.Platform, d.ID)
		target.ErrorKey = errorKey(err)
		target.Status = "idle"
		if !receipt.VerifiedAt.IsZero() {
			target.Installed = receipt
			target.Status = "verified"
			if err != nil {
				target.Status = "updatedWithoutRenewal"
			}
		}
		s.save()
		s.mu.Unlock()
	}
}
