package agentcli

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestLocalScheduleOverBudget(t *testing.T) {
	runner, cfg, request := scriptRunner(t, "echo local")
	cfg.ExtraArgs = "--oss -m local"
	done := make(chan RunState, 1)
	scheduler := NewScheduler(ScheduleDeps{
		Runner: runner,
		LoadSettings: func(context.Context) (domain.Settings, error) {
			return domain.Settings{AgentCLI: cfg, ProfileMaintenance: domain.ProfileMaintenanceConfig{Enabled: true, MinNewEntries: -1}, CostSafety: domain.CostSafetyConfig{DailyBudgetEnabled: true}}, nil
		},
		TodayCloudCostUSD: func(context.Context, time.Time) (float64, error) { return 2, nil },
		BuildRequest:      func(domain.Settings) LaunchRequest { return request },
		OnCompleted:       func(_ context.Context, state RunState) { done <- state },
	})
	scheduler.nowFn = func() time.Time { return time.Date(2026, 12, 15, 22, 30, 0, 0, time.Local) }
	if !scheduler.CheckNow(t.Context()) || nextState(t, done).Status != "succeeded" {
		t.Fatal("budget blocked local maintenance")
	}
}

func TestSchedule(t *testing.T) {
	for interval, hours := range map[string]time.Duration{"": 24, "daily": 24, "every_3_days": 72, "weekly": 168} {
		if IntervalDuration(interval) != hours*time.Hour {
			t.Fatal(interval)
		}
	}
	for _, scenario := range []string{"disabled", "early", "few", "busy", "missing", "due", "budget"} {
		t.Run(scenario, func(t *testing.T) {
			runner, cfg, req := scriptRunner(t, "echo scheduled")
			cfg.LaunchMode = "herdr"
			if scenario == "missing" {
				cfg.Command += "-missing"
			}
			now := time.Date(2026, 12, 15, 22, 35, 0, 0, time.Local)
			maintenance := domain.ProfileMaintenanceConfig{Enabled: scenario != "disabled", LastRunAt: now.Add(-24 * time.Hour).Unix()}
			if scenario == "early" {
				maintenance.ScheduleTime = "23:00"
			}
			done := make(chan RunState, 1)
			scheduler := NewScheduler(ScheduleDeps{
				Runner: runner,
				LoadSettings: func(context.Context) (domain.Settings, error) {
					return domain.Settings{AgentCLI: cfg, ProfileMaintenance: maintenance, CostSafety: domain.CostSafetyConfig{DailyBudgetEnabled: scenario == "budget"}}, nil
				},
				TodayCloudCostUSD: func(context.Context, time.Time) (float64, error) { return 1, nil },
				CountNewHistory: func(ctx context.Context, since int64) (int, error) {
					if since != maintenance.LastRunAt {
						t.Fatal(since)
					}
					if scenario == "few" {
						return 4, nil
					}
					return 5, nil
				},
				IsBusy: func() bool { return scenario == "busy" },
				BuildRequest: func(domain.Settings) LaunchRequest {
					if scenario != "due" {
						t.Fatal("unexpected request")
					}
					return req
				},
				OnCompleted: func(ctx context.Context, state RunState) { done <- state },
			})
			scheduler.nowFn = func() time.Time { return now }
			if started := scheduler.CheckNow(t.Context()); started != (scenario == "due") {
				t.Fatal(started)
			}
			if scenario == "due" {
				if state := nextState(t, done); state.Status != "succeeded" || state.Trigger != "scheduled" || runner.History()[0].Trigger != "scheduled" {
					t.Fatal(state)
				}
				if scheduler.CheckNow(t.Context()) {
					t.Fatal("duplicate run")
				}
			} else if scenario == "budget" {
				scheduler.CheckNow(t.Context())
				history := runner.History()
				if len(history) != 1 || history[0].Status != "skipped" || history[0].Summary != "skipped: daily budget reached" {
					t.Fatal(history)
				}
			} else if scenario == "few" {
				scheduler.CheckNow(t.Context())
				scheduler.consumed = ""
				scheduler.CheckNow(t.Context())
				history := runner.History()
				if len(history) != 1 || history[0].Status != "skipped" || history[0].Summary != "skipped: 4/5 new entries" {
					t.Fatal(history)
				}
			} else if runner.State().Status != "idle" || len(runner.History()) != 0 || len(done) != 0 {
				t.Fatal("not skipped")
			}
		})
	}
}

func TestScheduleRetriesAfterRecordingWithoutMinimum(t *testing.T) {
	runner, agent, request := scriptRunner(t, "echo ready")
	busy := true
	settings := domain.Settings{AgentCLI: agent, ProfileMaintenance: domain.ProfileMaintenanceConfig{Enabled: true, MinNewEntries: -1}}
	done := make(chan RunState, 1)
	scheduler := NewScheduler(ScheduleDeps{
		Runner:       runner,
		LoadSettings: func(context.Context) (domain.Settings, error) { return settings, nil },
		IsBusy:       func() bool { return busy },
		BuildRequest: func(domain.Settings) LaunchRequest { return request },
		OnCompleted:  func(_ context.Context, state RunState) { done <- state },
	})
	now := time.Date(2026, 12, 15, 22, 0, 0, 0, time.Local)
	scheduler.nowFn = func() time.Time { return now }
	if scheduler.CheckNow(t.Context()) || len(runner.History()) != 0 {
		t.Fatal("ran while recording")
	}
	busy = false
	now = now.Add(time.Minute)
	if !scheduler.CheckNow(t.Context()) || nextState(t, done).Status != "succeeded" {
		t.Fatal("did not retry")
	}
}

func TestScheduleSkipsPeerCycle(t *testing.T) {
	runner, cfg, request := scriptRunner(t, "echo scheduled")
	now := time.Date(2026, 12, 17, 22, 10, 0, 0, time.Local)
	scheduler := NewScheduler(ScheduleDeps{
		Runner: runner,
		LoadSettings: func(context.Context) (domain.Settings, error) {
			return domain.Settings{AgentCLI: cfg, ProfileMaintenance: domain.ProfileMaintenanceConfig{Enabled: true, MinNewEntries: -1}}, nil
		},
		BuildRequest: func(domain.Settings) LaunchRequest {
			t.Fatal("peer cycle should skip before launch")
			return request
		},
		PeerMaintained: func(interval string, at time.Time) bool {
			if interval != "" || !at.Equal(now) {
				t.Fatal(interval, at)
			}
			return true
		},
	})
	scheduler.nowFn = func() time.Time { return now }
	if scheduler.CheckNow(t.Context()) || runner.State().Status != "idle" {
		t.Fatal("ran despite a peer maintenance stamp")
	}
	if scheduler.CheckNow(t.Context()) {
		t.Fatal("retried a covered cycle")
	}
}

func TestWallClock(t *testing.T) {
	for _, raw := range []string{"", "9:30", "24:01", "00:60", "invalid"} {
		if hour, minute := ParseScheduleTime(raw); hour != 22 || minute != 0 {
			t.Fatal(raw)
		}
	}
	if hour, minute := ParseScheduleTime("08:35"); hour != 8 || minute != 35 {
		t.Fatal(hour, minute)
	}
	now := time.Date(2026, 12, 13, 21, 0, 0, 0, time.FixedZone("local", 8*3600))
	slot := now.Add(time.Hour)
	cfg := domain.ProfileMaintenanceConfig{Enabled: true}
	check := func(at, want time.Time) {
		t.Helper()
		if got := NextRunAt(cfg, at); !got.Equal(want) {
			t.Fatal(got, want)
		}
	}
	check(now, slot)
	late := slot.Add(45 * time.Minute)
	check(late, slot.AddDate(0, 0, 1))
	if due, key := IsDue(cfg, late); !due || key == "" {
		t.Fatal(due, key)
	}
	cfg.LastRunAt = slot.Unix()
	if due, _ := IsDue(cfg, late); due {
		t.Fatal("duplicate")
	}
	cfg.Interval = "every_3_days"
	check(late, slot.AddDate(0, 0, 3))
	check(now.AddDate(0, 0, 5), slot.AddDate(0, 0, 5))
	cfg.Interval = "weekly"
	cfg.LastRunAt = 0
	check(late, slot.AddDate(0, 0, 7))
	monday := slot.Add(10 * time.Hour)
	if due, _ := IsDue(cfg, monday); due {
		t.Fatal("a new schedule must wait for its first Sunday")
	}
	cfg.LastRunAt = slot.AddDate(0, 0, -7).Unix()
	if due, key := IsDue(cfg, monday); !due || key != "2026-12-13 22:00" {
		t.Fatal("missed Sunday after wake", due, key)
	}
	cfg.LastRunAt = monday.Unix()
	if due, _ := IsDue(cfg, monday.Add(time.Minute)); due {
		t.Fatal("duplicate weekly catch-up")
	}
	cfg.LastRunAt = 0
	cfg.Weekday = 1
	check(now, slot.AddDate(0, 0, 1))
}

func TestYellowScheduleAndPopup(t *testing.T) {
	for _, scenario := range []string{"default", "off", "presenting", "budget"} {
		t.Run(scenario, func(t *testing.T) {
			runner, cfg, req := scriptRunner(t, "echo scheduled")
			req.Source = SourceMaintenance
			settings := domain.Settings{AgentCLI: cfg, ProfileMaintenance: domain.ProfileMaintenanceConfig{Enabled: true, MinNewEntries: 100}}
			if scenario == "off" {
				settings.ProfileMaintenance.PopupOnSchedule = new(false)
			}
			settings.CostSafety.DailyBudgetEnabled = scenario == "budget"
			done := make(chan RunState, 1)
			pops := 0
			var phase domain.CapsulePhase
			scheduler := NewScheduler(ScheduleDeps{
				Runner:             runner,
				LoadSettings:       func(context.Context) (domain.Settings, error) { return settings, nil },
				TodayCloudCostUSD:  func(context.Context, time.Time) (float64, error) { return 100, nil },
				PendingYellowCount: func() int { return 1 },
				CapsulePhase:       func() domain.CapsulePhase { return phase },
				IsPresenting:       func() bool { return scenario == "presenting" },
				AutoPopFloat:       func() { pops++ },
				BuildRequest:       func(domain.Settings) LaunchRequest { return req },
				OnCompleted:        func(_ context.Context, state RunState) { done <- state },
			})
			now := time.Date(2026, 12, 18, 22, 0, 0, 0, time.Local)
			scheduler.nowFn = func() time.Time { return now }
			for _, busy := range []domain.CapsulePhase{domain.CapsuleListening, domain.CapsuleTranscribing, domain.CapsulePolishing, domain.CapsuleInjecting} {
				phase = busy
				if scheduler.CheckNow(t.Context()) || len(runner.History()) != 0 || pops != 0 {
					t.Fatal(phase)
				}
				now = now.Add(time.Minute)
			}
			phase = domain.CapsuleIdle
			started := scheduler.CheckNow(t.Context())
			if scenario == "budget" {
				if started || runner.State().ErrorKind != ErrorBudgetExceeded || pops != 0 || len(runner.History()) != 1 {
					t.Fatal(runner.State())
				}
				return
			}
			if !started || nextState(t, done).Status != "succeeded" {
				t.Fatal(runner.State())
			}
			if (pops == 1) != (scenario == "default") || pops > 1 {
				t.Fatal(pops)
			}
		})
	}
}

func TestScheduleQueuedBehindDiagnosis(t *testing.T) {
	runner, cfg, req := scriptRunner(t, "while [ ! -e ready ]; do sleep 0.02; done")
	req.Source = SourceDiagnosis
	if err := runner.Submit(t.Context(), cfg, req, "manual", nil); err != nil {
		t.Fatal(err)
	}
	defer runner.Cancel()
	req.Source = SourceMaintenance
	done := make(chan RunState, 1)
	popup := make(chan struct{}, 1)
	scheduler := NewScheduler(ScheduleDeps{
		Runner: runner,
		LoadSettings: func(context.Context) (domain.Settings, error) {
			return domain.Settings{AgentCLI: cfg, ProfileMaintenance: domain.ProfileMaintenanceConfig{Enabled: true, MinNewEntries: -1}}, nil
		},
		BuildRequest: func(domain.Settings) LaunchRequest { return req },
		AutoPopFloat: func() { popup <- struct{}{} },
		OnCompleted:  func(_ context.Context, state RunState) { done <- state },
	})
	scheduler.nowFn = func() time.Time { return time.Date(2026, 12, 18, 22, 0, 0, 0, time.Local) }
	if scheduler.CheckNow(t.Context()) || runner.State().QueuedRequest == nil || len(popup) != 0 {
		t.Fatal(runner.State())
	}
	if err := os.WriteFile(filepath.Join(req.WorkDir, "ready"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-popup:
	case <-time.After(5 * time.Second):
		t.Fatal("missing popup on promotion")
	}
	if s := nextState(t, done); s.Status != "succeeded" || s.Source != SourceMaintenance || len(runner.History()) != 2 {
		t.Fatal(s)
	}
}
