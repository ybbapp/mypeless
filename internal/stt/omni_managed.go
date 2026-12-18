package stt

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	mathrand "math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ybbapp/mypeless/internal/buildinfo"
)

const (
	DefaultOmniStartTimeout = 180 * time.Second
	DefaultOmniIdleTimeout  = 10 * time.Minute
	DefaultOmniStallTimeout = 15 * time.Second

	omniShutdownGrace       = 5 * time.Second
	omniTerminateGrace      = 3 * time.Second
	omniAutoRetryWindow     = 5 * time.Minute
	omniAutoRetryMaxAttempt = 3
	omniStderrTailLimit     = 2048
)

var (
	ErrOmniClosed        = errors.New("sglang-omni: manager closed")
	ErrOmniUserStopped   = errors.New("sglang-omni: server stopped by user")
	ErrOmniNotNeeded     = errors.New("sglang-omni: managed server not active")
	ErrOmniCircuitOpen   = errors.New("sglang-omni: auto-recovery paused after 3 attempts in 5 minutes; check logs or restart manually")
	ErrOmniNotInstalled  = errors.New("sglang-omni: runtime or model is not installed")
	ErrOmniStartFailed   = errors.New("sglang-omni: server failed to start")
)

var omniAutoBackoffSchedule = [...]time.Duration{
	1 * time.Second,
	4 * time.Second,
	16 * time.Second,
}

type omniStopReason string

const (
	omniStopNone            omniStopReason = ""
	omniStopUser            omniStopReason = "user_stop"
	omniStopClose           omniStopReason = "manager_close"
	omniStopRestart         omniStopReason = "user_restart"
	omniStopModelSwitch     omniStopReason = "model_switch"
	omniStopIdle            omniStopReason = "idle_unload"
	omniStopStall           omniStopReason = "stall_reset"
	omniStopStartupRollback omniStopReason = "startup_rollback"
)

// OmniState describes the managed qwen3_asr_server lifecycle state.
type OmniState string

const (
	OmniStateStopped      OmniState = "stopped"
	OmniStateIdleUnloaded OmniState = "idle_unloaded"
	OmniStateStarting     OmniState = "starting"
	OmniStateRunning      OmniState = "running"
	OmniStateRecovering   OmniState = "recovering"
	OmniStateCircuitOpen  OmniState = "circuit_open"
	OmniStateClosed       OmniState = "closed"
)

// OmniEndpoint describes a running supervised server instance.
type OmniEndpoint struct {
	Host    string
	Port    int
	ModelID string
	Model   string // server-reported model_name
	PID     int
	Gen     uint64
}

func (e OmniEndpoint) BaseURL() string {
	host := e.Host
	if host == "" {
		host = "127.0.0.1"
	}
	return fmt.Sprintf("http://%s:%d", host, e.Port)
}

// OmniStatus is an immutable lifecycle snapshot for UI display and diagnostics.
type OmniStatus struct {
	Revision       uint64        `json:"revision"`
	State          OmniState     `json:"state"`
	Running        bool          `json:"running"`
	ModelID        string        `json:"modelId,omitempty"`
	Host           string        `json:"host,omitempty"`
	Port           int           `json:"port,omitempty"`
	PID            int           `json:"pid,omitempty"`
	Generation     uint64        `json:"generation,omitempty"`
	RestartCount   int           `json:"restartCount"`
	AutoAttempts   int           `json:"autoAttempts"`
	CircuitOpen    bool          `json:"circuitOpen"`
	Recovering     bool          `json:"recovering"`
	LastExitReason string        `json:"lastExitReason,omitempty"`
	LastError      string        `json:"lastError,omitempty"`
	LogPath        string        `json:"logPath,omitempty"`
	IdleTimeout    time.Duration `json:"idleTimeout"`
}

// OmniManagerOption configures an OmniManager.
type OmniManagerOption func(*OmniManager)

// WithOmniManagerHome overrides the home directory used by OmniManager.
func WithOmniManagerHome(fn func() (string, error)) OmniManagerOption {
	return func(m *OmniManager) { m.homeDir = fn }
}

// WithOmniManagerInstaller attaches a shared OmniInstaller to OmniManager.
func WithOmniManagerInstaller(inst *OmniInstaller) OmniManagerOption {
	return func(m *OmniManager) { m.installer = inst }
}

// WithOmniStartTimeout overrides the ready wait timeout (default 180s).
func WithOmniStartTimeout(d time.Duration) OmniManagerOption {
	return func(m *OmniManager) { m.startTimeout = d }
}

// WithOmniIdleTimeout overrides the idle unload timeout (default 10m; <0 disables).
func WithOmniIdleTimeout(d time.Duration) OmniManagerOption {
	return func(m *OmniManager) { m.idleTimeout = d }
}

// WithOmniStallTimeout overrides the SSE stall timeout (default 15s).
func WithOmniStallTimeout(d time.Duration) OmniManagerOption {
	return func(m *OmniManager) { m.stallTimeout = d }
}

// WithOmniLogger overrides structured lifecycle logging.
func WithOmniLogger(fn func(format string, args ...any)) OmniManagerOption {
	return func(m *OmniManager) { m.logf = fn }
}

// WithOmniAutoRestartEnabled controls background auto-recovery after unexpected exits.
// Defaults to true.
func WithOmniAutoRestartEnabled(enabled bool) OmniManagerOption {
	return func(m *OmniManager) { m.autoRecover = enabled }
}

// omniStderrTail retains at most limit bytes of the most recent stderr lines.
type omniStderrTail struct {
	mu    sync.Mutex
	limit int
	lines []string
	size  int
}

func (t *omniStderrTail) add(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.limit <= 0 {
		t.limit = omniStderrTailLimit
	}
	t.lines = append(t.lines, line)
	t.size += len(line) + 1
	for t.size > t.limit && len(t.lines) > 1 {
		t.size -= len(t.lines[0]) + 1
		t.lines = t.lines[1:]
	}
	if len(t.lines) == 1 && len(t.lines[0]) > t.limit {
		t.lines[0] = t.lines[0][len(t.lines[0])-t.limit:]
		t.size = len(t.lines[0]) + 1
	}
}

func (t *omniStderrTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.lines) == 0 {
		return "(no stderr)"
	}
	return strings.Join(t.lines, " | ")
}

type omniReadyEvent struct {
	Event  string `json:"event"`
	Host   string `json:"host"`
	Port   int    `json:"port"`
	Model  string `json:"model_name"`
	PID    int    `json:"server_pid"`
	Reason string `json:"reason"`
}

type omniRun struct {
	pid        int
	gen        uint64
	instanceID string
	channel    string
	managedDir string
	modelID    string
	startedAt  time.Time
	cmd        *exec.Cmd
	stdin      io.WriteCloser // strongly held until stop() / Close()
	tail       *omniStderrTail
	done       chan struct{}
	readyCh    chan omniReadyEvent

	mu           sync.Mutex
	ep           OmniEndpoint
	ready        bool
	starting     bool
	stopReason   omniStopReason
	stdinClosed  bool
	exited       bool
	exitCode     int
	exitKnown    bool
	signaled     bool
	signal       syscall.Signal
	exitErr      error
	processStart string
}

func (r *omniRun) setStopReason(reason omniStopReason) {
	r.mu.Lock()
	if r.stopReason == omniStopNone {
		r.stopReason = reason
	}
	r.mu.Unlock()
}

func (r *omniRun) writeShutdownAndCloseStdin() {
	r.mu.Lock()
	if r.stdinClosed || r.stdin == nil {
		r.mu.Unlock()
		return
	}
	r.stdinClosed = true
	w := r.stdin
	r.stdin = nil
	r.mu.Unlock()
	_, _ = io.WriteString(w, "{\"command\":\"shutdown\"}\n")
	_ = w.Close()
}

func (r *omniRun) closeStdinOnly() {
	r.mu.Lock()
	if r.stdinClosed || r.stdin == nil {
		r.mu.Unlock()
		return
	}
	r.stdinClosed = true
	w := r.stdin
	r.stdin = nil
	r.mu.Unlock()
	_ = w.Close()
}

func (r *omniRun) isAlive() bool {
	select {
	case <-r.done:
		return false
	default:
		return true
	}
}

func (r *omniRun) endpoint() OmniEndpoint {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ep
}

func (r *omniRun) markReady(ep OmniEndpoint) {
	r.mu.Lock()
	r.ep = ep
	r.ready = true
	r.starting = false
	r.mu.Unlock()
}

func (r *omniRun) exitMeta() (stopReason omniStopReason, starting bool, code int, known, signaled bool, sig syscall.Signal) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stopReason, r.starting, r.exitCode, r.exitKnown, r.signaled, r.signal
}

type omniLease struct {
	mgr  *OmniManager
	run  *omniRun
	ep   OmniEndpoint
	once sync.Once
}

func (l *omniLease) Endpoint() OmniEndpoint { return l.ep }

func (l *omniLease) Release() {
	if l == nil || l.mgr == nil {
		return
	}
	l.once.Do(func() { l.mgr.releaseLease(l.run) })
}

type omniEnsureFlight struct {
	done    chan struct{}
	modelID string
	ep      OmniEndpoint
	err     error
}

type omniCacheProbeEntry struct {
	modTime time.Time
	size    int64
	ok      bool
}

// OmniManager supervises a single local qwen3_asr_server child process in
// --supervised mode with strict ownership, single-flight startup, circuit
// breaking, idle unloading, stall kill-and-reset, and orderly shutdown.
type OmniManager struct {
	homeDir        func() (string, error)
	installer      *OmniInstaller
	startTimeout   time.Duration
	idleTimeout    time.Duration
	stallTimeout   time.Duration
	autoRecover    bool
	logf           func(format string, args ...any)
	nowFn          func() time.Time
	afterFn        func(d time.Duration) <-chan time.Time
	jitterFn       func(d time.Duration) time.Duration
	shutdownGrace  time.Duration
	terminateGrace time.Duration
	killWait       time.Duration

	lifetime context.Context
	cancel   context.CancelFunc

	processMu sync.Mutex // serializes spawn/stop/switch

	stateMu        sync.Mutex
	closed         bool
	userStopped    bool
	idleUnloaded   bool
	starting       bool
	recovering     bool
	circuitTripped bool
	autoAttempts   []time.Time
	restartCount   int
	lastExitReason string
	lastError      string
	nextGen        uint64
	intentGen      uint64
	eventRev       uint64
	activeRun      *omniRun
	activeLeases   int
	idleTimer      *time.Timer
	inflight       *omniEnsureFlight
	recoveryCancel context.CancelFunc
	managedNeeded  func() bool
	subscribers    map[chan OmniStatus]struct{}

	teardownMu      sync.Mutex
	teardownQueue   []*omniRun
	teardownRunning bool

	cacheProbeMu sync.Mutex
	cacheProbe   map[string]omniCacheProbeEntry
}

// NewOmniManager creates a managed sglang-omni server supervisor.
func NewOmniManager(opts ...OmniManagerOption) *OmniManager {
	lifetime, cancel := context.WithCancel(context.Background())
	m := &OmniManager{
		homeDir:        os.UserHomeDir,
		startTimeout:   DefaultOmniStartTimeout,
		idleTimeout:    DefaultOmniIdleTimeout,
		stallTimeout:   DefaultOmniStallTimeout,
		autoRecover:    true,
		shutdownGrace:  omniShutdownGrace,
		terminateGrace: omniTerminateGrace,
		killWait:       2 * time.Second,
		lifetime:       lifetime,
		cancel:         cancel,
		cacheProbe:     make(map[string]omniCacheProbeEntry),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	if m.installer == nil {
		m.installer = NewOmniInstaller(WithOmniInstallerHome(m.homeDir))
	}
	if m.startTimeout <= 0 {
		m.startTimeout = DefaultOmniStartTimeout
	}
	if m.idleTimeout == 0 {
		m.idleTimeout = m.installer.Config().EffectiveIdleTimeout()
	}
	if m.stallTimeout <= 0 {
		m.stallTimeout = DefaultOmniStallTimeout
	}
	if m.shutdownGrace <= 0 {
		m.shutdownGrace = omniShutdownGrace
	}
	if m.terminateGrace <= 0 {
		m.terminateGrace = omniTerminateGrace
	}
	if m.killWait <= 0 {
		m.killWait = 2 * time.Second
	}
	return m
}

// Installer returns the associated OmniInstaller.
func (m *OmniManager) Installer() *OmniInstaller { return m.installer }

// StallTimeout returns the configured SSE silence watchdog duration.
func (m *OmniManager) StallTimeout() time.Duration {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.stallTimeout
}

// IdleTimeout returns the configured idle unload duration (<0 means disabled).
func (m *OmniManager) IdleTimeout() time.Duration {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.idleTimeout
}

// SetIdleTimeout updates the idle unload timeout and rearms any active idle timer.
// Passing 0 restores DefaultOmniIdleTimeout; passing a negative duration disables unloading.
func (m *OmniManager) SetIdleTimeout(d time.Duration) {
	if d == 0 {
		d = DefaultOmniIdleTimeout
	}
	m.stateMu.Lock()
	m.idleTimeout = d
	if m.activeRun != nil && m.activeRun.isAlive() && m.activeLeases == 0 {
		m.armIdleTimerLocked(m.activeRun)
	} else if d < 0 && m.idleTimer != nil {
		m.idleTimer.Stop()
		m.idleTimer = nil
	}
	m.stateMu.Unlock()
	m.publishStatus()
}

// SetManagedNeeded registers a predicate indicating whether managed sglang-omni
// is currently selected by active settings.
func (m *OmniManager) SetManagedNeeded(fn func() bool) {
	m.stateMu.Lock()
	m.managedNeeded = fn
	m.stateMu.Unlock()
}

func (m *OmniManager) isManagedNeededLocked() bool {
	if m.managedNeeded == nil {
		return true
	}
	return m.managedNeeded()
}

func (m *OmniManager) home() string {
	fn := m.homeDir
	if fn == nil {
		fn = os.UserHomeDir
	}
	home, err := fn()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(home)
}

// ManagedLogPath returns the channel-isolated lifecycle log file path.
func (m *OmniManager) ManagedLogPath() string {
	home := m.home()
	if home == "" {
		return ""
	}
	return filepath.Join(buildinfo.DefaultOmniDir(home), "logs", "sglang-omni.log")
}

func (m *OmniManager) now() time.Time {
	if m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now()
}

func (m *OmniManager) after(d time.Duration) <-chan time.Time {
	if m.afterFn != nil {
		return m.afterFn(d)
	}
	return time.After(d)
}

func (m *OmniManager) applyJitter(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	if m.jitterFn != nil {
		return m.jitterFn(d)
	}
	extra := time.Duration(mathrand.Int64N(int64(d/5) + 1))
	return d + extra
}

func (m *OmniManager) logEvent(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	if m.logf != nil {
		m.logf("%s", line)
	} else {
		log.Print(line)
	}
	home := m.home()
	if home == "" || checkOmniManagedDir(home) != nil {
		return
	}
	logPath := m.ManagedLogPath()
	if logPath == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(f, "%s %s\n", m.now().UTC().Format(time.RFC3339Nano), line)
	_ = f.Close()
}

// filterOmniEnv strips dynamic loader overrides (DYLD_*, __XPC_DYLD_*) before
// spawning the Developer ID signed child binary.
func filterOmniEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if strings.HasPrefix(kv, "DYLD_") || strings.HasPrefix(kv, "__XPC_DYLD_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func (m *OmniManager) probeCacheLimit(binaryPath string) bool {
	fi, err := os.Stat(binaryPath)
	if err != nil {
		return false
	}
	m.cacheProbeMu.Lock()
	if cached, ok := m.cacheProbe[binaryPath]; ok && cached.size == fi.Size() && cached.modTime.Equal(fi.ModTime()) {
		m.cacheProbeMu.Unlock()
		return cached.ok
	}
	m.cacheProbeMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binaryPath, "--model-kind", "qwen3_asr", "--model-directory", os.DevNull, "--cache-limit-mb", "-2")
	cmd.Env = filterOmniEnv(os.Environ())
	out, _ := cmd.CombinedOutput()
	supported := strings.Contains(string(out), "--cache-limit-mb must")

	m.cacheProbeMu.Lock()
	m.cacheProbe[binaryPath] = omniCacheProbeEntry{modTime: fi.ModTime(), size: fi.Size(), ok: supported}
	m.cacheProbeMu.Unlock()
	return supported
}

func (m *OmniManager) pruneAutoAttemptsLocked(now time.Time) {
	cutoff := now.Add(-omniAutoRetryWindow)
	keep := m.autoAttempts[:0]
	for _, ts := range m.autoAttempts {
		if ts.After(cutoff) {
			keep = append(keep, ts)
		}
	}
	m.autoAttempts = keep
	if len(m.autoAttempts) < omniAutoRetryMaxAttempt {
		m.circuitTripped = false
	}
}

// Status returns a snapshot of the managed server's state.
func (m *OmniManager) Status() OmniStatus {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.statusLocked()
}

func (m *OmniManager) statusLocked() OmniStatus {
	m.pruneAutoAttemptsLocked(m.now())
	st := OmniStatus{
		Revision:       m.eventRev,
		State:          OmniStateStopped,
		RestartCount:   m.restartCount,
		AutoAttempts:   len(m.autoAttempts),
		CircuitOpen:    m.circuitTripped && len(m.autoAttempts) >= omniAutoRetryMaxAttempt,
		Recovering:     m.recovering,
		LastExitReason: m.lastExitReason,
		LastError:      m.lastError,
		LogPath:        m.ManagedLogPath(),
		IdleTimeout:    m.idleTimeout,
	}
	if m.activeRun != nil && m.activeRun.isAlive() {
		ep := m.activeRun.endpoint()
		st.ModelID = m.activeRun.modelID
		st.PID = m.activeRun.pid
		st.Generation = m.activeRun.gen
		st.Host = ep.Host
		st.Port = ep.Port
		if ep.Port > 0 {
			st.Running = true
			st.State = OmniStateRunning
		} else {
			st.State = OmniStateStarting
		}
	}
	switch {
	case m.closed:
		st.State = OmniStateClosed
		st.Running = false
	case st.Running:
		st.State = OmniStateRunning
	case st.CircuitOpen:
		st.State = OmniStateCircuitOpen
	case m.starting:
		st.State = OmniStateStarting
	case m.recovering:
		st.State = OmniStateRecovering
	case m.idleUnloaded:
		st.State = OmniStateIdleUnloaded
	}
	return st
}

// SubscribeStatus emits lifecycle updates whenever the manager state changes.
func (m *OmniManager) SubscribeStatus(ctx context.Context) <-chan OmniStatus {
	ch := make(chan OmniStatus, 1)
	m.stateMu.Lock()
	if m.closed {
		m.stateMu.Unlock()
		close(ch)
		return ch
	}
	if m.subscribers == nil {
		m.subscribers = make(map[chan OmniStatus]struct{})
	}
	m.subscribers[ch] = struct{}{}
	m.stateMu.Unlock()
	go func() {
		select {
		case <-ctx.Done():
		case <-m.lifetime.Done():
		}
		m.stateMu.Lock()
		if _, ok := m.subscribers[ch]; ok {
			delete(m.subscribers, ch)
			close(ch)
		}
		m.stateMu.Unlock()
	}()
	return ch
}

func (m *OmniManager) publishStatus() {
	m.stateMu.Lock()
	m.eventRev++
	st := m.statusLocked()
	subs := make([]chan OmniStatus, 0, len(m.subscribers))
	for ch := range m.subscribers {
		subs = append(subs, ch)
	}
	m.stateMu.Unlock()
	for _, ch := range subs {
		m.deliverStatus(ch, st)
	}
}

func (m *OmniManager) deliverStatus(ch chan OmniStatus, st OmniStatus) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	if _, ok := m.subscribers[ch]; !ok {
		return
	}
	select {
	case ch <- st:
	default:
		select {
		case <-ch:
		default:
		}
		select {
		case ch <- st:
		default:
		}
	}
}

// CancelAutoRecovery cancels any pending backoff wait or in-flight recovery.
func (m *OmniManager) CancelAutoRecovery() {
	m.stateMu.Lock()
	m.intentGen++
	cancel := m.recoveryCancel
	m.stateMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// ResetCircuit clears the auto-recovery circuit breaker and user-stopped flag.
func (m *OmniManager) ResetCircuit() {
	m.stateMu.Lock()
	m.userStopped = false
	m.circuitTripped = false
	m.autoAttempts = nil
	m.lastError = ""
	m.stateMu.Unlock()
	m.publishStatus()
}

// Warm starts modelID in the background so idle-unloaded cold start overlaps with speech.
func (m *OmniManager) Warm(ctx context.Context, modelID string) {
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		wctx, cancel := context.WithTimeout(ctx, m.startTimeout+5*time.Second)
		defer cancel()
		if _, err := m.EnsureRunning(wctx, modelID); err != nil &&
			!errors.Is(err, ErrOmniClosed) &&
			!errors.Is(err, ErrOmniUserStopped) &&
			!errors.Is(err, ErrOmniNotNeeded) {
			m.logEvent("sglang-omni warm failed: model=%s err=%v", modelID, err)
		}
	}()
}

// EnsureRunning performs single-flight startup (or switch/recovery) for modelID.
func (m *OmniManager) EnsureRunning(ctx context.Context, modelID string) (OmniEndpoint, error) {
	lease, err := m.acquire(ctx, modelID, false)
	if err != nil {
		return OmniEndpoint{}, err
	}
	ep := lease.Endpoint()
	lease.Release()
	return ep, nil
}

// acquire guarantees the requested model is running and increments its active
// lease count so IdleTimeout never tears down the server mid-request.
func (m *OmniManager) acquire(ctx context.Context, modelID string, useInitialBackoff bool) (*omniLease, error) {
	modelID = m.normalizeModelID(modelID)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		m.stateMu.Lock()
		if m.closed {
			m.stateMu.Unlock()
			return nil, ErrOmniClosed
		}
		if m.userStopped {
			m.stateMu.Unlock()
			return nil, ErrOmniUserStopped
		}
		if !m.isManagedNeededLocked() {
			m.stateMu.Unlock()
			return nil, ErrOmniNotNeeded
		}
		if run := m.activeRun; run != nil && run.isAlive() {
			ep := run.endpoint()
			if ep.Port > 0 && strings.EqualFold(run.modelID, modelID) {
				m.activeLeases++
				if m.idleTimer != nil {
					m.idleTimer.Stop()
					m.idleTimer = nil
				}
				m.stateMu.Unlock()
				return &omniLease{mgr: m, run: run, ep: ep}, nil
			}
		}
		if existing := m.inflight; existing != nil && strings.EqualFold(existing.modelID, modelID) {
			m.stateMu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-existing.done:
				if existing.err != nil {
					return nil, existing.err
				}
				continue
			}
		}
		if existing := m.inflight; existing != nil {
			m.stateMu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-existing.done:
				continue
			}
		}

		flight := &omniEnsureFlight{done: make(chan struct{}), modelID: modelID}
		flightCtx, flightCancel := context.WithTimeout(m.lifetime, m.startTimeout+30*time.Second)
		recCtx, recCancel := context.WithCancel(flightCtx)
		m.inflight = flight
		m.recoveryCancel = recCancel
		capturedIntent := m.intentGen
		m.stateMu.Unlock()

		go func() {
			defer func() {
				recCancel()
				flightCancel()
				m.stateMu.Lock()
				if m.inflight == flight {
					m.inflight = nil
					m.recoveryCancel = nil
				}
				m.starting = false
				m.recovering = false
				m.stateMu.Unlock()
				close(flight.done)
				m.publishStatus()
			}()
			flight.ep, flight.err = m.executeEnsure(recCtx, modelID, capturedIntent, useInitialBackoff)
		}()

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-flight.done:
			if flight.err != nil {
				return nil, flight.err
			}
			useInitialBackoff = false
		}
	}
}

func (m *OmniManager) releaseLease(run *omniRun) {
	if run == nil {
		return
	}
	m.stateMu.Lock()
	if m.activeRun != run {
		m.stateMu.Unlock()
		return
	}
	if m.activeLeases > 0 {
		m.activeLeases--
	}
	if m.activeLeases == 0 && run.isAlive() && !m.closed {
		m.armIdleTimerLocked(run)
	}
	m.stateMu.Unlock()
}

func (m *OmniManager) armIdleTimerLocked(run *omniRun) {
	if m.idleTimer != nil {
		m.idleTimer.Stop()
		m.idleTimer = nil
	}
	d := m.idleTimeout
	if d < 0 {
		return
	}
	if d == 0 {
		d = DefaultOmniIdleTimeout
	}
	m.idleTimer = time.AfterFunc(d, func() {
		m.onIdleTimeout(run, d)
	})
}

func (m *OmniManager) onIdleTimeout(run *omniRun, d time.Duration) {
	m.processMu.Lock()
	m.stateMu.Lock()
	if m.closed || m.activeRun != run || m.activeLeases > 0 || !run.isAlive() {
		m.stateMu.Unlock()
		m.processMu.Unlock()
		return
	}
	m.idleTimer = nil
	m.idleUnloaded = true
	m.autoAttempts = nil
	m.circuitTripped = false
	m.stateMu.Unlock()

	m.logEvent("sglang-omni idle unload: pid=%d channel=%s gen=%d model=%s idle=%s",
		run.pid, run.channel, run.gen, run.modelID, d.Round(time.Millisecond))
	_ = m.stopRunLocked(context.Background(), run, omniStopIdle)
	m.processMu.Unlock()
	m.publishStatus()
}

func (m *OmniManager) normalizeModelID(modelID string) string {
	if spec, ok := LookupOmniModel(modelID); ok {
		return spec.ID
	}
	if strings.TrimSpace(modelID) == "" {
		return m.installer.RecommendedModel()
	}
	return strings.TrimSpace(modelID)
}

func (m *OmniManager) checkAutoIntentLocked(capturedIntent uint64) error {
	if m.closed {
		return ErrOmniClosed
	}
	if m.userStopped {
		return ErrOmniUserStopped
	}
	if !m.isManagedNeededLocked() {
		return ErrOmniNotNeeded
	}
	if m.intentGen != capturedIntent {
		return context.Canceled
	}
	return nil
}

func (m *OmniManager) executeEnsure(ctx context.Context, modelID string, capturedIntent uint64, useInitialBackoff bool) (OmniEndpoint, error) {
	// Fast path: already serving this exact model.
	m.stateMu.Lock()
	if run := m.activeRun; run != nil && run.isAlive() {
		ep := run.endpoint()
		if ep.Port > 0 && strings.EqualFold(run.modelID, modelID) {
			m.stateMu.Unlock()
			return ep, nil
		}
	}
	if err := m.checkAutoIntentLocked(capturedIntent); err != nil {
		m.stateMu.Unlock()
		return OmniEndpoint{}, err
	}
	now := m.now()
	m.pruneAutoAttemptsLocked(now)
	if len(m.autoAttempts) >= omniAutoRetryMaxAttempt {
		m.circuitTripped = true
		m.lastError = ErrOmniCircuitOpen.Error()
		m.stateMu.Unlock()
		m.publishStatus()
		return OmniEndpoint{}, ErrOmniCircuitOpen
	}
	attemptIdx := len(m.autoAttempts)
	var delay time.Duration
	if (useInitialBackoff || attemptIdx > 0) && !m.idleUnloaded {
		idx := min(attemptIdx, len(omniAutoBackoffSchedule)-1)
		delay = m.applyJitter(omniAutoBackoffSchedule[idx])
		m.recovering = true
	} else {
		m.starting = true
	}
	m.stateMu.Unlock()
	m.publishStatus()

	if delay > 0 {
		select {
		case <-ctx.Done():
			m.stateMu.Lock()
			reasonErr := m.checkAutoIntentLocked(capturedIntent)
			m.stateMu.Unlock()
			if reasonErr != nil {
				return OmniEndpoint{}, reasonErr
			}
			return OmniEndpoint{}, ctx.Err()
		case <-m.after(delay):
		}
	}

	m.processMu.Lock()
	defer m.processMu.Unlock()

	if run := m.currentActiveRun(); run != nil {
		ep := run.endpoint()
		if ep.Port > 0 && strings.EqualFold(run.modelID, modelID) {
			return ep, nil
		}
		// Drain/stop previous model before starting the new one so we never hold two models in RAM.
		_ = m.stopRunLocked(context.Background(), run, omniStopModelSwitch)
	}

	m.stateMu.Lock()
	if err := m.checkAutoIntentLocked(capturedIntent); err != nil {
		m.stateMu.Unlock()
		return OmniEndpoint{}, err
	}
	now = m.now()
	m.pruneAutoAttemptsLocked(now)
	if len(m.autoAttempts) >= omniAutoRetryMaxAttempt {
		m.circuitTripped = true
		m.lastError = ErrOmniCircuitOpen.Error()
		m.stateMu.Unlock()
		m.publishStatus()
		return OmniEndpoint{}, ErrOmniCircuitOpen
	}
	// Record attempt right before launch; only clear on manual restart or window expiry.
	m.autoAttempts = append(m.autoAttempts, now)
	m.starting = true
	m.idleUnloaded = false
	m.stateMu.Unlock()
	m.publishStatus()

	ep, err := m.startLocked(ctx, modelID)
	if err != nil {
		m.stateMu.Lock()
		m.lastError = err.Error()
		m.stateMu.Unlock()
		return OmniEndpoint{}, err
	}
	m.stateMu.Lock()
	m.lastError = ""
	m.circuitTripped = false
	m.stateMu.Unlock()
	return ep, nil
}

// Restart stops any running server and starts modelID cleanly, resetting the circuit breaker.
func (m *OmniManager) Restart(ctx context.Context, modelID string) (OmniEndpoint, error) {
	modelID = m.normalizeModelID(modelID)
	m.stateMu.Lock()
	if m.closed {
		m.stateMu.Unlock()
		return OmniEndpoint{}, ErrOmniClosed
	}
	m.userStopped = false
	m.circuitTripped = false
	m.autoAttempts = nil
	m.lastError = ""
	m.idleUnloaded = false
	m.intentGen++
	cancel := m.recoveryCancel
	m.stateMu.Unlock()
	if cancel != nil {
		cancel()
	}

	m.processMu.Lock()
	if run := m.currentActiveRun(); run != nil {
		_ = m.stopRunLocked(ctx, run, omniStopRestart)
	}
	ep, err := m.startLocked(ctx, modelID)
	m.processMu.Unlock()
	if err == nil {
		m.stateMu.Lock()
		m.autoAttempts = nil
		m.circuitTripped = false
		m.lastError = ""
		m.stateMu.Unlock()
	}
	m.publishStatus()
	return ep, err
}

// Stop gracefully stops the active owned server and prevents automatic restarts
// until Restart or ResetCircuit is called.
func (m *OmniManager) Stop(ctx context.Context) error {
	m.stateMu.Lock()
	m.userStopped = true
	m.intentGen++
	cancel := m.recoveryCancel
	if m.idleTimer != nil {
		m.idleTimer.Stop()
		m.idleTimer = nil
	}
	m.stateMu.Unlock()
	if cancel != nil {
		cancel()
	}

	m.processMu.Lock()
	var err error
	if run := m.currentActiveRun(); run != nil {
		err = m.stopRunLocked(ctx, run, omniStopUser)
	}
	m.processMu.Unlock()
	m.publishStatus()
	return err
}

// KillAndReset forcefully terminates the active owned server matching pid
// (e.g. after a 15s SSE stall watchdog timeout) so the next request relaunches cleanly.
func (m *OmniManager) KillAndReset(pid int, reason string) error {
	m.stateMu.Lock()
	run := m.activeRun
	if run == nil || (pid > 0 && run.pid != pid) || !run.isAlive() {
		m.stateMu.Unlock()
		return nil
	}
	run.setStopReason(omniStopStall)
	m.lastExitReason = fmt.Sprintf("%s:%s", omniStopStall, reason)
	m.stateMu.Unlock()

	m.logEvent("sglang-omni stall kill: pid=%d channel=%s gen=%d reason=%s",
		run.pid, run.channel, run.gen, reason)

	m.processMu.Lock()
	defer m.processMu.Unlock()
	if run.cmd != nil && run.cmd.Process != nil {
		_ = run.cmd.Process.Kill()
	}
	run.closeStdinOnly()
	select {
	case <-run.done:
	case <-m.after(m.killWait):
	}
	m.stateMu.Lock()
	if m.activeRun == run {
		m.activeRun = nil
		m.activeLeases = 0
		if m.idleTimer != nil {
			m.idleTimer.Stop()
			m.idleTimer = nil
		}
	}
	m.stateMu.Unlock()
	m.publishStatus()
	return nil
}

func (m *OmniManager) currentActiveRun() *omniRun {
	m.stateMu.Lock()
	run := m.activeRun
	m.stateMu.Unlock()
	if run == nil || !run.isAlive() {
		return nil
	}
	return run
}

func (m *OmniManager) startLocked(ctx context.Context, modelID string) (OmniEndpoint, error) {
	home := m.home()
	if err := checkOmniManagedDir(home); err != nil {
		return OmniEndpoint{}, err
	}
	binPath, _, supportsCacheLimit, err := m.installer.LocateRuntime()
	if err != nil {
		return OmniEndpoint{}, fmt.Errorf("%w: %v", ErrOmniNotInstalled, err)
	}
	spec, ok := LookupOmniModel(modelID)
	if !ok {
		return OmniEndpoint{}, fmt.Errorf("%w: unknown model %q", ErrOmniNotInstalled, modelID)
	}
	installed, found := m.installer.ResolveModel(spec.ID)
	if !found {
		return OmniEndpoint{}, fmt.Errorf("%w: model %s is not installed", ErrOmniNotInstalled, spec.ID)
	}

	dir := buildinfo.DefaultOmniDir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return OmniEndpoint{}, err
	}

	cacheLimit := supportsCacheLimit && m.probeCacheLimit(binPath)
	args := []string{
		"--supervised",
		"--host", "127.0.0.1",
		"--port", "0",
		"--model-directory", installed.Path,
		"--startup-timeout-s", strconv.FormatFloat(m.startTimeout.Seconds(), 'g', -1, 64),
		"--model-kind", spec.ModelKind,
		"--first-decode-ms", strconv.Itoa(spec.FirstDecodeMS),
		"--decode-interval-ms", strconv.Itoa(spec.DecodeMS),
		"--max-segment-seconds", strconv.Itoa(spec.MaxSegmentSec),
	}
	if cacheLimit && spec.CacheLimitMB > 0 {
		args = append(args, "--cache-limit-mb", strconv.Itoa(spec.CacheLimitMB))
	}

	cmd := exec.Command(binPath, args...)
	cmd.Env = filterOmniEnv(os.Environ())
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return OmniEndpoint{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return OmniEndpoint{}, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		return OmniEndpoint{}, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return OmniEndpoint{}, fmt.Errorf("%w: %v", ErrOmniStartFailed, err)
	}

	m.stateMu.Lock()
	m.nextGen++
	gen := m.nextGen
	if gen > 1 {
		m.restartCount++
	}
	run := &omniRun{
		pid:        cmd.Process.Pid,
		gen:        gen,
		instanceID: newInstanceID(),
		channel:    buildinfo.Channel,
		managedDir: dir,
		modelID:    spec.ID,
		startedAt:  m.now(),
		cmd:        cmd,
		stdin:      stdin, // strongly retained until stop() / Close()
		tail:       &omniStderrTail{limit: omniStderrTailLimit},
		done:       make(chan struct{}),
		readyCh:    make(chan omniReadyEvent, 1),
		starting:   true,
	}
	m.activeRun = run
	m.activeLeases = 0
	m.stateMu.Unlock()

	if err := m.writeOmniPIDOwned(dir, managedInstanceMeta{
		PID:        run.pid,
		Generation: run.gen,
		InstanceID: run.instanceID,
		Channel:    run.channel,
		ManagedDir: resolveCleanPath(dir),
		StartedAt:  run.startedAt.UnixNano(),
	}); err != nil {
		_ = m.stopRunLocked(context.Background(), run, omniStopStartupRollback)
		return OmniEndpoint{}, err
	}

	var pipes sync.WaitGroup
	pipes.Add(2)
	go func() {
		defer pipes.Done()
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		first := true
		for sc.Scan() {
			var ev omniReadyEvent
			if json.Unmarshal(sc.Bytes(), &ev) != nil || ev.Event == "" {
				continue
			}
			if first {
				first = false
				run.readyCh <- ev
			}
		}
		close(run.readyCh)
	}()
	go func() {
		defer pipes.Done()
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 32<<10), 256<<10)
		for sc.Scan() {
			run.tail.add(sc.Text())
		}
	}()
	go m.waitRun(run, &pipes)

	waitCtx, cancel := context.WithTimeout(ctx, m.startTimeout)
	defer cancel()
	select {
	case ev, ok := <-run.readyCh:
		switch {
		case !ok:
			<-run.done
			return OmniEndpoint{}, fmt.Errorf("%w: exited before ready (%s)", ErrOmniStartFailed, run.tail.String())
		case ev.Event == "ready" && ev.Port > 0:
			host := ev.Host
			if host == "" {
				host = "127.0.0.1"
			}
			ep := OmniEndpoint{
				Host:    host,
				Port:    ev.Port,
				ModelID: spec.ID,
				Model:   ev.Model,
				PID:     run.pid,
				Gen:     run.gen,
			}
			run.markReady(ep)
			m.stateMu.Lock()
			if m.activeRun == run {
				m.starting = false
				m.armIdleTimerLocked(run)
			}
			m.stateMu.Unlock()
			m.logEvent("sglang-omni ready: pid=%d channel=%s gen=%d model=%s addr=%s:%d cache_limit=%t",
				run.pid, run.channel, run.gen, spec.ID, host, ev.Port, cacheLimit && spec.CacheLimitMB > 0)
			m.publishStatus()
			return ep, nil
		case ev.Event == "failed":
			_ = m.stopRunLocked(context.Background(), run, omniStopStartupRollback)
			return OmniEndpoint{}, fmt.Errorf("%w: %s", ErrOmniStartFailed, ev.Reason)
		default:
			_ = m.stopRunLocked(context.Background(), run, omniStopStartupRollback)
			return OmniEndpoint{}, fmt.Errorf("%w: unexpected ready event %q", ErrOmniStartFailed, ev.Event)
		}
	case <-waitCtx.Done():
		_ = m.stopRunLocked(context.Background(), run, omniStopStartupRollback)
		return OmniEndpoint{}, fmt.Errorf("%w: ready timeout: %w", ErrOmniStartFailed, waitCtx.Err())
	}
}

func (m *OmniManager) waitRun(run *omniRun, pipes *sync.WaitGroup) {
	pipes.Wait()
	err := run.cmd.Wait()
	run.mu.Lock()
	run.exited = true
	run.exitErr = err
	if state := run.cmd.ProcessState; state != nil {
		run.exitKnown = true
		run.exitCode = state.ExitCode()
		if ws, ok := state.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			run.signaled = true
			run.signal = ws.Signal()
			run.exitCode = -1
		}
	}
	stopReason := run.stopReason
	starting := run.starting
	code := run.exitCode
	known := run.exitKnown
	signaled := run.signaled
	sig := run.signal
	run.mu.Unlock()

	duration := m.now().Sub(run.startedAt)
	exitCodeStr := "unknown"
	if known {
		exitCodeStr = strconv.Itoa(code)
	}
	sigStr := "none"
	if signaled {
		sigStr = sig.String()
	}
	reasonStr := string(stopReason)
	if reasonStr == "" {
		reasonStr = "unexpected"
	}
	m.logEvent("sglang-omni exited: pid=%d channel=%s gen=%d duration=%s starting=%t stop_reason=%s exit_code=%s signaled=%t signal=%s stderr=%q",
		run.pid, run.channel, run.gen, duration.Round(time.Millisecond), starting, reasonStr, exitCodeStr, signaled, sigStr, run.tail.String())

	close(run.done)
	m.enqueueExitTeardown(run)
}

func (m *OmniManager) enqueueExitTeardown(run *omniRun) {
	m.teardownMu.Lock()
	m.teardownQueue = append(m.teardownQueue, run)
	if m.teardownRunning {
		m.teardownMu.Unlock()
		return
	}
	m.teardownRunning = true
	m.teardownMu.Unlock()
	go func() {
		for {
			m.teardownMu.Lock()
			if len(m.teardownQueue) == 0 {
				m.teardownRunning = false
				m.teardownMu.Unlock()
				return
			}
			next := m.teardownQueue[0]
			m.teardownQueue = m.teardownQueue[1:]
			m.teardownMu.Unlock()
			m.handleRunExited(next)
		}
	}()
}

func (m *OmniManager) handleRunExited(run *omniRun) {
	_ = m.removeOmniPIDIfOwned(run.managedDir, run.pid, run.gen, run.instanceID)

	stopReason, starting, _, _, _, _ := run.exitMeta()
	reasonStr := string(stopReason)
	if reasonStr == "" {
		reasonStr = "unexpected"
	}

	m.stateMu.Lock()
	isCurrent := m.activeRun == run
	if isCurrent {
		m.activeRun = nil
		m.activeLeases = 0
		if m.idleTimer != nil {
			m.idleTimer.Stop()
			m.idleTimer = nil
		}
		if stopReason != omniStopStall {
			m.lastExitReason = reasonStr
		}
	}
	shouldRecover := isCurrent && m.autoRecover && stopReason == omniStopNone && !starting && !m.closed && !m.userStopped && m.isManagedNeededLocked()
	modelID := run.modelID
	m.stateMu.Unlock()

	if isCurrent {
		m.publishStatus()
	}
	if shouldRecover {
		go func() {
			if lease, rerr := m.acquire(m.lifetime, modelID, true); rerr == nil {
				lease.Release()
			}
		}()
	}
}

func (m *OmniManager) stopRunLocked(ctx context.Context, run *omniRun, reason omniStopReason) error {
	if run == nil {
		return nil
	}
	run.setStopReason(reason)
	select {
	case <-run.done:
		// Already exited.
	default:
		// 1. Orderly shutdown: {"command":"shutdown"}\n + close stdin (wait 5s).
		run.writeShutdownAndCloseStdin()
		if !m.waitDone(run.done, m.shutdownGrace, ctx) {
			// 2. Escalate to SIGTERM (wait 3s).
			if run.cmd != nil && run.cmd.Process != nil {
				_ = run.cmd.Process.Signal(omniTerminateSignal)
			}
			if !m.waitDone(run.done, m.terminateGrace, ctx) {
				// 3. Escalate to SIGKILL and wait for exit.
				if run.cmd != nil && run.cmd.Process != nil {
					_ = run.cmd.Process.Kill()
				}
				<-run.done
			}
		}
	}
	m.stateMu.Lock()
	if m.activeRun == run {
		m.activeRun = nil
		m.activeLeases = 0
		if m.idleTimer != nil {
			m.idleTimer.Stop()
			m.idleTimer = nil
		}
	}
	m.stateMu.Unlock()
	_ = m.removeOmniPIDIfOwned(run.managedDir, run.pid, run.gen, run.instanceID)
	return nil
}

func (m *OmniManager) waitDone(done <-chan struct{}, timeout time.Duration, ctx context.Context) bool {
	select {
	case <-done:
		return true
	case <-m.after(timeout):
		return false
	case <-ctx.Done():
		return true // let stopRunLocked escalate immediately without losing shutdown tracking
	}
}

func (m *OmniManager) writeOmniPIDOwned(dir string, meta managedInstanceMeta) error {
	return withManagedDirLock(dir, true, func() error {
		if err := writePrivateJSON(filepath.Join(dir, "server.pid"), meta.PID); err != nil {
			return err
		}
		return writePrivateJSON(filepath.Join(dir, "server.meta.json"), meta)
	})
}

func (m *OmniManager) removeOmniPIDIfOwned(dir string, pid int, gen uint64, instanceID string) error {
	if pid <= 1 || !filepath.IsAbs(dir) {
		return nil
	}
	return withManagedDirLock(dir, false, func() error {
		metaRaw, err := os.ReadFile(filepath.Join(dir, "server.meta.json"))
		if err != nil {
			return nil
		}
		var meta managedInstanceMeta
		if json.Unmarshal(metaRaw, &meta) != nil {
			return nil
		}
		if meta.PID != pid || (gen > 0 && meta.Generation != gen) || (instanceID != "" && meta.InstanceID != instanceID) {
			return nil
		}
		_ = os.Remove(filepath.Join(dir, "server.pid"))
		_ = os.Remove(filepath.Join(dir, "server.meta.json"))
		return nil
	})
}

// Close permanently shuts down the manager and stops ONLY its own active child
// process using the orderly shutdown sequence.
func (m *OmniManager) Close() {
	if m == nil {
		return
	}
	m.stateMu.Lock()
	m.closed = true
	m.intentGen++
	recCancel := m.recoveryCancel
	cancel := m.cancel
	if m.idleTimer != nil {
		m.idleTimer.Stop()
		m.idleTimer = nil
	}
	run := m.activeRun
	m.stateMu.Unlock()

	if recCancel != nil {
		recCancel()
	}
	if cancel != nil {
		cancel()
	}
	if run != nil {
		m.processMu.Lock()
		m.stateMu.Lock()
		current := m.activeRun
		m.stateMu.Unlock()
		if current != nil {
			_ = m.stopRunLocked(context.Background(), current, omniStopClose)
		}
		m.processMu.Unlock()
	}
	m.stateMu.Lock()
	for ch := range m.subscribers {
		delete(m.subscribers, ch)
		close(ch)
	}
	m.stateMu.Unlock()
}
