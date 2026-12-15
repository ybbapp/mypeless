package agentcli

import (
	"context"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

type ScheduleDeps struct {
	Runner          *Runner
	LoadSettings    func(context.Context) (domain.Settings, error)
	CountNewHistory func(context.Context, int64) (int, error)
	IsBusy          func() bool
	BuildRequest    func(domain.Settings) LaunchRequest
	OnCompleted     func(context.Context, RunState)
}

type Scheduler struct {
	deps  ScheduleDeps
	nowFn func() time.Time
}

func NewScheduler(deps ScheduleDeps) *Scheduler {
	return &Scheduler{deps: deps, nowFn: time.Now}
}

func IntervalDuration(interval string) time.Duration {
	switch interval {
	case "every_3_days":
		return 72 * time.Hour
	case "weekly":
		return 168 * time.Hour
	default:
		return 24 * time.Hour
	}
}

func (scheduler *Scheduler) Start(ctx context.Context) {
	go func() {
		timer := time.NewTimer(2 * time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				scheduler.CheckNow(ctx)
				timer.Reset(15 * time.Minute)
			}
		}
	}()
}

func (scheduler *Scheduler) CheckNow(ctx context.Context) bool {
	deps := scheduler.deps
	if ctx.Err() != nil || deps.Runner == nil || deps.LoadSettings == nil || deps.CountNewHistory == nil || deps.BuildRequest == nil {
		return false
	}
	settings, err := deps.LoadSettings(ctx)
	cfg := settings.ProfileMaintenance
	if err != nil || !cfg.Enabled || scheduler.nowFn().Sub(time.Unix(cfg.LastRunAt, 0)) < IntervalDuration(cfg.Interval) {
		return false
	}
	if deps.Runner.State().Status == "running" || deps.IsBusy != nil && deps.IsBusy() {
		return false
	}
	minimum := cfg.MinNewEntries
	if minimum <= 0 {
		minimum = 5
	}
	count, err := deps.CountNewHistory(ctx, cfg.LastRunAt)
	if err != nil || count < minimum || deps.Runner.manager.detectAgents(settings.AgentCLI).Active == nil {
		return false
	}
	request := deps.BuildRequest(settings)
	if deps.IsBusy != nil && deps.IsBusy() {
		return false
	}
	started, _ := deps.Runner.Start(ctx, settings.AgentCLI, request, "scheduled", func(state RunState) {
		if deps.OnCompleted != nil {
			deps.OnCompleted(ctx, state)
		}
	})
	return started
}
