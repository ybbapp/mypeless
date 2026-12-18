package stt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/domain"
)

type fakeManagedProc struct {
	pid        int
	waitCh     chan omlxWaitResult
	waitCalls  atomic.Int32
	mu         sync.Mutex
	signals    []syscall.Signal
	onSignal   func(sig syscall.Signal) error
	exitOnTerm bool
	exitOnKill bool
	exitedOnce sync.Once
}

func newFakeManagedProc(pid int, exitOnTerm bool) *fakeManagedProc {
	return &fakeManagedProc{
		pid:        pid,
		waitCh:     make(chan omlxWaitResult, 1),
		exitOnTerm: exitOnTerm,
		exitOnKill: true,
	}
}

func (p *fakeManagedProc) PID() int { return p.pid }

func (p *fakeManagedProc) finish(res omlxWaitResult) {
	p.exitedOnce.Do(func() {
		p.waitCh <- res
	})
}

func (p *fakeManagedProc) Wait() omlxWaitResult {
	p.waitCalls.Add(1)
	return <-p.waitCh
}

func (p *fakeManagedProc) Signal(sig syscall.Signal) error {
	p.mu.Lock()
	p.signals = append(p.signals, sig)
	cb := p.onSignal
	p.mu.Unlock()
	if cb != nil {
		return cb(sig)
	}
	if sig == syscall.SIGTERM && p.exitOnTerm {
		p.finish(omlxWaitResult{ExitCode: -1, Signaled: true, Signal: syscall.SIGTERM, Known: true})
	}
	if sig == syscall.SIGKILL && p.exitOnKill {
		p.finish(omlxWaitResult{ExitCode: -1, Signaled: true, Signal: syscall.SIGKILL, Known: true})
	}
	return nil
}

func (p *fakeManagedProc) sentSignals() []syscall.Signal {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]syscall.Signal(nil), p.signals...)
}

type fakeClock struct {
	mu      sync.Mutex
	current time.Time
	waiters []fakeWaiter
}

type fakeWaiter struct {
	deadline time.Time
	ch       chan time.Time
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{current: start}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.current
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	if d <= 0 {
		ch <- c.current
		return ch
	}
	c.waiters = append(c.waiters, fakeWaiter{deadline: c.current.Add(d), ch: ch})
	return ch
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.current = c.current.Add(d)
	now := c.current
	keep := c.waiters[:0]
	var ready []chan time.Time
	for _, w := range c.waiters {
		if !w.deadline.After(now) {
			ready = append(ready, w.ch)
		} else {
			keep = append(keep, w)
		}
	}
	c.waiters = keep
	c.mu.Unlock()
	for _, ch := range ready {
		select {
		case ch <- now:
		default:
		}
	}
}

func newFakeCLIPath(t *testing.T, home string) string {
	t.Helper()
	cli := filepath.Join(home, "fake-omlx-cli")
	if err := os.WriteFile(cli, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return cli
}

func waitUntil(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestCheckManagedDirGuardrails(t *testing.T) {
	for _, bad := range []string{"", "relative/path"} {
		if err := checkManagedDir(bad); err == nil {
			t.Fatalf("expected error for invalid home %q", bad)
		}
	}
	if initialProcessHome != "" && !isTestTempPath(initialProcessHome) {
		if err := checkManagedDir(initialProcessHome); err == nil {
			t.Fatalf("checkManagedDir must reject real user home %q during tests", initialProcessHome)
		}
	}
	if err := checkManagedDir("/Users/nonexistent-host-user"); err == nil {
		t.Fatal("checkManagedDir must reject non-temp directories during tests")
	}

	home := t.TempDir()
	if err := checkManagedDir(home); err != nil {
		t.Fatalf("valid temp home rejected: %v", err)
	}
	// Intermediate symlink escape must be rejected.
	outside := t.TempDir()
	libDir := filepath.Join(home, "Library")
	if err := os.Symlink(outside, libDir); err != nil {
		t.Fatal(err)
	}
	if err := checkManagedDir(home); err == nil {
		t.Fatal("expected intermediate symlink to be rejected")
	}
}

func TestParsePSStartAndCommand(t *testing.T) {
	start, cmd := parsePSStartAndCommand("Fri Dec 18 19:40:12 2026 /Applications/oMLX.app/Contents/MacOS/omlx-cli serve --headless --base-path /Users/evlic/Library/Application Support/Mypeless/omlx --model-dir /Users/evlic/.omlx/models")
	if start != "Fri Dec 18 19:40:12 2026" {
		t.Fatalf("start = %q", start)
	}
	if !strings.Contains(cmd, "Application Support/Mypeless/omlx") {
		t.Fatalf("command lost spaces: %q", cmd)
	}
	start2, cmd2 := parsePSStartAndCommand("Fri Dec 18 19:40:12 2026 omlx-server\n")
	if start2 != "Fri Dec 18 19:40:12 2026" || cmd2 != "omlx-server" {
		t.Fatalf("rewritten parse = %q / %q", start2, cmd2)
	}
}

func TestOMLXCloseNeverStartedDoesNotReadSignalOrDeletePID(t *testing.T) {
	homeA := t.TempDir()
	homeB := t.TempDir()
	dirA := managedDir(homeA)
	dirB := managedDir(homeB)

	metaA := managedInstanceMeta{
		PID:          99901,
		Generation:   1,
		InstanceID:   "inst-a",
		Channel:      buildinfo.Channel,
		ManagedDir:   resolveCleanPath(dirA),
		ProcessStart: "Fri Dec 18 10:00:00 2026",
		Port:         18765,
	}
	metaB := managedInstanceMeta{
		PID:          99902,
		Generation:   1,
		InstanceID:   "inst-b",
		Channel:      buildinfo.Channel,
		ManagedDir:   resolveCleanPath(dirB),
		ProcessStart: "Fri Dec 18 10:01:00 2026",
		Port:         18766,
	}

	var signals []int
	var inspects int
	mgrA := NewOMLXManager(nil)
	mgrA.homeDir = func() (string, error) { return homeA, nil }
	mgrA.inspectProcessFn = func(pid int) (omlxProcInfo, error) {
		inspects++
		return omlxProcInfo{Alive: true, Command: "omlx-server", StartTime: metaA.ProcessStart}, nil
	}
	mgrA.signalProcessFn = func(pid int, sig syscall.Signal) error {
		signals = append(signals, pid)
		return nil
	}
	if err := mgrA.writePIDOwned(dirA, metaA); err != nil {
		t.Fatal(err)
	}
	if err := mgrA.writePIDOwned(dirB, metaB); err != nil {
		t.Fatal(err)
	}

	// Never started a child: Close() must not inspect, signal, or delete PID files in either dir.
	mgrA.Close()
	if len(signals) != 0 || inspects != 0 {
		t.Fatalf("Close() on idle manager touched host process: signals=%v inspects=%d", signals, inspects)
	}
	for _, p := range []string{pidPathForDir(dirA), metaPathForDir(dirA), pidPathForDir(dirB), metaPathForDir(dirB)} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("PID/meta file %s was removed by idle Close(): %v", p, err)
		}
	}

	// Zero-value manager Close() must also be a safe no-op.
	var zero OMLXManager
	zero.Close()
}

func TestOMLXReusedServerCloseDoesNotKillOwnersChild(t *testing.T) {
	home := t.TempDir()
	cli := newFakeCLIPath(t, home)
	proc := newFakeManagedProc(77101, true)

	owner := NewOMLXManager(nil)
	owner.homeDir = func() (string, error) { return home, nil }
	owner.detectInstall = func(string) string { return cli }
	owner.freePortFn = func(start int) (int, error) { return start, nil }
	owner.startupPollPeriod = time.Millisecond
	owner.healthyFn = func(context.Context, OMLXManagedConfig) bool { return true }
	owner.inspectProcessFn = func(pid int) (omlxProcInfo, error) {
		if pid == proc.PID() {
			return omlxProcInfo{Alive: true, Command: "omlx-server", StartTime: "Fri Dec 18 11:00:00 2026"}, nil
		}
		return omlxProcInfo{Alive: false}, nil
	}
	owner.startProcessFn = func(string, []string, *os.File) (managedProc, error) { return proc, nil }

	cfg, err := owner.StartManagedServer(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	var borrowerSignals int
	borrower := NewOMLXManager(nil)
	borrower.homeDir = owner.homeDir
	borrower.detectInstall = owner.detectInstall
	borrower.healthyFn = owner.healthyFn
	borrower.inspectProcessFn = owner.inspectProcessFn
	borrower.signalProcessFn = func(pid int, sig syscall.Signal) error {
		borrowerSignals++
		return nil
	}

	reused, err := borrower.StartManagedServer(t.Context())
	if err != nil || reused.Port != cfg.Port {
		t.Fatalf("borrower reuse failed: %+v %v", reused, err)
	}
	borrower.Close()

	if borrowerSignals != 0 || len(proc.sentSignals()) != 0 {
		t.Fatalf("borrower.Close() signaled owner's child: borrowerSignals=%d procSignals=%v", borrowerSignals, proc.sentSignals())
	}
	if _, err := os.Stat(owner.pidPath()); err != nil {
		t.Fatalf("borrower.Close() deleted owner's server.pid: %v", err)
	}

	owner.Close()
	if got := proc.sentSignals(); len(got) != 1 || got[0] != syscall.SIGTERM {
		t.Fatalf("owner.Close() signals = %v, want [SIGTERM]", got)
	}
	if _, err := os.Stat(owner.pidPath()); !os.IsNotExist(err) {
		t.Fatalf("owner.Close() left server.pid behind: %v", err)
	}
}

func TestOMLXCrossProcessOwnershipAndSIGKILLReverify(t *testing.T) {
	t.Run("bare omlx-server without metadata is refused", func(t *testing.T) {
		home := t.TempDir()
		dir := managedDir(home)
		if err := writePrivateJSON(pidPathForDir(dir), 88001); err != nil {
			t.Fatal(err)
		}
		var signals []syscall.Signal
		mgr := NewOMLXManager(nil)
		mgr.homeDir = func() (string, error) { return home, nil }
		mgr.inspectProcessFn = func(pid int) (omlxProcInfo, error) {
			return omlxProcInfo{Alive: true, Command: "omlx-server", StartTime: "Fri Dec 18 12:00:00 2026"}, nil
		}
		mgr.signalProcessFn = func(pid int, sig syscall.Signal) error {
			signals = append(signals, sig)
			return nil
		}
		if mgr.managedPID() != 0 {
			t.Fatal("bare omlx-server without meta must not be accepted as managedPID")
		}
		err := mgr.StopManagedServer(t.Context())
		if !errors.Is(err, ErrOMLXUnverifiedOwner) {
			t.Fatalf("err = %v, want ErrOMLXUnverifiedOwner", err)
		}
		if len(signals) != 0 {
			t.Fatalf("unexpected signals sent: %v", signals)
		}
		if _, statErr := os.Stat(pidPathForDir(dir)); statErr != nil {
			t.Fatalf("unverified server.pid must be preserved: %v", statErr)
		}
	})

	t.Run("cross-channel stable vs beta never kill each other", func(t *testing.T) {
		home := t.TempDir()
		oldChan, oldDir := buildinfo.Channel, buildinfo.DataDirName
		t.Cleanup(func() {
			buildinfo.Channel = oldChan
			buildinfo.DataDirName = oldDir
		})

		buildinfo.Channel, buildinfo.DataDirName = "beta", "Mypeless Beta"
		betaDir := managedDir(home)
		betaMeta := managedInstanceMeta{
			PID: 88002, Generation: 1, InstanceID: "beta-inst", Channel: "beta",
			ManagedDir: resolveCleanPath(betaDir), ProcessStart: "Fri Dec 18 12:05:00 2026", Port: 18865,
		}

		// Copy beta metadata into stable dir to simulate misdirected PID/meta.
		buildinfo.Channel, buildinfo.DataDirName = "stable", "Mypeless"
		stableDir := managedDir(home)
		mgr := NewOMLXManager(nil)
		mgr.homeDir = func() (string, error) { return home, nil }
		if err := mgr.writePIDOwned(stableDir, betaMeta); err != nil {
			t.Fatal(err)
		}
		var signals []syscall.Signal
		mgr.inspectProcessFn = func(pid int) (omlxProcInfo, error) {
			return omlxProcInfo{
				Alive:     true,
				Command:   "/Applications/oMLX.app/Contents/MacOS/omlx-cli serve --headless --base-path " + betaDir + " --model-dir " + filepath.Join(betaDir, "models"),
				StartTime: betaMeta.ProcessStart,
			}, nil
		}
		mgr.signalProcessFn = func(pid int, sig syscall.Signal) error {
			signals = append(signals, sig)
			return nil
		}
		if err := mgr.StopManagedServer(t.Context()); !errors.Is(err, ErrOMLXUnverifiedOwner) {
			t.Fatalf("cross-channel stop err = %v, want ErrOMLXUnverifiedOwner", err)
		}
		if len(signals) != 0 {
			t.Fatalf("cross-channel stop sent signals: %v", signals)
		}
	})

	t.Run("PID reuse before SIGKILL escalation refuses SIGKILL", func(t *testing.T) {
		home := t.TempDir()
		dir := managedDir(home)
		meta := managedInstanceMeta{
			PID: 88003, Generation: 2, InstanceID: "inst-reuse", Channel: buildinfo.Channel,
			ManagedDir: resolveCleanPath(dir), ProcessStart: "Fri Dec 18 12:10:00 2026", Port: 18765,
		}
		mgr := NewOMLXManager(nil)
		mgr.homeDir = func() (string, error) { return home, nil }
		mgr.stopGraceTimeout = 20 * time.Millisecond
		mgr.stopPollInterval = 100 * time.Millisecond
		if err := mgr.writePIDOwned(dir, meta); err != nil {
			t.Fatal(err)
		}
		var inspectCount atomic.Int32
		mgr.inspectProcessFn = func(pid int) (omlxProcInfo, error) {
			n := inspectCount.Add(1)
			if n == 1 {
				return omlxProcInfo{Alive: true, Command: "omlx-server", StartTime: meta.ProcessStart}, nil
			}
			// Before SIGKILL re-verification, OS reused the PID with a different birth time.
			return omlxProcInfo{Alive: true, Command: "omlx-server", StartTime: "Fri Dec 18 12:10:05 2026"}, nil
		}
		var signals []syscall.Signal
		mgr.signalProcessFn = func(pid int, sig syscall.Signal) error {
			signals = append(signals, sig)
			return nil
		}

		err := mgr.StopManagedServer(t.Context())
		if !errors.Is(err, ErrOMLXUnverifiedOwner) {
			t.Fatalf("expected ErrOMLXUnverifiedOwner on PID reuse, got %v", err)
		}
		if len(signals) != 1 || signals[0] != syscall.SIGTERM {
			t.Fatalf("expected only initial SIGTERM and NO SIGKILL, got %v", signals)
		}
	})
}

func TestOMLXExitObservabilityAndOldGenerationDoesNotOverwriteNew(t *testing.T) {
	home := t.TempDir()
	cli := newFakeCLIPath(t, home)
	clk := newFakeClock(time.Date(2026, 12, 18, 18, 0, 0, 0, time.UTC))

	proc1 := newFakeManagedProc(71001, false)
	proc2 := newFakeManagedProc(71002, true)
	var startIdx atomic.Int32

	var logMu sync.Mutex
	var logs []string
	mgr := NewOMLXManager(nil)
	mgr.homeDir = func() (string, error) { return home, nil }
	mgr.detectInstall = func(string) string { return cli }
	mgr.nowFn = clk.Now
	mgr.freePortFn = func(start int) (int, error) { return start, nil }
	mgr.startupPollPeriod = time.Millisecond
	mgr.healthyFn = func(context.Context, OMLXManagedConfig) bool { return true }
	mgr.inspectProcessFn = func(pid int) (omlxProcInfo, error) {
		return omlxProcInfo{Alive: true, Command: "omlx-server", StartTime: fmt.Sprintf("Fri Dec 18 18:00:0%d 2026", pid%10)}, nil
	}
	mgr.logf = func(format string, args ...any) {
		logMu.Lock()
		logs = append(logs, fmt.Sprintf(format, args...))
		logMu.Unlock()
	}
	mgr.startProcessFn = func(string, []string, *os.File) (managedProc, error) {
		if startIdx.Add(1) == 1 {
			return proc1, nil
		}
		return proc2, nil
	}

	// Disable auto-start so unexpected exit doesn't spawn a 3rd proc during this test.
	cfg := mgr.ManagedConfig()
	cfg.AutoStart = false
	if _, err := mgr.SaveManagedConfig(cfg); err != nil {
		t.Fatal(err)
	}

	if _, err := mgr.StartManagedServer(t.Context()); err != nil {
		t.Fatal(err)
	}
	mgr.verified.Store(&managedInventory{checked: time.Now(), healthy: true})

	// Capture run1, then swap activeRun to proc2 via RestartManagedServer while simulating a late wait on proc1.
	mgr.stateMu.Lock()
	run1 := mgr.activeRun
	mgr.stateMu.Unlock()

	// Allow proc1 to exit when signaled during restart, and verify exit log + Wait called once.
	proc1.onSignal = func(sig syscall.Signal) error {
		clk.Advance(5 * time.Second)
		proc1.finish(omlxWaitResult{ExitCode: -1, Signaled: true, Signal: sig, Known: true})
		return nil
	}
	if _, err := mgr.RestartManagedServer(t.Context()); err != nil {
		t.Fatal(err)
	}
	if proc1.waitCalls.Load() != 1 {
		t.Fatalf("proc1 Wait() calls = %d, want 1", proc1.waitCalls.Load())
	}

	// Simulate an old-generation teardown callback arriving late after proc2 is active and verified.
	mgr.verified.Store(&managedInventory{checked: time.Now(), healthy: true})
	mgr.handleRunExited(run1)

	if mgr.managedPID() != proc2.PID() {
		t.Fatalf("old generation cleared new active PID: got %d want %d", mgr.managedPID(), proc2.PID())
	}
	if healthy, _, known := mgr.VerifiedOMLX(); !known || !healthy {
		t.Fatal("old generation wiped new generation's verified cache")
	}
	if _, err := os.Stat(mgr.pidPath()); err != nil {
		t.Fatalf("old generation removed new generation's server.pid: %v", err)
	}

	// Verify observability logs contain required fields and zero secrets.
	logMu.Lock()
	joined := strings.Join(logs, "\n")
	logMu.Unlock()
	for _, want := range []string{"oMLX signal:", "caller_pid=", "target_pid=71001", "reason=user_restart", "signal=terminated", "oMLX exited:", "exit_code=-1", "signaled=true", "starting=false", "requested=true"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("logs missing %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, cfg.APIKey) {
		t.Fatalf("logs leaked API key:\n%s", joined)
	}

	mgr.Close()
	if proc2.waitCalls.Load() != 1 {
		t.Fatalf("proc2 Wait() calls = %d, want 1", proc2.waitCalls.Load())
	}
}

func TestOMLXExitBeforePIDWriteLeavesNoStalePID(t *testing.T) {
	home := t.TempDir()
	cli := newFakeCLIPath(t, home)
	proc := newFakeManagedProc(72001, true)
	// Exit immediately upon start before writePIDOwned can finish.
	proc.finish(omlxWaitResult{ExitCode: 2, Known: true})

	mgr := NewOMLXManager(nil)
	mgr.homeDir = func() (string, error) { return home, nil }
	mgr.detectInstall = func(string) string { return cli }
	mgr.freePortFn = func(start int) (int, error) { return start, nil }
	mgr.startupPollPeriod = time.Millisecond
	mgr.healthyFn = func(context.Context, OMLXManagedConfig) bool { return false }
	mgr.startProcessFn = func(string, []string, *os.File) (managedProc, error) { return proc, nil }

	if _, err := mgr.StartManagedServer(t.Context()); err == nil {
		t.Fatal("expected startup error for immediately exiting process")
	}
	waitUntil(t, "pid file absent", func() bool {
		_, err1 := os.Stat(mgr.pidPath())
		_, err2 := os.Stat(metaPathForDir(managedDir(home)))
		return os.IsNotExist(err1) && os.IsNotExist(err2)
	})
}

func TestOMLXRemovePIDIfOwnedGuards(t *testing.T) {
	home := t.TempDir()
	dir := managedDir(home)
	mgr := NewOMLXManager(nil)
	mgr.homeDir = func() (string, error) { return home, nil }

	// 1. Legacy server.pid without server.meta.json must be preserved.
	if err := writePrivateJSON(pidPathForDir(dir), 55001); err != nil {
		t.Fatal(err)
	}
	if err := mgr.removePIDIfOwned(dir, 55001, 1, "inst-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pidPathForDir(dir)); err != nil {
		t.Fatal("legacy PID file without meta must not be deleted")
	}

	// 2. Mismatched generation or PID must be preserved.
	meta := managedInstanceMeta{PID: 55002, Generation: 2, InstanceID: "inst-2", Channel: buildinfo.Channel, ManagedDir: resolveCleanPath(dir)}
	if err := mgr.writePIDOwned(dir, meta); err != nil {
		t.Fatal(err)
	}
	_ = mgr.removePIDIfOwned(dir, 55001, 2, "inst-2")
	_ = mgr.removePIDIfOwned(dir, 55002, 1, "inst-2")
	_ = mgr.removePIDIfOwned(dir, 55002, 2, "other-inst")
	if _, err := os.Stat(pidPathForDir(dir)); err != nil {
		t.Fatal("mismatched removePIDIfOwned deleted PID file")
	}

	// 3. Exact match removes both server.pid and server.meta.json.
	if err := mgr.removePIDIfOwned(dir, 55002, 2, "inst-2"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pidPathForDir(dir)); !os.IsNotExist(err) {
		t.Fatal("matching removePIDIfOwned did not delete server.pid")
	}
	if _, err := os.Stat(metaPathForDir(dir)); !os.IsNotExist(err) {
		t.Fatal("matching removePIDIfOwned did not delete server.meta.json")
	}
}

func TestOMLXEnsureRunningSingleFlightAndCallerCancel(t *testing.T) {
	home := t.TempDir()
	cli := newFakeCLIPath(t, home)
	gate := make(chan struct{})
	var launches atomic.Int32
	proc := newFakeManagedProc(73001, true)

	mgr := NewOMLXManager(nil)
	defer mgr.Close()
	mgr.homeDir = func() (string, error) { return home, nil }
	mgr.detectInstall = func(string) string { return cli }
	mgr.freePortFn = func(start int) (int, error) { return start, nil }
	mgr.startupPollPeriod = time.Millisecond
	mgr.jitterFn = func(d time.Duration) time.Duration { return d }
	mgr.healthyFn = func(context.Context, OMLXManagedConfig) bool {
		<-gate
		return true
	}
	mgr.startProcessFn = func(string, []string, *os.File) (managedProc, error) {
		launches.Add(1)
		return proc, nil
	}

	const callers = 5
	errs := make([]error, callers)
	var wg sync.WaitGroup
	cancelFirst, cancelFn := context.WithCancel(t.Context())
	for i := range callers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ctx := t.Context()
			if idx == 0 {
				ctx = cancelFirst
			}
			_, errs[idx] = mgr.EnsureRunning(ctx)
		}(i)
	}

	waitUntil(t, "single launch started", func() bool { return launches.Load() == 1 })
	// Cancelling caller 0 must NOT cancel the shared flight for callers 1..4.
	cancelFn()
	time.Sleep(15 * time.Millisecond)
	close(gate)
	wg.Wait()

	if !errors.Is(errs[0], context.Canceled) {
		t.Fatalf("caller 0 err = %v, want context.Canceled", errs[0])
	}
	for i := 1; i < callers; i++ {
		if errs[i] != nil {
			t.Fatalf("caller %d err = %v, want nil", i, errs[i])
		}
	}
	if launches.Load() != 1 {
		t.Fatalf("launches = %d, want 1 (single-flight)", launches.Load())
	}
}

func TestOMLXCircuitBreakerBackoffAndManualBypass(t *testing.T) {
	home := t.TempDir()
	cli := newFakeCLIPath(t, home)
	clk := newFakeClock(time.Date(2026, 12, 18, 19, 0, 0, 0, time.UTC))

	var launches atomic.Int32
	var recordedDelays []time.Duration
	var delayMu sync.Mutex

	mgr := NewOMLXManager(nil)
	defer mgr.Close()
	mgr.homeDir = func() (string, error) { return home, nil }
	mgr.detectInstall = func(string) string { return cli }
	mgr.nowFn = clk.Now
	mgr.jitterFn = func(d time.Duration) time.Duration { return d }
	mgr.afterFn = func(d time.Duration) <-chan time.Time {
		if d >= time.Second {
			delayMu.Lock()
			recordedDelays = append(recordedDelays, d)
			delayMu.Unlock()
		}
		ch := make(chan time.Time, 1)
		ch <- clk.Now()
		return ch
	}
	mgr.freePortFn = func(start int) (int, error) { return start, nil }
	mgr.startupPollPeriod = time.Millisecond

	var procs []*fakeManagedProc
	var procMu sync.Mutex
	var healthy atomic.Bool
	mgr.healthyFn = func(context.Context, OMLXManagedConfig) bool { return healthy.Load() }
	mgr.startProcessFn = func(string, []string, *os.File) (managedProc, error) {
		n := int(launches.Add(1))
		p := newFakeManagedProc(74000+n, true)
		procMu.Lock()
		procs = append(procs, p)
		procMu.Unlock()
		return p, nil
	}

	// 3 auto-starts within 5 minutes that briefly succeed then exit unexpectedly (even exit code 0).
	// Brief startup success must NOT clear the rolling 5-minute attempt history.
	for attempt := 1; attempt <= 3; attempt++ {
		healthy.Store(true)
		if _, err := mgr.EnsureRunning(t.Context()); err != nil {
			t.Fatalf("attempt %d failed: %v", attempt, err)
		}
		// Prevent automatic background recovery race by setting managedNeeded false during controlled exit,
		// then re-enabling before next EnsureRunning call.
		mgr.SetManagedNeeded(func() bool { return false })
		healthy.Store(false)
		procMu.Lock()
		p := procs[len(procs)-1]
		procMu.Unlock()
		p.finish(omlxWaitResult{ExitCode: 0, Known: true})
		waitUntil(t, "activeRun cleared", func() bool { return mgr.currentActiveRun() == nil })
		mgr.SetManagedNeeded(func() bool { return true })
		clk.Advance(10 * time.Second)
	}

	// 4th attempt within 5 minutes must trip the circuit breaker immediately.
	if _, err := mgr.EnsureRunning(t.Context()); !errors.Is(err, ErrOMLXCircuitOpen) {
		t.Fatalf("4th attempt err = %v, want ErrOMLXCircuitOpen", err)
	}
	if !mgr.IsCircuitOpen() {
		t.Fatal("expected IsCircuitOpen() == true")
	}
	if launches.Load() != 3 {
		t.Fatalf("launches = %d, want 3", launches.Load())
	}
	delayMu.Lock()
	gotDelays := append([]time.Duration(nil), recordedDelays...)
	delayMu.Unlock()
	// Attempt 1 on-demand = 0s, Attempt 2 = 4s, Attempt 3 = 16s.
	if len(gotDelays) < 2 || gotDelays[0] != 4*time.Second || gotDelays[1] != 16*time.Second {
		t.Fatalf("unexpected backoff delays: %v", gotDelays)
	}

	// Advancing past 5 minutes from the oldest attempt allows another probe.
	clk.Advance(5 * time.Minute)
	if mgr.IsCircuitOpen() {
		t.Fatal("expected circuit to reset after oldest attempt expires")
	}
	healthy.Store(true)
	if _, err := mgr.EnsureRunning(t.Context()); err != nil {
		t.Fatalf("post-expiry EnsureRunning failed: %v", err)
	}

	// Trip circuit again (attempts 2 & 3 in new window), then verify manual StartManagedServer bypasses it!
	for range 2 {
		mgr.SetManagedNeeded(func() bool { return false })
		healthy.Store(false)
		procMu.Lock()
		procs[len(procs)-1].finish(omlxWaitResult{ExitCode: 1, Known: true})
		procMu.Unlock()
		waitUntil(t, "cleared", func() bool { return mgr.currentActiveRun() == nil })
		mgr.SetManagedNeeded(func() bool { return true })
		healthy.Store(true)
		if _, err := mgr.EnsureRunning(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	mgr.SetManagedNeeded(func() bool { return false })
	healthy.Store(false)
	procMu.Lock()
	procs[len(procs)-1].finish(omlxWaitResult{ExitCode: 1, Known: true})
	procMu.Unlock()
	waitUntil(t, "cleared before 4th", func() bool { return mgr.currentActiveRun() == nil })
	mgr.SetManagedNeeded(func() bool { return true })
	if _, err := mgr.EnsureRunning(t.Context()); !errors.Is(err, ErrOMLXCircuitOpen) {
		t.Fatalf("expected circuit open again, got %v", err)
	}

	// Manual start bypasses circuit breaker and clears it.
	healthy.Store(true)
	if _, err := mgr.StartManagedServer(t.Context()); err != nil {
		t.Fatalf("manual StartManagedServer failed while circuit open: %v", err)
	}
	if mgr.IsCircuitOpen() {
		t.Fatal("expected manual start to clear circuit breaker")
	}
}

func TestOMLXUserStoppedPreemptsBackoffAndBlocksAutoStart(t *testing.T) {
	home := t.TempDir()
	cli := newFakeCLIPath(t, home)
	clk := newFakeClock(time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC))

	backoffStarted := make(chan struct{}, 1)
	var launches atomic.Int32
	mgr := NewOMLXManager(nil)
	defer mgr.Close()
	mgr.homeDir = func() (string, error) { return home, nil }
	mgr.detectInstall = func(string) string { return cli }
	mgr.nowFn = clk.Now
	mgr.jitterFn = func(d time.Duration) time.Duration { return d }
	mgr.afterFn = func(d time.Duration) <-chan time.Time {
		if d >= time.Second {
			select {
			case backoffStarted <- struct{}{}:
			default:
			}
		}
		return clk.After(d)
	}
	mgr.freePortFn = func(start int) (int, error) { return start, nil }
	mgr.healthyFn = func(context.Context, OMLXManagedConfig) bool { return false }
	mgr.startProcessFn = func(string, []string, *os.File) (managedProc, error) {
		launches.Add(1)
		return newFakeManagedProc(75001, true), nil
	}

	// Seed 1 prior attempt so EnsureRunning enters the 4s backoff sleep.
	mgr.stateMu.Lock()
	mgr.autoAttempts = []time.Time{clk.Now().Add(-5 * time.Second)}
	mgr.stateMu.Unlock()

	errCh := make(chan error, 1)
	go func() {
		_, err := mgr.EnsureRunning(t.Context())
		errCh <- err
	}()

	select {
	case <-backoffStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for EnsureRunning backoff")
	}

	// User clicks Stop while auto-recovery is sleeping in backoff -> must preempt immediately without launching!
	if err := mgr.StopManagedServer(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-errCh:
		if !errors.Is(err, ErrOMLXUserStopped) {
			t.Fatalf("preempted EnsureRunning err = %v, want ErrOMLXUserStopped", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("EnsureRunning did not exit promptly after StopManagedServer")
	}
	if launches.Load() != 0 {
		t.Fatalf("userStopped did not prevent launch: launches=%d", launches.Load())
	}

	// Subsequent EnsureRunning calls stay blocked until explicit manual Start.
	if _, err := mgr.EnsureRunning(t.Context()); !errors.Is(err, ErrOMLXUserStopped) {
		t.Fatalf("subsequent EnsureRunning err = %v, want ErrOMLXUserStopped", err)
	}
}

func TestOMLXTransientHealthFailureReChecksBeforeKill(t *testing.T) {
	home := t.TempDir()
	cli := newFakeCLIPath(t, home)
	proc := newFakeManagedProc(76001, true)
	var healthCalls atomic.Int32

	mgr := NewOMLXManager(nil)
	defer mgr.Close()
	mgr.homeDir = func() (string, error) { return home, nil }
	mgr.detectInstall = func(string) string { return cli }
	mgr.freePortFn = func(start int) (int, error) { return start, nil }
	mgr.startupPollPeriod = time.Millisecond
	mgr.healthRecheckDelay = time.Millisecond
	mgr.startProcessFn = func(string, []string, *os.File) (managedProc, error) { return proc, nil }
	mgr.healthyFn = func(context.Context, OMLXManagedConfig) bool {
		// 1st call during startup -> true; 2nd call during reuse -> false (transient); 3rd call recheck -> true!
		return healthCalls.Add(1) != 2
	}

	if _, err := mgr.StartManagedServer(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.StartManagedServer(t.Context()); err != nil {
		t.Fatalf("reuse after transient health failure failed: %v", err)
	}
	if len(proc.sentSignals()) != 0 {
		t.Fatalf("transient health failure killed live process: signals=%v", proc.sentSignals())
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOMLXTranscribeAndStreamRecoverOnceOnDialConnRefused(t *testing.T) {
	home := t.TempDir()
	cli := newFakeCLIPath(t, home)
	const recoveredPort = 19995

	var gotMu sync.Mutex
	var gotHost, gotAuth string
	var gotFileSize int
	var calls atomic.Int32
	var dialRefusedOnce atomic.Bool
	dialRefusedOnce.Store(true)

	inMemoryTransport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		n := calls.Add(1)
		if n == 1 && dialRefusedOnce.Load() {
			// Simulate ECONNREFUSED during dial before any bytes are sent.
			return nil, &net.OpError{
				Op:  "dial",
				Net: "tcp",
				Err: os.NewSyscallError("connect", syscall.ECONNREFUSED),
			}
		}
		if err := req.ParseMultipartForm(4 << 20); err != nil {
			return &http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("bad multipart"))}, nil
		}
		fileSize := 0
		if f, _, err := req.FormFile("file"); err == nil {
			raw, _ := io.ReadAll(f)
			fileSize = len(raw)
			_ = f.Close()
		}
		gotMu.Lock()
		gotHost = req.URL.Host
		gotAuth = req.Header.Get("Authorization")
		gotFileSize = fileSize
		gotMu.Unlock()
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"text":"recovered ok","language":"en"}`)),
		}, nil
	})
	client := &http.Client{Transport: inMemoryTransport}

	// Initial managed config points to a dead port and old key.
	mgr := NewOMLXManager(nil, WithHTTPClient(client))
	defer mgr.Close()
	mgr.homeDir = func() (string, error) { return home, nil }
	mgr.detectInstall = func(string) string { return cli }
	mgr.startupPollPeriod = time.Millisecond
	mgr.freePortFn = func(int) (int, error) { return recoveredPort, nil }
	mgr.healthyFn = func(context.Context, OMLXManagedConfig) bool { return true }

	initCfg := OMLXManagedConfig{
		Port:      19991,
		APIKey:    "old-managed-key-1111",
		ModelDir:  filepath.Join(home, ".omlx/models"),
		AutoStart: true,
	}
	if _, err := mgr.SaveManagedConfig(initCfg); err != nil {
		t.Fatal(err)
	}

	var startCount atomic.Int32
	mgr.startProcessFn = func(string, []string, *os.File) (managedProc, error) {
		startCount.Add(1)
		// Rotate port & API key to prove fresh endpoint and headers are re-resolved after recovery.
		_, _ = mgr.updateConfig(func(c *OMLXManagedConfig) {
			c.Port = recoveredPort
			c.APIKey = "new-managed-key-2222"
		})
		return newFakeManagedProc(78001, true), nil
	}

	engine := NewOMLX(nil, WithHTTPClient(client), WithOMLXManager(mgr))
	res, err := engine.Transcribe(t.Context(), testAudio(), domain.TranscribeOptions{
		Config: domain.STTConfig{
			Provider: domain.STTOMLX,
			OMLXMode: domain.OMLXModeManaged,
			Model:    "Qwen3-ASR-1.7B-4bit",
		},
	})
	if err != nil {
		t.Fatalf("expected ECONNREFUSED recovery to succeed, got: %v", err)
	}
	if res.Text != "recovered ok" {
		t.Fatalf("text = %q, want %q", res.Text, "recovered ok")
	}
	if startCount.Load() != 1 || calls.Load() != 2 {
		t.Fatalf("startCount=%d calls=%d, want 1 and 2", startCount.Load(), calls.Load())
	}
	gotMu.Lock()
	host1, auth1, size1 := gotHost, gotAuth, gotFileSize
	gotMu.Unlock()
	if host1 != fmt.Sprintf("127.0.0.1:%d", recoveredPort) {
		t.Fatalf("recovered host = %q, want 127.0.0.1:%d", host1, recoveredPort)
	}
	if auth1 != "Bearer new-managed-key-2222" {
		t.Fatalf("Authorization = %q, want Bearer new-managed-key-2222", auth1)
	}
	if size1 <= 44 {
		t.Fatalf("rebuilt multipart WAV too small: %d", size1)
	}

	// Verify StartStream also resolves updated port/key dynamically instead of pinning stale closure values.
	dialRefusedOnce.Store(false)
	calls.Store(0)
	gotMu.Lock()
	gotAuth = ""
	gotHost = ""
	gotMu.Unlock()
	streamEngine := NewOMLX(nil, WithHTTPClient(client), WithOMLXManager(mgr))
	streamEngine.streamInterval = 15 * time.Millisecond
	session, err := streamEngine.StartStream(t.Context(), domain.TranscribeOptions{
		Config: domain.STTConfig{Provider: domain.STTOMLX, OMLXMode: domain.OMLXModeManaged, Model: "Qwen3-ASR-1.7B-4bit"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Rotate port & key AFTER StartStream began; Finish must pick up the new port & key!
	if _, err := mgr.updateConfig(func(c *OMLXManagedConfig) {
		c.Port = 19996
		c.APIKey = "stream-rotated-key-3333"
	}); err != nil {
		t.Fatal(err)
	}
	pushOMLXAudio(t, session, 600, 0.05)
	fin, err := session.Finish(t.Context())
	if err != nil || fin.Text != "recovered ok" {
		t.Fatalf("stream finish = %+v %v", fin, err)
	}
	gotMu.Lock()
	host2, auth2 := gotHost, gotAuth
	gotMu.Unlock()
	if host2 != "127.0.0.1:19996" || auth2 != "Bearer stream-rotated-key-3333" {
		t.Fatalf("stream used stale endpoint/auth: host=%q auth=%q", host2, auth2)
	}
}

func TestOMLXNoReplayOnNonDialErrorsAndFastFailOnCircuitOpen(t *testing.T) {
	home := t.TempDir()
	cli := newFakeCLIPath(t, home)

	newTestMgr := func() (*OMLXManager, *atomic.Int32) {
		var starts atomic.Int32
		mgr := NewOMLXManager(nil)
		t.Cleanup(mgr.Close)
		mgr.homeDir = func() (string, error) { return home, nil }
		mgr.detectInstall = func(string) string { return cli }
		mgr.startupPollPeriod = time.Millisecond
		mgr.healthyFn = func(context.Context, OMLXManagedConfig) bool { return true }
		mgr.startProcessFn = func(string, []string, *os.File) (managedProc, error) {
			starts.Add(1)
			return newFakeManagedProc(79001, true), nil
		}
		_, _ = mgr.SaveManagedConfig(OMLXManagedConfig{Port: 19992, APIKey: "k-1234", ModelDir: filepath.Join(home, ".omlx/models"), AutoStart: true})
		return mgr, &starts
	}

	t.Run("HTTP 500 does not replay", func(t *testing.T) {
		mgr, starts := newTestMgr()
		var calls atomic.Int32
		client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			calls.Add(1)
			return &http.Response{StatusCode: 500, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"detail":"boom"}`))}, nil
		})}
		engine := NewOMLX(nil, WithHTTPClient(client), WithOMLXManager(mgr))
		if _, err := engine.Transcribe(t.Context(), testAudio(), domain.TranscribeOptions{
			Config: domain.STTConfig{Provider: domain.STTOMLX, OMLXMode: domain.OMLXModeManaged},
		}); err == nil {
			t.Fatal("expected HTTP 500 error")
		}
		if calls.Load() != 1 || starts.Load() != 0 {
			t.Fatalf("HTTP 500 replayed: calls=%d starts=%d", calls.Load(), starts.Load())
		}
	})

	t.Run("deadline exceeded does not replay", func(t *testing.T) {
		mgr, starts := newTestMgr()
		var calls atomic.Int32
		client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			calls.Add(1)
			return nil, context.DeadlineExceeded
		})}
		engine := NewOMLX(nil, WithHTTPClient(client), WithOMLXManager(mgr))
		if _, err := engine.Transcribe(t.Context(), testAudio(), domain.TranscribeOptions{
			Config: domain.STTConfig{Provider: domain.STTOMLX, OMLXMode: domain.OMLXModeManaged},
		}); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want DeadlineExceeded", err)
		}
		if calls.Load() != 1 || starts.Load() != 0 {
			t.Fatalf("timeout replayed: calls=%d starts=%d", calls.Load(), starts.Load())
		}
	})

	t.Run("non-dial read error does not replay", func(t *testing.T) {
		mgr, starts := newTestMgr()
		var calls atomic.Int32
		client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			calls.Add(1)
			return nil, &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}
		})}
		engine := NewOMLX(nil, WithHTTPClient(client), WithOMLXManager(mgr))
		if _, err := engine.Transcribe(t.Context(), testAudio(), domain.TranscribeOptions{
			Config: domain.STTConfig{Provider: domain.STTOMLX, OMLXMode: domain.OMLXModeManaged},
		}); err == nil {
			t.Fatal("expected read error")
		}
		if calls.Load() != 1 || starts.Load() != 0 {
			t.Fatalf("post-send read error replayed: calls=%d starts=%d", calls.Load(), starts.Load())
		}
	})

	t.Run("external mode ECONNREFUSED does not trigger managed recovery", func(t *testing.T) {
		mgr, starts := newTestMgr()
		var calls atomic.Int32
		client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			calls.Add(1)
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
		})}
		engine := NewOMLX(nil, WithHTTPClient(client), WithOMLXManager(mgr))
		if _, err := engine.Transcribe(t.Context(), testAudio(), domain.TranscribeOptions{
			Config: domain.STTConfig{Provider: domain.STTOMLX, OMLXMode: domain.OMLXModeExternal, BaseURL: "http://127.0.0.1:8000/v1"},
		}); err == nil {
			t.Fatal("expected error")
		}
		if calls.Load() != 1 || starts.Load() != 0 {
			t.Fatalf("external mode triggered managed recovery: calls=%d starts=%d", calls.Load(), starts.Load())
		}
	})

	t.Run("circuit open fails fast on ECONNREFUSED", func(t *testing.T) {
		mgr, starts := newTestMgr()
		now := time.Now()
		mgr.stateMu.Lock()
		mgr.autoAttempts = []time.Time{now.Add(-3 * time.Minute), now.Add(-2 * time.Minute), now.Add(-1 * time.Minute)}
		mgr.circuitTripped = true
		mgr.stateMu.Unlock()

		var calls atomic.Int32
		client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			calls.Add(1)
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
		})}
		engine := NewOMLX(nil, WithHTTPClient(client), WithOMLXManager(mgr))
		_, err := engine.Transcribe(t.Context(), testAudio(), domain.TranscribeOptions{
			Config: domain.STTConfig{Provider: domain.STTOMLX, OMLXMode: domain.OMLXModeManaged},
		})
		if !errors.Is(err, ErrOMLXCircuitOpen) {
			t.Fatalf("err = %v, want ErrOMLXCircuitOpen", err)
		}
		if calls.Load() != 1 || starts.Load() != 0 {
			t.Fatalf("circuit open did not fail fast: calls=%d starts=%d", calls.Load(), starts.Load())
		}
	})
}
