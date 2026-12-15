package agentcli

import (
	"context"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestSchedule(t *testing.T) {
	for interval, hours := range map[string]time.Duration{"": 24, "daily": 24, "every_3_days": 72, "weekly": 168} {
		if IntervalDuration(interval) != hours*time.Hour {
			t.Fatal(interval)
		}
	}
	for _, scenario := range []string{"disabled", "early", "few", "busy", "missing", "due"} {
		t.Run(scenario, func(t *testing.T) {
			runner, cfg, req := scriptRunner(t, "echo scheduled")
			cfg.LaunchMode = "herdr"
			if scenario == "missing" {
				cfg.Command += "-missing"
			}
			now := time.Now().Truncate(time.Second)
			maintenance := domain.ProfileMaintenanceConfig{Enabled: scenario != "disabled", LastRunAt: now.Add(-24 * time.Hour).Unix()}
			if scenario == "early" {
				maintenance.LastRunAt++
			}
			done := make(chan RunState, 1)
			scheduler := NewScheduler(ScheduleDeps{
				Runner: runner,
				LoadSettings: func(context.Context) (domain.Settings, error) {
					return domain.Settings{AgentCLI: cfg, ProfileMaintenance: maintenance}, nil
				},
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
			} else if runner.State().Status != "idle" || len(runner.History()) != 0 || len(done) != 0 {
				t.Fatal("not skipped")
			}
		})
	}
}
