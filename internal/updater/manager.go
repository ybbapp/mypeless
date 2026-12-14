package updater

import (
	"context"
	"net/http"
	"sync"
	"time"
)

type UpdatePhase int

const (
	PhaseIdle UpdatePhase = iota
	PhaseChecking
	PhaseDownloading
	PhaseReadyToRestart
	PhaseUpdateRequired
	PhaseError
)

type UpdateSnapshot struct {
	Phase          UpdatePhase
	CurrentVersion string
	TargetVersion  string
	ReleaseNotes   string
	Downloaded     int64
	Total          int64
	Percent        int
	Incompatible   bool
	Manual         bool
	Err            error
}

type Release struct {
	Version string
	Notes   string
	Install func(context.Context, func(downloaded, total int64)) error
}

type Backend interface {
	Enabled() bool
	Check(context.Context) (*Release, error)
	Relaunch()
}

type Options struct {
	CurrentVersion  string
	CurrentProtocol int
	BaseURL         string
	Client          *http.Client
	Backend         Backend
	AutoDownload    *bool
	InitialDelay    time.Duration
	Interval        time.Duration
	OnChange        func(UpdateSnapshot)
	OnReady         func(UpdateSnapshot)
}

type Manager struct {
	opts   Options
	wake   chan struct{}
	once   sync.Once
	health HealthInfo

	mu         sync.Mutex
	snap       UpdateSnapshot
	manual     bool
	mismatch   bool
	minimum    string
	restarting bool
}

func NewManager(opts Options) *Manager {
	if opts.Backend == nil {
		opts.Backend = MyGoBackend{}
	}
	if opts.InitialDelay == 0 {
		opts.InitialDelay = 8 * time.Second
	}
	if opts.Interval <= 0 {
		opts.Interval = 30 * time.Minute
	}
	return &Manager{opts: opts, wake: make(chan struct{}, 1), snap: UpdateSnapshot{CurrentVersion: opts.CurrentVersion}}
}

func (manager *Manager) Snapshot() UpdateSnapshot {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	return manager.snap
}

func (manager *Manager) publish(snap UpdateSnapshot) UpdateSnapshot {
	manager.mu.Lock()
	switch snap.Phase {
	case PhaseChecking:
		select {
		case <-manager.wake:
		default:
		}
		snap.Manual, manager.manual = manager.manual, false
	case PhaseIdle, PhaseError, PhaseUpdateRequired:
		if manager.mismatch {
			snap.Incompatible = true
			snap.Phase = PhaseUpdateRequired
			if CompareSemver(manager.minimum, snap.TargetVersion) > 0 {
				snap.TargetVersion = manager.minimum
			}
		}
	}
	manager.snap = snap
	manager.mu.Unlock()
	if manager.opts.OnChange != nil {
		manager.opts.OnChange(snap)
	}
	return snap
}

func (manager *Manager) Start(ctx context.Context) {
	manager.once.Do(func() { go manager.run(ctx) })
}

func (manager *Manager) CheckNow() { manager.request(true, "") }

func (manager *Manager) NotifyProtocolMismatch(requiredVersion string) {
	manager.request(false, requiredVersion)
}

func (manager *Manager) request(manual bool, requiredVersion string) {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.snap.Phase == PhaseReadyToRestart {
		return
	}
	if !manual {
		manager.mismatch = true
		if CompareSemver(requiredVersion, manager.minimum) > 0 {
			manager.minimum = requiredVersion
		}
	}
	if manager.snap.Phase == PhaseDownloading || manager.snap.Phase == PhaseChecking {
		return
	}
	manager.manual = manager.manual || manual
	select {
	case manager.wake <- struct{}{}:
	default:
	}
}

func (manager *Manager) RestartToApply() {
	manager.mu.Lock()
	if manager.snap.Phase != PhaseReadyToRestart || manager.restarting {
		manager.mu.Unlock()
		return
	}
	manager.restarting = true
	manager.mu.Unlock()
	manager.opts.Backend.Relaunch()
}

func (manager *Manager) run(ctx context.Context) {
	timer := time.NewTimer(manager.opts.InitialDelay)
	defer timer.Stop()
	backoff := time.Minute
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-manager.wake:
		}
		if ctx.Err() != nil {
			return
		}
		snap := manager.publish(UpdateSnapshot{Phase: PhaseChecking, CurrentVersion: manager.opts.CurrentVersion})
		result := manager.publish(manager.check(ctx, snap))
		if result.Phase == PhaseReadyToRestart {
			if manager.opts.OnReady != nil {
				manager.opts.OnReady(result)
			}
			return
		}
		delay := manager.opts.Interval
		if result.Err != nil {
			delay = min(delay, backoff)
			backoff = min(2*backoff, manager.opts.Interval)
		} else {
			backoff = time.Minute
		}
		timer.Reset(delay)
	}
}

func (manager *Manager) check(ctx context.Context, snap UpdateSnapshot) UpdateSnapshot {
	opts := manager.opts
	if opts.BaseURL != "" {
		health, err := FetchHealth(ctx, opts.Client, opts.BaseURL)
		if err == nil {
			manager.health = health
		} else {
			snap.Err = err
		}
	}
	health := manager.health
	snap.Incompatible = CheckCompatibility(opts.CurrentVersion, opts.CurrentProtocol, health).Incompatible
	for _, version := range []string{health.MinAppVersion, health.LatestAppVersion} {
		if CompareSemver(version, opts.CurrentVersion) > 0 && CompareSemver(version, snap.TargetVersion) > 0 {
			snap.TargetVersion = version
		}
	}
	if opts.Backend.Enabled() {
		release, err := opts.Backend.Check(ctx)
		manager.mu.Lock()
		minimum := manager.minimum
		manager.mu.Unlock()
		if err != nil {
			snap.Err = err
		} else if release != nil && CompareSemver(release.Version, health.MinAppVersion) >= 0 && CompareSemver(release.Version, minimum) >= 0 {
			snap.TargetVersion = release.Version
			if opts.AutoDownload == nil || *opts.AutoDownload {
				snap.Err = release.Install(ctx, manager.progress(snap))
				if snap.Err == nil {
					snap.Phase = PhaseReadyToRestart
					snap.ReleaseNotes = release.Notes
					return snap
				}
			}
		}
	}
	switch {
	case snap.Incompatible || CompareSemver(health.LatestAppVersion, opts.CurrentVersion) > 0 || (snap.TargetVersion != "" && snap.Err == nil):
		snap.Phase = PhaseUpdateRequired
	case snap.Err != nil:
		snap.Phase = PhaseError
	default:
		snap.Phase = PhaseIdle
	}
	return snap
}

func (manager *Manager) progress(snap UpdateSnapshot) func(int64, int64) {
	snap.Phase, snap.Err = PhaseDownloading, nil
	manager.publish(snap)
	return func(downloaded, total int64) {
		snap.Downloaded, snap.Total, snap.Percent = downloaded, total, 0
		if total > 0 {
			snap.Percent = min(100, int(100*float64(downloaded)/float64(total)))
		}
		manager.publish(snap)
	}
}
