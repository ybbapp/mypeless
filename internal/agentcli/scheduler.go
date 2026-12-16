package agentcli

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

type ScheduleDeps struct {
	TodayCloudCostUSD func(context.Context, time.Time) (float64, error)
	Runner            *Runner
	LoadSettings      func(context.Context) (domain.Settings, error)
	CountNewHistory   func(context.Context, int64) (int, error)
	IsBusy            func() bool
	BuildRequest      func(domain.Settings) LaunchRequest
	OnCompleted       func(context.Context, RunState)
	PeerMaintained    func(interval string, now time.Time) bool
	SyncedAgent       func() string
}

type Scheduler struct {
	mu       sync.Mutex
	consumed string
	deps     ScheduleDeps
	nowFn    func() time.Time
}

func ParseScheduleTime(raw string) (hour, minute int) {
	parsed, err := time.Parse("15:04", raw)
	if err != nil || len(raw) != 5 {
		return 22, 0
	}
	return parsed.Hour(), parsed.Minute()
}

func EffectiveMinimum(value int) int {
	if value == -1 {
		return 0
	}
	if value <= 0 {
		return 5
	}
	return value
}

func scheduleSlot(cfg domain.ProfileMaintenanceConfig, now time.Time) time.Time {
	hour, minute := ParseScheduleTime(cfg.ScheduleTime)
	year, month, day := now.Date()
	slot := time.Date(year, month, day, hour, minute, 0, 0, now.Location())
	switch cfg.Interval {
	case "weekly":
		weekday := cfg.Weekday
		if weekday < 0 || weekday > 6 {
			weekday = 0
		}
		slot = slot.AddDate(0, 0, (weekday-int(now.Weekday())+7)%7)
	case "every_3_days":
		if cfg.LastRunAt > 0 {
			last := time.Unix(cfg.LastRunAt, 0).In(now.Location())
			first := time.Date(last.Year(), last.Month(), last.Day()+3, hour, minute, 0, 0, now.Location())
			if first.After(slot) {
				return first
			}
		}
	}
	return slot
}

func NextRunAt(cfg domain.ProfileMaintenanceConfig, now time.Time) time.Time {
	slot := scheduleSlot(cfg, now)
	if slot.Before(now) || cfg.LastRunAt >= slot.Unix() {
		days := 1
		if cfg.Interval == "weekly" {
			days = 7
		}
		slot = slot.AddDate(0, 0, days)
	}
	return slot
}

func currentSlot(cfg domain.ProfileMaintenanceConfig, now time.Time) time.Time {
	slot := scheduleSlot(cfg, now)
	if cfg.Interval == "weekly" && cfg.LastRunAt > 0 && slot.After(now) {
		return slot.AddDate(0, 0, -7)
	}
	return slot
}

func IsDue(cfg domain.ProfileMaintenanceConfig, now time.Time) (bool, string) {
	slot := currentSlot(cfg, now)
	if !cfg.Enabled || now.Before(slot) || cfg.LastRunAt >= slot.Unix() {
		return false, ""
	}
	return true, slot.Format("2006-01-02 15:04")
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
		timer := time.NewTicker(time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				scheduler.CheckNow(ctx)
			}
		}
	}()
}

func (scheduler *Scheduler) CheckNow(ctx context.Context) bool {
	scheduler.mu.Lock()
	defer scheduler.mu.Unlock()
	deps := scheduler.deps
	if ctx.Err() != nil || deps.Runner == nil || deps.LoadSettings == nil || deps.BuildRequest == nil {
		return false
	}
	settings, err := deps.LoadSettings(ctx)
	cfg := settings.ProfileMaintenance
	now := scheduler.nowFn()
	due, key := IsDue(cfg, now)
	if err != nil || !due || scheduler.consumed == key {
		return false
	}
	if deps.PeerMaintained != nil && deps.PeerMaintained(cfg.Interval, now) {
		scheduler.consumed = key
		return false
	}
	if deps.Runner.manager != nil {
		det := deps.Runner.manager.detectAgents(settings.AgentCLI)
		installed := make([]string, 0, len(det.Available))
		for _, agent := range det.Available {
			if agent.Provider != "" {
				installed = append(installed, agent.Provider)
			}
		}
		prefer := ""
		if deps.SyncedAgent != nil {
			prefer = deps.SyncedAgent()
		}
		settings.AgentCLI = ResolveAgent(settings.AgentCLI, prefer, installed)
	}
	if deps.Runner.State().Status == "running" || deps.IsBusy != nil && deps.IsBusy() {
		return false
	}
	slot := currentSlot(cfg, now)
	for _, record := range deps.Runner.History() {
		if record.Trigger == "scheduled" && !record.StartedAt.Before(slot) {
			scheduler.consumed = key
			return false
		}
	}
	agent := deps.Runner.manager.detectAgents(settings.AgentCLI).Active
	if agent == nil {
		scheduler.consumed = key
		return false
	}
	if settings.CostSafety.DailyBudgetEnabled && deps.TodayCloudCostUSD != nil && !localTarget(agent.Provider, settings.AgentCLI.ExtraArgs) {
		spent, err := deps.TodayCloudCostUSD(ctx, now)
		if err != nil {
			return false
		}
		if spent >= settings.CostSafety.Budget() {
			state := RunState{StartedAt: now, FinishedAt: now, Trigger: "scheduled", Status: "skipped", AgentName: agent.Name, AgentProvider: agent.Provider, Summary: "skipped: daily budget reached"}
			if deps.Runner.skip(state) {
				scheduler.consumed = key
			}
			return false
		}
	}
	if minimum := EffectiveMinimum(cfg.MinNewEntries); minimum > 0 {
		if deps.CountNewHistory == nil {
			return false
		}
		count, err := deps.CountNewHistory(ctx, cfg.LastRunAt)
		if err != nil || ctx.Err() != nil || deps.IsBusy != nil && deps.IsBusy() {
			return false
		}
		if count < minimum {
			state := RunState{StartedAt: now, FinishedAt: now, Trigger: "scheduled", Status: "skipped", AgentName: agent.Name, AgentProvider: agent.Provider, Summary: fmt.Sprintf("skipped: %d/%d new entries", count, minimum)}
			if deps.Runner.skip(state) {
				scheduler.consumed = key
			}
			return false
		}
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
	if started {
		scheduler.consumed = key
	}
	return started
}
