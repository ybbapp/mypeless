package updater

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestCompareSemver(t *testing.T) {
	for _, test := range []struct {
		left, right string
		order       int
	}{
		{"v0.1.9", "0.1.10", -1},
		{"1.0.0-beta.1", "1.0.0", -1},
		{"1.0.0-beta.10", "1.0.0-beta.2", 1},
		{"1.0.0-alpha", "1.0.0-alpha.1", -1},
		{"1.0.0-2", "1.0.0-alpha", -1},
		{"1.0.0-alpha", "1.0.0-beta", -1},
		{"v1.0.0+build.1", "1.0.0+build.2", 0},
		{"20261214.5", "20261214.10", -1},
		{"20261215", "20261214.99", 1},
		{"1.2", "1.2.0", 0},
		{"", "", 0},
	} {
		if CompareSemver(test.left, test.right) != test.order || CompareSemver(test.right, test.left) != -test.order {
			t.Errorf("compare %s and %s: want %d", test.left, test.right, test.order)
		}
	}
}

type fakeBackend struct {
	disabled bool
	checks   int
	installs int
	restarts int
	checkErr error
	failures int
	block    chan struct{}
}

func (fake *fakeBackend) Enabled() bool { return !fake.disabled }
func (fake *fakeBackend) Relaunch()     { fake.restarts++ }

func (fake *fakeBackend) Check(context.Context) (*Release, error) {
	fake.checks++
	if fake.checkErr != nil {
		return nil, fake.checkErr
	}
	return &Release{Version: "0.2.0", Notes: "fixes", Install: func(ctx context.Context, progress func(int64, int64)) error {
		fake.installs++
		progress(90, 200)
		if fake.block != nil {
			select {
			case <-fake.block:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if fake.installs <= fake.failures {
			return errors.New("install failed")
		}
		return nil
	}}, nil
}

func TestAutomaticUpdate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := &fakeBackend{block: make(chan struct{})}
		var notifications int
		var phases []UpdatePhase
		manager := NewManager(Options{Backend: fake, CurrentVersion: "0.1.0",
			OnChange: func(snap UpdateSnapshot) { phases = append(phases, snap.Phase) },
			OnReady:  func(UpdateSnapshot) { notifications++ },
		})
		manager.Start(t.Context())
		manager.Start(t.Context())
		synctest.Wait()
		snap := manager.Snapshot()
		manager.RestartToApply()
		if snap.Manual || snap.Phase != PhaseDownloading || snap.Percent != 45 || snap.Downloaded != 90 || snap.Total != 200 || snap.TargetVersion != "0.2.0" {
			t.Fatal(snap)
		}
		for range 30 {
			go manager.CheckNow()
		}
		synctest.Wait()
		close(fake.block)
		synctest.Wait()
		snap = manager.Snapshot()
		if snap.Manual || snap.Phase != PhaseReadyToRestart || snap.ReleaseNotes != "fixes" || snap.TargetVersion != "0.2.0" || fake.restarts != 0 {
			t.Fatal(snap)
		}
		manager.CheckNow()
		manager.NotifyProtocolMismatch("0.2.0")
		time.Sleep(time.Hour)
		manager.RestartToApply()
		manager.RestartToApply()
		if fake.checks != 1 || fake.installs != 1 || fake.restarts != 1 || notifications != 1 || phases[0] != PhaseChecking || phases[len(phases)-1] != PhaseReadyToRestart {
			t.Fatal(fake, notifications, phases)
		}
	})
}

func TestRetryBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := &fakeBackend{failures: 2}
		manager := NewManager(Options{Backend: fake})
		manager.CheckNow()
		manager.Start(t.Context())
		synctest.Wait()
		if snap := manager.Snapshot(); snap.Phase != PhaseError || !snap.Manual || snap.Err == nil {
			t.Fatal(snap)
		}
		time.Sleep(30 * time.Second)
		synctest.Wait()
		if snap := manager.Snapshot(); snap.Phase != PhaseError || snap.Manual || fake.installs != 2 {
			t.Fatal(snap, fake)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if manager.Snapshot().Phase != PhaseReadyToRestart || fake.installs != 3 {
			t.Fatal(manager.Snapshot(), fake)
		}
	})
}

type healthTransport func(*http.Request) (*http.Response, error)

func (transport healthTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

func TestHealthWithoutUpdater(t *testing.T) {
	for _, test := range []struct {
		body, target string
		required     bool
		incompatible bool
	}{
		{`{"ok":true,"version":"20261214.5"}`, "", false, false},
		{`{"minAppVersion":"0.1.0","minHostProtocol":1}`, "", false, false},
		{`{"minAppVersion":"0.2.0"}`, "0.2.0", true, true},
		{`{"minHostProtocol":2}`, "", true, true},
		{`{"latestAppVersion":"0.2.0"}`, "0.2.0", true, false},
	} {
		synctest.Test(t, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: healthTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.String() != "https://example.invalid/api/health" {
					t.Error(req.URL)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(test.body))}, nil
			})}
			fake := &fakeBackend{disabled: true}
			manager := NewManager(Options{Backend: fake, Client: client, BaseURL: "https://example.invalid/", CurrentVersion: "0.1.0", CurrentProtocol: 1})
			manager.Start(t.Context())
			time.Sleep(10 * time.Minute)
			synctest.Wait()
			snap := manager.Snapshot()
			if (snap.Phase == PhaseUpdateRequired) != test.required || snap.Incompatible != test.incompatible || snap.TargetVersion != test.target || snap.Err != nil || calls != 2 || fake.checks != 0 {
				t.Fatal(test.body, snap, calls, fake)
			}
		})
	}
}

func TestProtocolMismatch(t *testing.T) {
	for _, test := range []struct {
		backend *fakeBackend
		minimum string
		phase   UpdatePhase
	}{
		{&fakeBackend{}, "0.2.0", PhaseReadyToRestart},
		{&fakeBackend{}, "0.3.0", PhaseUpdateRequired},
		{&fakeBackend{disabled: true}, "", PhaseUpdateRequired},
		{&fakeBackend{failures: 1}, "0.2.0", PhaseUpdateRequired},
		{&fakeBackend{checkErr: errors.New("offline")}, "0.2.0", PhaseUpdateRequired},
	} {
		synctest.Test(t, func(t *testing.T) {
			manager := NewManager(Options{Backend: test.backend, InitialDelay: time.Hour})
			manager.Start(t.Context())
			manager.NotifyProtocolMismatch(test.minimum)
			synctest.Wait()
			snap := manager.Snapshot()
			if snap.Phase != test.phase || snap.TargetVersion != test.minimum || (test.phase == PhaseUpdateRequired && !snap.Incompatible) {
				t.Fatal(snap, test.backend)
			}
		})
	}
}

func TestBackoffCap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := &fakeBackend{checkErr: errors.New("offline")}
		manager := NewManager(Options{Backend: fake})
		manager.Start(t.Context())
		synctest.Wait()
		for i, seconds := range []int{30, 60, 120, 240, 480, 600, 600} {
			time.Sleep(time.Duration(seconds)*time.Second - time.Nanosecond)
			synctest.Wait()
			if fake.checks != i+1 {
				t.Fatalf("early retry %d", i)
			}
			time.Sleep(time.Nanosecond)
			synctest.Wait()
			if fake.checks != i+2 || manager.Snapshot().Manual {
				t.Fatalf("expected silent retry after %ds", seconds)
			}
		}
	})
}
