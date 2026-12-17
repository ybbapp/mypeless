package hotkey

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestEnsureVerificationAndRecovery(t *testing.T) {
	var taps []*fakeTap
	m := &manager{open: func(_ context.Context, handle func(keyEvent) bool, _ func()) (eventTap, error) {
		if len(taps) > 0 && taps[len(taps)-1].stops != 1 {
			t.Fatal("overlapping sessions")
		}
		if handle(keyEvent{action: flagsChanged, key: functionKey, mods: fn}) {
			t.Fatal("probe swallowed key")
		}
		tap := &fakeTap{handle: handle}
		taps = append(taps, tap)
		return tap, nil
	}}
	ctx := t.Context()
	defer m.Stop(ctx)
	opts := domain.ListenerOptions{Accessibility: domain.PermissionGranted, InputMonitoring: domain.PermissionDenied, Verify: true}
	cfg := testConfig(fnPTT)
	if err := m.Ensure(ctx, cfg, opts); err != nil {
		t.Fatal(err)
	}
	events := m.Events()
	opts.Verify = false
	if err := m.Ensure(ctx, cfg, opts); err != nil || !m.Health().Verifying {
		t.Fatal(err, m.Health())
	}
	down := keyEvent{action: flagsChanged, key: functionKey, mods: fn}
	up := keyEvent{action: flagsChanged, key: functionKey}
	if taps[0].handle(keyEvent{action: keyDown, key: space}) || !taps[0].handle(down) {
		t.Fatal("verification mismatch")
	}
	taps[0].handle(up)
	if !m.Health().Verified || len(taps) != 1 {
		t.Fatal(m.Health())
	}
	select {
	case ev := <-events:
		t.Fatal(ev)
	case <-time.After(20 * time.Millisecond):
	}
	taps[0].handle(down)
	select {
	case ev := <-events:
		if ev.Type != domain.HotkeyPress {
			t.Fatal(ev)
		}
	case <-time.After(time.Second):
		t.Fatal("missing real press")
	}
	taps[0].err = domain.TapDisabled
	if err := m.Ensure(ctx, cfg, opts); err != nil || len(taps) != 2 {
		t.Fatal(err)
	}
	if _, ok := <-events; ok {
		t.Fatal("old channel open")
	}
}

func TestFailedEnsureDeduplicated(t *testing.T) {
	opens := 0
	m := &manager{open: func(context.Context, func(keyEvent) bool, func()) (eventTap, error) {
		opens++
		return nil, domain.TapCreateFailed
	}}
	opts := domain.ListenerOptions{Accessibility: domain.PermissionGranted}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if err := m.Ensure(t.Context(), testConfig(fnPTT), opts); err != domain.TapCreateFailed {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if opens != 1 || m.Health().Failure != domain.TapCreateFailed {
		t.Fatal(opens, m.Health())
	}
	opts.InputMonitoring = domain.PermissionGranted
	_ = m.Ensure(t.Context(), testConfig(fnPTT), opts)
	opts.Retry = true
	_ = m.Ensure(t.Context(), testConfig(fnPTT), opts)
	if opens != 3 {
		t.Fatal(opens)
	}
}

func TestConcurrentManagerLifecycle(t *testing.T) {
	var taps []*fakeTap
	m := &manager{open: func(context.Context, func(keyEvent) bool, func()) (eventTap, error) {
		if len(taps) > 0 && taps[len(taps)-1].stops != 1 {
			t.Error("old tap still active")
		}
		tap := &fakeTap{}
		taps = append(taps, tap)
		return tap, nil
	}}
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			ctx := t.Context()
			_ = m.Start(ctx, testConfig(fnPTT))
			_ = m.UpdateConfig(ctx, testConfig(optionToggle))
			_ = m.Stop(ctx)
		})
	}
	wg.Wait()
	for _, tap := range taps {
		if tap.stops != 1 {
			t.Fatal(tap.stops)
		}
	}
}
