package stt

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	mathrand "math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/native"
)

const (
	omlxAutoRetryWindow     = 5 * time.Minute
	omlxAutoRetryMaxAttempt = 3
)

var (
	ErrOMLXClosed            = errors.New("oMLX: manager closed")
	ErrOMLXUserStopped       = errors.New("oMLX: server stopped by user")
	ErrOMLXAutoStartDisabled = errors.New("oMLX: auto-start disabled")
	ErrOMLXNotNeeded         = errors.New("oMLX: managed server not active")
	ErrOMLXCircuitOpen       = errors.New("oMLX: auto-start paused after 3 attempts in 5 minutes; check logs or start manually")
	ErrOMLXUnverifiedOwner   = errors.New("oMLX: refusing to signal unverified process")
)

var omlxAutoBackoffSchedule = [...]time.Duration{
	1 * time.Second,
	4 * time.Second,
	16 * time.Second,
}

type omlxStopReason string

const (
	stopReasonNone             omlxStopReason = ""
	stopReasonUserStop         omlxStopReason = "user_stop"
	stopReasonClose            omlxStopReason = "manager_close"
	stopReasonRestart          omlxStopReason = "user_restart"
	stopReasonConfigRestart    omlxStopReason = "config_restart"
	stopReasonStartupRollback  omlxStopReason = "startup_rollback"
	stopReasonUnhealthyReplace omlxStopReason = "unhealthy_replace"
)

// OMLXLifecycleEvent reports managed server state changes to UI and controller subscribers.
type OMLXLifecycleEvent struct {
	Revision     uint64
	Generation   uint64
	Running      bool
	PID          int
	UserStopped  bool
	CircuitOpen  bool
	AutoAttempts int
	Recovering   bool
	LastError    string
	Reason       string
}

type OMLXManagedConfig struct {
	Port               int    `json:"port"`
	APIKey             string `json:"apiKey"`
	ModelDir           string `json:"modelDir"`
	HFEndpoint         string `json:"hfEndpoint,omitempty"`
	HTTPProxy          string `json:"httpProxy,omitempty"`
	IdleTimeoutSeconds int    `json:"idleTimeoutSeconds,omitempty"`
	MemoryGuard        string `json:"memoryGuard,omitempty"`
	AutoStart          bool   `json:"autoStart"`
}

type managedInstanceMeta struct {
	PID          int    `json:"pid"`
	Generation   uint64 `json:"generation"`
	InstanceID   string `json:"instanceId"`
	Channel      string `json:"channel"`
	ManagedDir   string `json:"managedDir"`
	StartedAt    int64  `json:"startedAtUnixNano"`
	ProcessStart string `json:"processStart,omitempty"`
	Port         int    `json:"port"`
}

type omlxProcInfo struct {
	Alive     bool
	Command   string
	StartTime string
}

type omlxWaitResult struct {
	ExitCode int
	Signaled bool
	Signal   syscall.Signal
	Known    bool
	Err      error
}

type managedProc interface {
	PID() int
	Wait() omlxWaitResult
	Signal(sig syscall.Signal) error
}

type osManagedProc struct {
	cmd *exec.Cmd
}

func (p *osManagedProc) PID() int {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

func (p *osManagedProc) Signal(sig syscall.Signal) error {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return os.ErrProcessDone
	}
	return p.cmd.Process.Signal(sig)
}

func (p *osManagedProc) Wait() omlxWaitResult {
	err := p.cmd.Wait()
	res := omlxWaitResult{ExitCode: -1, Err: err}
	state := p.cmd.ProcessState
	if state != nil {
		res.Known = true
		res.ExitCode = state.ExitCode()
		if ws, ok := state.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			res.Signaled = true
			res.Signal = ws.Signal()
			res.ExitCode = -1
		}
	}
	return res
}

type managedRun struct {
	pid        int
	gen        uint64
	instanceID string
	channel    string
	managedDir string
	startedAt  time.Time
	proc       managedProc
	done       chan struct{}

	mu           sync.Mutex
	stopReason   omlxStopReason
	starting     bool
	exited       bool
	waitResult   omlxWaitResult
	processStart string
}

func (r *managedRun) setStopReason(reason omlxStopReason) {
	r.mu.Lock()
	if r.stopReason == stopReasonNone {
		r.stopReason = reason
	}
	r.mu.Unlock()
}

func (r *managedRun) markStarted() {
	r.mu.Lock()
	r.starting = false
	r.mu.Unlock()
}

func (r *managedRun) markExited(res omlxWaitResult) (omlxStopReason, bool) {
	r.mu.Lock()
	r.exited = true
	r.waitResult = res
	reason, starting := r.stopReason, r.starting
	r.mu.Unlock()
	return reason, starting
}

func (r *managedRun) isExited() bool {
	r.mu.Lock()
	exited := r.exited
	r.mu.Unlock()
	return exited
}

func (r *managedRun) exitContext() (omlxStopReason, bool) {
	r.mu.Lock()
	reason, starting := r.stopReason, r.starting
	r.mu.Unlock()
	return reason, starting
}

type ensureFlight struct {
	done chan struct{}
	cfg  OMLXManagedConfig
	err  error
}

type childRegistryEntry struct {
	managedDir string
	channel    string
	gen        uint64
	instanceID string
}

// Capture process launch HOME before TestMain or t.Setenv overrides it so tests
// can never accidentally touch the host user's real Mypeless directory.
var initialProcessHome = func() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return resolveCleanPath(home)
}()

func resolveCleanPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	clean := filepath.Clean(trimmed)
	if eval, err := filepath.EvalSymlinks(clean); err == nil {
		return eval
	}
	// Resolve longest existing ancestor so non-existent leaf paths under /var -> /private/var match.
	var suffix []string
	cur := clean
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
		if eval, err := filepath.EvalSymlinks(cur); err == nil {
			parts := make([]string, 0, len(suffix)+1)
			parts = append(parts, eval)
			for i := len(suffix) - 1; i >= 0; i-- {
				parts = append(parts, suffix[i])
			}
			return filepath.Join(parts...)
		}
	}
}

func isPathWithin(base, target string) bool {
	if base == "" || target == "" {
		return false
	}
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func isTestTempPath(resolvedPath string) bool {
	if resolvedPath == "" {
		return false
	}
	candidates := []string{resolveCleanPath(os.TempDir()), resolveCleanPath("/tmp")}
	for _, root := range candidates {
		if root != "" && isPathWithin(root, resolvedPath) && resolvedPath != root {
			return true
		}
	}
	return false
}

func effectiveMemoryGuard(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "off", "safe", "balanced", "aggressive":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		// Default to aggressive so 0.9–1.5 GB STT models fit cleanly on 16 GB Macs alongside desktop apps.
		return "aggressive"
	}
}

func defaultModelDir(home string) string {
	if buildinfo.IsBeta() {
		return filepath.Join(managedDir(home), "models")
	}
	return filepath.Join(home, ".omlx/models")
}

func managedDir(home string) string {
	return buildinfo.DefaultOMLXDir(home)
}

func (m *OMLXManager) ManagedLogPath() string {
	return filepath.Join(managedDir(m.home()), "logs/mypeless-managed.log")
}

func omlxURL(port int) string { return fmt.Sprintf("http://127.0.0.1:%d/v1", port) }

func newManagedKey() string {
	var key [16]byte
	_, _ = rand.Read(key[:])
	return hex.EncodeToString(key[:])
}

func newInstanceID() string {
	var id [12]byte
	_, _ = rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

func freePort(start int) (int, error) {
	for offset := 0; offset < 100; offset++ {
		port := start + offset
		if port > 65535 {
			port = 0
		}
		listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			defer listener.Close()
			return listener.Addr().(*net.TCPAddr).Port, nil
		}
	}
	return 0, errors.New("oMLX: no free local port")
}

func writePrivateJSON(path string, value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if !filepath.IsAbs(dir) {
		return errors.New("oMLX: missing home directory")
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".omlx-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(raw)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

func checkManagedDir(home string) error {
	home = strings.TrimSpace(home)
	if home == "" || !filepath.IsAbs(home) {
		return errors.New("oMLX: missing home directory")
	}
	resolvedHome := resolveCleanPath(home)
	if testing.Testing() {
		if initialProcessHome != "" && !isTestTempPath(initialProcessHome) && resolvedHome == initialProcessHome {
			return errors.New("oMLX: refusing real user home directory during tests")
		}
		if !isTestTempPath(resolvedHome) {
			return errors.New("oMLX: test managed directory must live under a temporary directory")
		}
	}
	dir := managedDir(home)
	// Reject any symlink on managedDir or its intermediate components under home.
	rel, err := filepath.Rel(filepath.Clean(home), filepath.Clean(dir))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("oMLX: private directory escapes home directory")
	}
	cur := filepath.Clean(home)
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		if info, lerr := os.Lstat(cur); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
			return errors.New("oMLX: private directory must not be a symlink")
		}
	}
	if resolvedDir := resolveCleanPath(dir); !isPathWithin(resolvedHome, resolvedDir) {
		return errors.New("oMLX: private directory escapes home directory")
	}
	return nil
}

func readManaged(home string) (OMLXManagedConfig, error) {
	cfg, err := readManagedFile(home)
	if err != nil {
		return OMLXManagedConfig{}, err
	}
	if err := cfg.validate(); err != nil {
		return OMLXManagedConfig{}, err
	}
	return cfg, nil
}

func readManagedFile(home string) (OMLXManagedConfig, error) {
	var cfg OMLXManagedConfig
	if err := checkManagedDir(home); err != nil {
		return cfg, err
	}
	raw, err := os.ReadFile(filepath.Join(managedDir(home), "managed.json"))
	if err != nil {
		return cfg, err
	}
	if err = json.Unmarshal(raw, &cfg); err != nil {
		return OMLXManagedConfig{}, err
	}
	return cfg, nil
}

func (cfg OMLXManagedConfig) validate() error {
	if cfg.Port < 1 || cfg.Port > 65535 || strings.TrimSpace(cfg.APIKey) == "" || !filepath.IsAbs(cfg.ModelDir) || cfg.IdleTimeoutSeconds < 0 {
		return errors.New("oMLX: invalid managed configuration")
	}
	return nil
}

func (m *OMLXManager) now() time.Time {
	if m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now()
}

func (m *OMLXManager) after(d time.Duration) <-chan time.Time {
	if m.afterFn != nil {
		return m.afterFn(d)
	}
	return time.After(d)
}

func (m *OMLXManager) applyJitter(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	if m.jitterFn != nil {
		return m.jitterFn(d)
	}
	// Add 0–20% positive jitter to avoid synchronized reconnect bursts.
	extra := time.Duration(mathrand.Int64N(int64(d/5) + 1))
	return d + extra
}

func (m *OMLXManager) logEvent(format string, args ...any) {
	if m.logf != nil {
		m.logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

func (m *OMLXManager) allocFreePort(start int) (int, error) {
	if m.freePortFn != nil {
		return m.freePortFn(start)
	}
	return freePort(start)
}

func (m *OMLXManager) lifetimeCtx() context.Context {
	if m.lifetime != nil {
		return m.lifetime
	}
	return context.Background()
}

func (m *OMLXManager) graceTimeout() time.Duration {
	if m.stopGraceTimeout > 0 {
		return m.stopGraceTimeout
	}
	return 4 * time.Second
}

func (m *OMLXManager) killTimeout() time.Duration {
	if m.stopKillTimeout > 0 {
		return m.stopKillTimeout
	}
	return 2 * time.Second
}

func (m *OMLXManager) pollInterval() time.Duration {
	if m.stopPollInterval > 0 {
		return m.stopPollInterval
	}
	return 50 * time.Millisecond
}

func (m *OMLXManager) startupPollInterval() time.Duration {
	if m.startupPollPeriod > 0 {
		return m.startupPollPeriod
	}
	return 200 * time.Millisecond
}

func (m *OMLXManager) recheckDelay() time.Duration {
	if m.healthRecheckDelay > 0 {
		return m.healthRecheckDelay
	}
	return 300 * time.Millisecond
}

func (m *OMLXManager) updateConfig(change func(*OMLXManagedConfig)) (OMLXManagedConfig, error) {
	m.configMu.Lock()
	defer m.configMu.Unlock()
	home := m.home()
	cfg, err := readManaged(home)
	if os.IsNotExist(err) {
		start, err := strconv.Atoi(buildinfo.OMLXDefaultPort)
		if err != nil {
			return cfg, err
		}
		port, err := m.allocFreePort(start)
		if err != nil {
			return cfg, err
		}
		cfg = OMLXManagedConfig{Port: port, APIKey: newManagedKey(), ModelDir: defaultModelDir(home), IdleTimeoutSeconds: 60, AutoStart: true}
	} else if err != nil || change == nil {
		return cfg, err
	}
	if change != nil {
		change(&cfg)
		m.verified.Store(nil)
	}
	if err := cfg.validate(); err != nil {
		return cfg, err
	}
	return cfg, writePrivateJSON(filepath.Join(managedDir(home), "managed.json"), cfg)
}

func (m *OMLXManager) ManagedConfig() OMLXManagedConfig {
	cfg, _ := m.updateConfig(nil)
	return cfg
}

func (m *OMLXManager) SaveManagedConfig(cfg OMLXManagedConfig) (OMLXManagedConfig, error) {
	if err := cfg.validate(); err != nil {
		return cfg, err
	}
	m.configMu.Lock()
	defer m.configMu.Unlock()
	home := m.home()
	if err := checkManagedDir(home); err != nil {
		return cfg, err
	}
	if err := writePrivateJSON(filepath.Join(managedDir(home), "managed.json"), cfg); err != nil {
		return cfg, err
	}
	m.verified.Store(nil)
	if !cfg.AutoStart {
		m.CancelAutoRecovery()
	}
	return cfg, nil
}

func (m *OMLXManager) RegenerateManagedAPIKey() (OMLXManagedConfig, error) {
	return m.updateConfig(func(current *OMLXManagedConfig) { current.APIKey = newManagedKey() })
}

func writeIdleTimeout(dir string, seconds int) error {
	path := filepath.Join(dir, "settings.json")
	settings := map[string]json.RawMessage{}
	raw, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(raw, &settings); err != nil || settings == nil {
			return errors.New("oMLX: invalid private settings.json")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	idle := map[string]json.RawMessage{}
	if raw := settings["idle_timeout"]; raw != nil {
		if err := json.Unmarshal(raw, &idle); err != nil || idle == nil {
			return errors.New("oMLX: invalid private idle_timeout")
		}
	}
	idle["idle_timeout_seconds"] = json.RawMessage(strconv.Itoa(seconds))
	settings["idle_timeout"], _ = json.Marshal(idle)
	return writePrivateJSON(path, settings)
}

func cliPath(path string) string {
	if strings.HasSuffix(path, ".app") {
		path = filepath.Join(path, "Contents/MacOS/omlx-cli")
	}
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
		return path
	}
	return ""
}

func defaultDetectOMLXInstall(home string) string {
	candidates := []string{
		"/Applications/oMLX.app",
		filepath.Join(home, "Applications/oMLX.app"),
		filepath.Join(home, ".omlx/bin/omlx"),
		"/opt/homebrew/bin/omlx",
		"/usr/local/bin/omlx",
		filepath.Join(home, ".local/bin/omlx"),
	}
	for _, candidate := range candidates {
		if cliPath(candidate) != "" {
			return candidate
		}
	}
	if bin, err := exec.LookPath("omlx"); err == nil {
		return bin
	}
	return ""
}

// InspectManagedOMLX checks the existing installation without bootstrapping
// a config, exposing its token, executing a command or contacting the server.
func InspectManagedOMLX() (installed, configured bool) {
	home, err := os.UserHomeDir()
	if err != nil || checkManagedDir(home) != nil {
		return false, false
	}
	_, err = readManaged(home)
	return defaultDetectOMLXInstall(home) != "", err == nil
}

func (m *OMLXManager) pidPath() string { return filepath.Join(managedDir(m.home()), "server.pid") }

func pidPathForDir(dir string) string  { return filepath.Join(dir, "server.pid") }
func metaPathForDir(dir string) string { return filepath.Join(dir, "server.meta.json") }

// matchesManagedOMLXCommand strictly matches an oMLX CLI command line containing
// the exact canonical --base-path for this channel's managed directory.
// Bare process names like "omlx-server" are intentionally NOT matched here;
// rewritten argv requires verified companion instance metadata.
func matchesManagedOMLXCommand(cmdLine, basePath string) bool {
	trimmed := strings.TrimSpace(cmdLine)
	basePath = strings.TrimSpace(basePath)
	if trimmed == "" || basePath == "" {
		return false
	}
	candidates := []string{filepath.Clean(basePath)}
	if canon := resolveCleanPath(basePath); canon != "" && canon != candidates[0] {
		candidates = append(candidates, canon)
	}
	for _, candidate := range candidates {
		marker := " serve --headless --base-path " + candidate + " --model-dir "
		if strings.Contains(trimmed, marker) {
			return true
		}
	}
	return false
}

func isRewrittenOMLXProcessName(cmdLine string) bool {
	trimmed := strings.TrimSpace(cmdLine)
	return trimmed == "omlx-server" || strings.HasPrefix(trimmed, "omlx-server ")
}

func parsePSStartAndCommand(raw string) (startTime, command string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ""
	}
	// BSD/macOS and procps lstart is ctime(3) format: "Fri Dec 18 19:40:12 2026" (5 tokens).
	var tokens [5]string
	idx := 0
	for tok := 0; tok < 5; tok++ {
		for idx < len(s) && (s[idx] == ' ' || s[idx] == '\t') {
			idx++
		}
		if idx >= len(s) {
			return "", s
		}
		start := idx
		for idx < len(s) && s[idx] != ' ' && s[idx] != '\t' {
			idx++
		}
		tokens[tok] = s[start:idx]
	}
	for idx < len(s) && (s[idx] == ' ' || s[idx] == '\t') {
		idx++
	}
	return strings.Join(tokens[:], " "), strings.TrimSpace(s[idx:])
}

func defaultInspectProcess(pid int) (omlxProcInfo, error) {
	if pid <= 1 {
		return omlxProcInfo{}, nil
	}
	output, err := exec.Command("/bin/ps", "-ww", "-p", strconv.Itoa(pid), "-o", "lstart=,command=").Output()
	if err != nil {
		return omlxProcInfo{}, err
	}
	line := strings.TrimSpace(string(output))
	if line == "" {
		return omlxProcInfo{Alive: false}, nil
	}
	if nl := strings.IndexByte(line, '\n'); nl >= 0 {
		line = strings.TrimSpace(line[:nl])
	}
	startTime, command := parsePSStartAndCommand(line)
	if command == "" {
		return omlxProcInfo{Alive: false}, nil
	}
	return omlxProcInfo{Alive: true, Command: command, StartTime: startTime}, nil
}

func (m *OMLXManager) inspectProcess(pid int) (omlxProcInfo, error) {
	if m.inspectProcessFn != nil {
		return m.inspectProcessFn(pid)
	}
	return defaultInspectProcess(pid)
}

func (m *OMLXManager) signalProcess(pid int, sig syscall.Signal) error {
	if m.signalProcessFn != nil {
		return m.signalProcessFn(pid, sig)
	}
	return signalOSProcess(pid, sig)
}

func (m *OMLXManager) sendSignal(targetPID int, gen uint64, reason omlxStopReason, sig syscall.Signal, fn func() error) error {
	err := fn()
	result := "ok"
	if err != nil {
		result = err.Error()
	}
	m.logEvent("oMLX signal: caller_pid=%d target_pid=%d channel=%s gen=%d reason=%s signal=%s result=%s",
		os.Getpid(), targetPID, buildinfo.Channel, gen, string(reason), sig.String(), result)
	return err
}

func (m *OMLXManager) startManagedProcess(cli string, args []string, logFile *os.File) (managedProc, error) {
	if m.startProcessFn != nil {
		return m.startProcessFn(cli, args, logFile)
	}
	cmd := exec.Command(cli, args...)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &osManagedProc{cmd: cmd}, nil
}

// Managers in this process can verify their own live children even when
// sandbox restrictions prevent running ps. Never trust the PID file alone.
var managedChildren sync.Map // PID -> childRegistryEntry

func readPIDAndMetaLocked(dir string) (int, *managedInstanceMeta, bool) {
	raw, err := os.ReadFile(pidPathForDir(dir))
	if err != nil {
		return 0, nil, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 1 {
		return 0, nil, false
	}
	var meta *managedInstanceMeta
	if metaRaw, merr := os.ReadFile(metaPathForDir(dir)); merr == nil {
		var parsed managedInstanceMeta
		if json.Unmarshal(metaRaw, &parsed) == nil && parsed.PID > 1 {
			meta = &parsed
		}
	}
	return pid, meta, true
}

func (m *OMLXManager) readDiskPID(dir string) (int, *managedInstanceMeta, bool) {
	var (
		pid  int
		meta *managedInstanceMeta
		ok   bool
	)
	_ = withManagedDirLock(dir, false, func() error {
		pid, meta, ok = readPIDAndMetaLocked(dir)
		return nil
	})
	return pid, meta, ok
}

func (m *OMLXManager) writePIDOwned(dir string, meta managedInstanceMeta) error {
	return withManagedDirLock(dir, true, func() error {
		if err := writePrivateJSON(pidPathForDir(dir), meta.PID); err != nil {
			return err
		}
		return writePrivateJSON(metaPathForDir(dir), meta)
	})
}

// removePIDIfOwned atomically checks under the per-directory file lock that server.pid
// and server.meta.json still match the expected owner before removing them.
func (m *OMLXManager) removePIDIfOwned(dir string, pid int, gen uint64, instanceID string) error {
	if pid <= 1 || !filepath.IsAbs(dir) {
		return nil
	}
	return withManagedDirLock(dir, false, func() error {
		raw, err := os.ReadFile(pidPathForDir(dir))
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		diskPID, perr := strconv.Atoi(strings.TrimSpace(string(raw)))
		if perr != nil || diskPID != pid {
			return nil
		}
		metaRaw, merr := os.ReadFile(metaPathForDir(dir))
		if merr != nil {
			// Identity unknown (legacy or missing meta): preserve rather than blindly deleting.
			return nil
		}
		var meta managedInstanceMeta
		if json.Unmarshal(metaRaw, &meta) != nil {
			return nil
		}
		if meta.PID != pid {
			return nil
		}
		if gen > 0 && meta.Generation != gen {
			return nil
		}
		if instanceID != "" && meta.InstanceID != instanceID {
			return nil
		}
		if err := os.Remove(pidPathForDir(dir)); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := os.Remove(metaPathForDir(dir)); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	})
}

func (m *OMLXManager) verifyCrossProcess(pid int, dir, channel string, meta *managedInstanceMeta) (omlxProcInfo, bool) {
	if pid <= 1 {
		return omlxProcInfo{}, false
	}
	canonDir := resolveCleanPath(dir)
	if canonDir == "" {
		return omlxProcInfo{}, false
	}
	// When no custom test process inspector is injected, allow verified in-process children
	// from managedChildren (needed when sandbox restricts /bin/ps).
	if m.inspectProcessFn == nil {
		if raw, ok := managedChildren.Load(pid); ok {
			if entry, ok := raw.(childRegistryEntry); ok {
				if resolveCleanPath(entry.managedDir) == canonDir && entry.channel == channel {
					if meta != nil {
						if meta.PID != pid || resolveCleanPath(meta.ManagedDir) != canonDir || meta.Channel != channel {
							return omlxProcInfo{}, false
						}
						if meta.InstanceID != "" && entry.instanceID != "" && meta.InstanceID != entry.instanceID {
							return omlxProcInfo{}, false
						}
					}
					return omlxProcInfo{Alive: true}, true
				}
				return omlxProcInfo{}, false
			}
		}
	}

	info, err := m.inspectProcess(pid)
	if err != nil || !info.Alive {
		return info, false
	}

	fullMatch := matchesManagedOMLXCommand(info.Command, dir) || matchesManagedOMLXCommand(info.Command, canonDir)
	rewritten := isRewrittenOMLXProcessName(info.Command)
	if !fullMatch && !rewritten {
		return info, false
	}

	if meta != nil {
		if meta.PID != pid || resolveCleanPath(meta.ManagedDir) != canonDir || meta.Channel != channel {
			return info, false
		}
		if meta.ProcessStart != "" && info.StartTime != "" && meta.ProcessStart != info.StartTime {
			return info, false
		}
	}

	if rewritten {
		// Rewritten argv ("omlx-server") loses --base-path; require full metadata + birth-time proof.
		if meta == nil || meta.PID != pid || resolveCleanPath(meta.ManagedDir) != canonDir || meta.Channel != channel ||
			strings.TrimSpace(meta.InstanceID) == "" || strings.TrimSpace(meta.ProcessStart) == "" ||
			strings.TrimSpace(info.StartTime) == "" || meta.ProcessStart != info.StartTime {
			return info, false
		}
	}

	return info, true
}

func (m *OMLXManager) managedPID() int {
	if pid := int(m.childPID.Load()); pid > 0 {
		return pid
	}
	home := m.home()
	if checkManagedDir(home) != nil {
		return 0
	}
	dir := managedDir(home)
	pid, meta, ok := m.readDiskPID(dir)
	if !ok {
		return 0
	}
	if _, verified := m.verifyCrossProcess(pid, dir, buildinfo.Channel, meta); !verified {
		return 0
	}
	return pid
}

func (m *OMLXManager) currentActiveRun() *managedRun {
	m.stateMu.Lock()
	run := m.activeRun
	m.stateMu.Unlock()
	if run == nil {
		return nil
	}
	select {
	case <-run.done:
		return nil
	default:
		return run
	}
}

// SetManagedNeeded configures a predicate indicating whether managed oMLX is
// currently desired by active user settings.
func (m *OMLXManager) SetManagedNeeded(fn func() bool) {
	m.stateMu.Lock()
	m.managedNeeded = fn
	m.stateMu.Unlock()
}

func (m *OMLXManager) isManagedNeededLocked() bool {
	if m.managedNeeded == nil {
		return true
	}
	return m.managedNeeded()
}

func (m *OMLXManager) isManagedNeeded() bool {
	m.stateMu.Lock()
	fn := m.managedNeeded
	m.stateMu.Unlock()
	if fn == nil {
		return true
	}
	return fn()
}

// SubscribeStatus emits lifecycle events whenever the managed server starts,
// exits, recovers, or trips the auto-recovery circuit breaker.
func (m *OMLXManager) SubscribeStatus(ctx context.Context) <-chan OMLXLifecycleEvent {
	ch := make(chan OMLXLifecycleEvent, 1)
	m.stateMu.Lock()
	if m.closed {
		m.stateMu.Unlock()
		close(ch)
		return ch
	}
	if m.subscribers == nil {
		m.subscribers = make(map[chan OMLXLifecycleEvent]struct{})
	}
	m.subscribers[ch] = struct{}{}
	m.stateMu.Unlock()

	go func() {
		select {
		case <-ctx.Done():
		case <-m.lifetimeCtx().Done():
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

func (m *OMLXManager) publishLifecycleEvent(reason string) {
	m.stateMu.Lock()
	m.eventRev++
	m.pruneAutoAttemptsLocked(m.now())
	var pid int
	var gen uint64
	var running bool
	if m.activeRun != nil && !m.activeRun.isExited() {
		pid = m.activeRun.pid
		gen = m.activeRun.gen
		running = true
	}
	event := OMLXLifecycleEvent{
		Revision:     m.eventRev,
		Generation:   gen,
		Running:      running,
		PID:          pid,
		UserStopped:  m.userStopped,
		CircuitOpen:  m.circuitTripped && len(m.autoAttempts) >= omlxAutoRetryMaxAttempt,
		AutoAttempts: len(m.autoAttempts),
		Recovering:   m.recovering,
		LastError:    m.lastAutoErr,
		Reason:       reason,
	}
	subs := make([]chan OMLXLifecycleEvent, 0, len(m.subscribers))
	for ch := range m.subscribers {
		subs = append(subs, ch)
	}
	m.stateMu.Unlock()

	for _, ch := range subs {
		// Non-blocking latest-wins delivery; keep under stateMu check only when closing.
		m.deliverEvent(ch, event)
	}
}

func (m *OMLXManager) deliverEvent(ch chan OMLXLifecycleEvent, event OMLXLifecycleEvent) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	if _, ok := m.subscribers[ch]; !ok {
		return
	}
	select {
	case ch <- event:
	default:
		select {
		case <-ch:
		default:
		}
		select {
		case ch <- event:
		default:
		}
	}
}

func (m *OMLXManager) pruneAutoAttemptsLocked(now time.Time) {
	cutoff := now.Add(-omlxAutoRetryWindow)
	keep := m.autoAttempts[:0]
	for _, ts := range m.autoAttempts {
		if ts.After(cutoff) {
			keep = append(keep, ts)
		}
	}
	m.autoAttempts = keep
	if len(m.autoAttempts) < omlxAutoRetryMaxAttempt {
		m.circuitTripped = false
		m.circuitNextTry = time.Time{}
	} else {
		m.circuitNextTry = m.autoAttempts[0].Add(omlxAutoRetryWindow)
	}
}

// IsCircuitOpen reports whether automatic restart is currently paused by the
// rolling 5-minute circuit breaker.
func (m *OMLXManager) IsCircuitOpen() bool {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.pruneAutoAttemptsLocked(m.now())
	return m.circuitTripped && len(m.autoAttempts) >= omlxAutoRetryMaxAttempt
}

func (m *OMLXManager) fillRecoveryStatus(status *OMLXStatus) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.pruneAutoAttemptsLocked(m.now())
	status.ManagedUserStopped = m.userStopped
	status.AutoRecoveryAttempts = len(m.autoAttempts)
	status.AutoRecoveryCircuitOpen = m.circuitTripped && len(m.autoAttempts) >= omlxAutoRetryMaxAttempt
	status.AutoRecoveryRecovering = m.recovering
	if status.AutoRecoveryCircuitOpen || m.lastAutoErr != "" {
		status.AutoRecoveryError = m.lastAutoErr
	}
}

// CancelAutoRecovery cancels any pending backoff wait or in-flight automatic
// recovery without setting userStopped (e.g., when switching to external mode).
func (m *OMLXManager) CancelAutoRecovery() {
	m.stateMu.Lock()
	m.intentGen++
	cancel := m.recoveryCancel
	m.stateMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (m *OMLXManager) enqueueExitTeardown(run *managedRun) {
	m.teardownMu.Lock()
	m.teardownQueue = append(m.teardownQueue, run)
	if m.teardownRunning {
		m.teardownMu.Unlock()
		return
	}
	m.teardownRunning = true
	m.teardownMu.Unlock()
	go m.drainExitTeardown()
}

func (m *OMLXManager) drainExitTeardown() {
	for {
		m.teardownMu.Lock()
		if len(m.teardownQueue) == 0 {
			m.teardownRunning = false
			m.teardownMu.Unlock()
			return
		}
		run := m.teardownQueue[0]
		m.teardownQueue = m.teardownQueue[1:]
		m.teardownMu.Unlock()
		m.handleRunExited(run)
	}
}

func (m *OMLXManager) handleRunExited(run *managedRun) {
	_ = m.removePIDIfOwned(run.managedDir, run.pid, run.gen, run.instanceID)

	m.stateMu.Lock()
	isCurrent := m.activeRun == run
	if isCurrent {
		m.activeRun = nil
		m.verified.Store(nil)
	}
	stopReason, starting := run.exitContext()
	shouldRecover := isCurrent && stopReason == stopReasonNone && !starting && !m.closed && !m.userStopped && m.isManagedNeededLocked()
	m.stateMu.Unlock()

	if isCurrent {
		m.publishLifecycleEvent("process_exited")
	}

	if shouldRecover {
		cfg, err := m.updateConfig(nil)
		if err == nil && cfg.AutoStart {
			go func() {
				if _, rerr := m.ensureRunningInternal(m.lifetimeCtx(), true); rerr != nil &&
					!errors.Is(rerr, ErrOMLXClosed) && !errors.Is(rerr, ErrOMLXUserStopped) && !errors.Is(rerr, ErrOMLXNotNeeded) {
					m.logEvent("oMLX auto-recovery ended: channel=%s gen=%d err=%v", run.channel, run.gen, rerr)
				}
			}()
		}
	}
}

// EnsureRunning performs single-flight automatic startup / crash recovery for
// managed mode, enforcing AutoStart, !userStopped, !closed, backoff, and the
// rolling 5-minute 3-attempt circuit breaker.
func (m *OMLXManager) EnsureRunning(ctx context.Context) (OMLXManagedConfig, error) {
	return m.ensureRunningInternal(ctx, false)
}

func (m *OMLXManager) ensureRunningInternal(ctx context.Context, useInitialBackoff bool) (OMLXManagedConfig, error) {
	if err := ctx.Err(); err != nil {
		return OMLXManagedConfig{}, err
	}
	m.stateMu.Lock()
	if m.closed {
		m.stateMu.Unlock()
		return OMLXManagedConfig{}, ErrOMLXClosed
	}
	if m.userStopped {
		m.stateMu.Unlock()
		return OMLXManagedConfig{}, ErrOMLXUserStopped
	}
	if !m.isManagedNeededLocked() {
		m.stateMu.Unlock()
		return OMLXManagedConfig{}, ErrOMLXNotNeeded
	}
	if existing := m.inflight; existing != nil {
		m.stateMu.Unlock()
		select {
		case <-ctx.Done():
			return OMLXManagedConfig{}, ctx.Err()
		case <-existing.done:
			return existing.cfg, existing.err
		}
	}
	flight := &ensureFlight{done: make(chan struct{})}
	flightCtx, flightCancel := context.WithTimeout(m.lifetimeCtx(), 60*time.Second)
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
			m.recovering = false
			m.stateMu.Unlock()
			close(flight.done)
			m.publishLifecycleEvent("ensure_done")
		}()
		flight.cfg, flight.err = m.executeAutoEnsure(recCtx, capturedIntent, useInitialBackoff)
	}()

	select {
	case <-ctx.Done():
		return OMLXManagedConfig{}, ctx.Err()
	case <-flight.done:
		return flight.cfg, flight.err
	}
}

func (m *OMLXManager) checkAutoIntentLocked(capturedIntent uint64) error {
	if m.closed {
		return ErrOMLXClosed
	}
	if m.userStopped {
		return ErrOMLXUserStopped
	}
	if !m.isManagedNeededLocked() {
		return ErrOMLXNotNeeded
	}
	if m.intentGen != capturedIntent {
		return context.Canceled
	}
	return nil
}

func (m *OMLXManager) executeAutoEnsure(ctx context.Context, capturedIntent uint64, useInitialBackoff bool) (OMLXManagedConfig, error) {
	cfg, err := m.updateConfig(nil)
	if err != nil {
		return cfg, err
	}
	if !cfg.AutoStart {
		return cfg, ErrOMLXAutoStartDisabled
	}

	// Fast-path health check: if already alive and healthy, reuse without spending retry budget.
	if m.managedPID() > 0 && m.healthy(ctx, cfg) {
		return cfg, nil
	}

	m.stateMu.Lock()
	if err := m.checkAutoIntentLocked(capturedIntent); err != nil {
		m.stateMu.Unlock()
		return cfg, err
	}
	now := m.now()
	m.pruneAutoAttemptsLocked(now)
	if len(m.autoAttempts) >= omlxAutoRetryMaxAttempt {
		m.circuitTripped = true
		m.lastAutoErr = ErrOMLXCircuitOpen.Error()
		m.stateMu.Unlock()
		m.publishLifecycleEvent("circuit_open")
		return cfg, ErrOMLXCircuitOpen
	}
	attemptIdx := len(m.autoAttempts)
	var delay time.Duration
	if attemptIdx > 0 || useInitialBackoff {
		idx := min(attemptIdx, len(omlxAutoBackoffSchedule)-1)
		delay = m.applyJitter(omlxAutoBackoffSchedule[idx])
	}
	m.recovering = true
	m.stateMu.Unlock()
	m.publishLifecycleEvent("recovering")

	if delay > 0 {
		select {
		case <-ctx.Done():
			m.stateMu.Lock()
			reasonErr := m.checkAutoIntentLocked(capturedIntent)
			m.stateMu.Unlock()
			if reasonErr != nil {
				return cfg, reasonErr
			}
			return cfg, ctx.Err()
		case <-m.after(delay):
		}
	}

	// Re-check config and intent right before acquiring processMu and launching.
	cfg, err = m.updateConfig(nil)
	if err != nil {
		return cfg, err
	}
	if !cfg.AutoStart {
		return cfg, ErrOMLXAutoStartDisabled
	}

	m.processMu.Lock()
	defer m.processMu.Unlock()

	if m.managedPID() > 0 && m.healthy(ctx, cfg) {
		return cfg, nil
	}

	m.stateMu.Lock()
	if err := m.checkAutoIntentLocked(capturedIntent); err != nil {
		m.stateMu.Unlock()
		return cfg, err
	}
	now = m.now()
	m.pruneAutoAttemptsLocked(now)
	if len(m.autoAttempts) >= omlxAutoRetryMaxAttempt {
		m.circuitTripped = true
		m.lastAutoErr = ErrOMLXCircuitOpen.Error()
		m.stateMu.Unlock()
		m.publishLifecycleEvent("circuit_open")
		return cfg, ErrOMLXCircuitOpen
	}
	// Count attempt right before actual launch; brief startup success does not clear history.
	m.autoAttempts = append(m.autoAttempts, now)
	m.stateMu.Unlock()

	startedCfg, err := m.startLocked(ctx, capturedIntent, false)
	if err != nil {
		m.stateMu.Lock()
		m.lastAutoErr = err.Error()
		m.stateMu.Unlock()
		return startedCfg, err
	}
	m.stateMu.Lock()
	m.lastAutoErr = ""
	m.circuitTripped = false
	m.stateMu.Unlock()
	return startedCfg, nil
}

func (m *OMLXManager) StartManagedServer(ctx context.Context) (OMLXManagedConfig, error) {
	m.stateMu.Lock()
	if m.closed {
		m.stateMu.Unlock()
		return OMLXManagedConfig{}, ErrOMLXClosed
	}
	m.userStopped = false
	m.circuitTripped = false
	m.lastAutoErr = ""
	m.intentGen++
	intent := m.intentGen
	cancel := m.recoveryCancel
	m.stateMu.Unlock()
	if cancel != nil {
		cancel()
	}

	m.processMu.Lock()
	cfg, err := m.startLocked(ctx, intent, true)
	m.processMu.Unlock()
	if err == nil {
		m.stateMu.Lock()
		m.autoAttempts = nil
		m.circuitTripped = false
		m.lastAutoErr = ""
		m.stateMu.Unlock()
	}
	m.publishLifecycleEvent("manual_start")
	return cfg, err
}

func (m *OMLXManager) startLocked(parent context.Context, expectedIntent uint64, manual bool) (OMLXManagedConfig, error) {
	ctx, cancel := context.WithTimeout(parent, 60*time.Second)
	defer cancel()
	detach := context.AfterFunc(m.lifetimeCtx(), cancel)
	defer detach()
	if err := m.lifetimeCtx().Err(); err != nil {
		return OMLXManagedConfig{}, err
	}
	m.stateMu.Lock()
	if m.closed {
		m.stateMu.Unlock()
		return OMLXManagedConfig{}, ErrOMLXClosed
	}
	if !manual {
		if err := m.checkAutoIntentLocked(expectedIntent); err != nil {
			m.stateMu.Unlock()
			return OMLXManagedConfig{}, err
		}
	}
	m.stateMu.Unlock()

	cfg, err := m.updateConfig(nil)
	if err != nil {
		return cfg, err
	}
	cli := cliPath(m.detectInstall(m.home()))
	if cli == "" {
		return cfg, errors.New("oMLX: omlx-cli not installed")
	}

	// Check existing live own child or verified cross-process server.
	existingRun := m.currentActiveRun()
	existingPID := 0
	if existingRun != nil {
		existingPID = existingRun.pid
	} else {
		existingPID = m.managedPID()
	}
	if existingPID > 0 {
		if m.healthy(ctx, cfg) {
			return cfg, nil
		}
		if ctx.Err() != nil {
			return cfg, ctx.Err()
		}
		// Never kill a live process on a single transient health probe failure; re-check once.
		stillAlive := false
		if existingRun != nil {
			stillAlive = !existingRun.isExited()
		} else {
			stillAlive = m.managedPID() == existingPID
		}
		if stillAlive {
			select {
			case <-ctx.Done():
				return cfg, ctx.Err()
			case <-m.after(m.recheckDelay()):
			}
			if m.healthy(ctx, cfg) {
				return cfg, nil
			}
			if ctx.Err() != nil {
				return cfg, ctx.Err()
			}
		}
		if err = m.stopLocked(ctx, stopReasonUnhealthyReplace, true); err != nil {
			return cfg, err
		}
	}

	port, err := m.allocFreePort(cfg.Port)
	if err != nil {
		return cfg, err
	}
	if port != cfg.Port {
		cfg, err = m.updateConfig(func(current *OMLXManagedConfig) { current.Port = port })
		if err != nil {
			return cfg, err
		}
	}
	if err = os.MkdirAll(cfg.ModelDir, 0o755); err != nil {
		return cfg, err
	}
	dir := managedDir(m.home())
	if err = checkManagedDir(m.home()); err != nil {
		return cfg, err
	}
	if err = writeIdleTimeout(dir, cfg.IdleTimeoutSeconds); err != nil {
		return cfg, err
	}
	logPath := m.ManagedLogPath()
	if err = os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return cfg, err
	}
	logFile, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return cfg, err
	}
	defer logFile.Close()

	args := []string{"serve", "--headless", "--base-path", dir, "--model-dir", cfg.ModelDir, "--host", "127.0.0.1", "--port", strconv.Itoa(cfg.Port), "--api-key", cfg.APIKey, "--memory-guard", effectiveMemoryGuard(cfg.MemoryGuard)}
	if cfg.HFEndpoint != "" {
		args = append(args, "--hf-endpoint", cfg.HFEndpoint)
	}
	proxy := cfg.HTTPProxy
	if proxy == "" {
		req, _ := http.NewRequest(http.MethodGet, "https://huggingface.co", nil)
		if detected, _ := native.SystemProxyFunc(req); detected != nil {
			proxy = detected.String()
		}
	}
	if proxy != "" {
		args = append(args, "--http-proxy", proxy, "--https-proxy", proxy)
	}
	if ctx.Err() != nil {
		return cfg, ctx.Err()
	}

	proc, err := m.startManagedProcess(cli, args, logFile)
	if err != nil {
		return cfg, err
	}

	pid := proc.PID()
	m.stateMu.Lock()
	m.nextGen++
	gen := m.nextGen
	run := &managedRun{
		pid:        pid,
		gen:        gen,
		instanceID: newInstanceID(),
		channel:    buildinfo.Channel,
		managedDir: dir,
		startedAt:  m.now(),
		proc:       proc,
		done:       make(chan struct{}),
		starting:   true,
	}
	m.activeRun = run
	m.stateMu.Unlock()

	if info, ierr := m.inspectProcess(pid); ierr == nil && info.StartTime != "" {
		run.mu.Lock()
		run.processStart = info.StartTime
		run.mu.Unlock()
	}

	m.childPID.Store(int64(pid))
	regEntry := childRegistryEntry{
		managedDir: dir,
		channel:    run.channel,
		gen:        gen,
		instanceID: run.instanceID,
	}
	managedChildren.Store(pid, regEntry)

	go m.waitRun(run, regEntry)

	meta := managedInstanceMeta{
		PID:          pid,
		Generation:   gen,
		InstanceID:   run.instanceID,
		Channel:      run.channel,
		ManagedDir:   resolveCleanPath(dir),
		StartedAt:    run.startedAt.UnixNano(),
		ProcessStart: run.processStart,
		Port:         cfg.Port,
	}
	if !run.isExited() {
		if err = m.writePIDOwned(dir, meta); err != nil {
			_ = m.stopOwnRunLocked(context.Background(), run, stopReasonStartupRollback)
			return cfg, err
		}
		if run.isExited() {
			_ = m.removePIDIfOwned(dir, pid, gen, run.instanceID)
		}
	}

	pollPeriod := m.startupPollInterval()
	for {
		select {
		case <-ctx.Done():
			_ = m.stopOwnRunLocked(context.Background(), run, stopReasonStartupRollback)
			return cfg, ctx.Err()
		case <-run.done:
			_ = m.removePIDIfOwned(dir, pid, gen, run.instanceID)
			return cfg, fmt.Errorf("oMLX exited before startup; see %s", logPath)
		case <-m.after(pollPeriod):
			if m.healthy(ctx, cfg) {
				run.markStarted()
				return cfg, nil
			}
		}
	}
}

func (m *OMLXManager) waitRun(run *managedRun, regEntry childRegistryEntry) {
	res := run.proc.Wait()
	stopReason, starting := run.markExited(res)
	duration := m.now().Sub(run.startedAt)

	exitCodeStr := "unknown"
	if res.Known {
		exitCodeStr = strconv.Itoa(res.ExitCode)
	}
	sigStr := "none"
	if res.Signaled {
		sigStr = res.Signal.String()
	}
	reasonStr := string(stopReason)
	if reasonStr == "" {
		reasonStr = "unexpected"
	}
	m.logEvent("oMLX exited: pid=%d channel=%s gen=%d duration=%s starting=%t requested=%t stop_reason=%s exit_code=%s signaled=%t signal=%s",
		run.pid, run.channel, run.gen, duration.Round(time.Millisecond), starting, stopReason != stopReasonNone, reasonStr, exitCodeStr, res.Signaled, sigStr)

	managedChildren.CompareAndDelete(run.pid, regEntry)
	m.childPID.CompareAndSwap(int64(run.pid), 0)
	// Close run.done BEFORE enqueueing teardown so stopOwnRunLocked (holding processMu) never deadlocks.
	close(run.done)
	m.enqueueExitTeardown(run)
}

func (m *OMLXManager) stopOwnRunLocked(ctx context.Context, run *managedRun, reason omlxStopReason) error {
	if run == nil {
		return nil
	}
	run.setStopReason(reason)

	select {
	case <-run.done:
		// Already exited; no signal needed.
	default:
		if err := m.sendSignal(run.pid, run.gen, reason, syscall.SIGTERM, func() error {
			return run.proc.Signal(syscall.SIGTERM)
		}); err != nil && !errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		killed := false
		timeoutCh := m.after(m.graceTimeout())
	waiting:
		for {
			select {
			case <-run.done:
				break waiting
			case <-ctx.Done():
				if killed {
					return ctx.Err()
				}
				ctx = context.Background()
				timeoutCh = m.after(0)
			case <-timeoutCh:
				if killed {
					return errors.New("oMLX: process did not exit")
				}
				// Re-verify child has not exited right before escalating to SIGKILL.
				select {
				case <-run.done:
					break waiting
				default:
				}
				if err := m.sendSignal(run.pid, run.gen, reason, syscall.SIGKILL, func() error {
					return run.proc.Signal(syscall.SIGKILL)
				}); err != nil && !errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.ESRCH) {
					return err
				}
				killed = true
				timeoutCh = m.after(m.killTimeout())
			}
		}
	}

	m.stateMu.Lock()
	if m.activeRun == run {
		m.activeRun = nil
	}
	m.stateMu.Unlock()
	m.childPID.CompareAndSwap(int64(run.pid), 0)
	_ = m.removePIDIfOwned(run.managedDir, run.pid, run.gen, run.instanceID)
	return nil
}

func (m *OMLXManager) stopLocked(ctx context.Context, reason omlxStopReason, allowVerifiedCrossProcess bool) error {
	m.stateMu.Lock()
	ownRun := m.activeRun
	m.stateMu.Unlock()
	if ownRun != nil {
		return m.stopOwnRunLocked(ctx, ownRun, reason)
	}
	if !allowVerifiedCrossProcess {
		return nil
	}

	home := m.home()
	if err := checkManagedDir(home); err != nil {
		return err
	}
	dir := managedDir(home)
	pid, meta, ok := m.readDiskPID(dir)
	if !ok {
		return nil
	}

	info, verified := m.verifyCrossProcess(pid, dir, buildinfo.Channel, meta)
	if !verified {
		if info.Alive {
			m.logEvent("oMLX signal refused: caller_pid=%d target_pid=%d channel=%s reason=%s detail=unverified_owner",
				os.Getpid(), pid, buildinfo.Channel, string(reason))
			return ErrOMLXUnverifiedOwner
		}
		// Process is already dead; clean up PID file ONLY if companion meta proves it belongs to this channel/dir.
		if meta != nil && meta.PID == pid && resolveCleanPath(meta.ManagedDir) == resolveCleanPath(dir) && meta.Channel == buildinfo.Channel {
			_ = m.removePIDIfOwned(dir, pid, meta.Generation, meta.InstanceID)
		}
		return nil
	}

	if err := m.sendSignal(pid, 0, reason, syscall.SIGTERM, func() error {
		return m.signalProcess(pid, syscall.SIGTERM)
	}); err != nil && !errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.ESRCH) {
		return err
	}

	killed := false
	timeoutCh := m.after(m.graceTimeout())
	pollInterval := m.pollInterval()
	pollCh := m.after(pollInterval)
	isInProcess := m.inspectProcessFn == nil
	if isInProcess {
		_, isInProcess = managedChildren.Load(pid)
	}
waiting:
	for {
		select {
		case <-pollCh:
			if isInProcess {
				if _, stillRegistered := managedChildren.Load(pid); !stillRegistered {
					break waiting
				}
			} else {
				cur, err := m.inspectProcess(pid)
				if err != nil || !cur.Alive || (info.StartTime != "" && cur.StartTime != "" && cur.StartTime != info.StartTime) {
					break waiting
				}
			}
			pollCh = m.after(pollInterval)
		case <-ctx.Done():
			if killed {
				return ctx.Err()
			}
			ctx = context.Background()
			timeoutCh = m.after(0)
		case <-timeoutCh:
			if killed {
				return errors.New("oMLX: process did not exit")
			}
			// Re-verify ownership and birth time right before upgrading to SIGKILL.
			curInfo, stillOwned := m.verifyCrossProcess(pid, dir, buildinfo.Channel, meta)
			if !stillOwned {
				if !curInfo.Alive {
					break waiting
				}
				m.logEvent("oMLX signal refused: caller_pid=%d target_pid=%d channel=%s reason=%s signal=SIGKILL detail=reverify_failed",
					os.Getpid(), pid, buildinfo.Channel, string(reason))
				return ErrOMLXUnverifiedOwner
			}
			if info.StartTime != "" && curInfo.StartTime != "" && curInfo.StartTime != info.StartTime {
				m.logEvent("oMLX signal refused: caller_pid=%d target_pid=%d channel=%s reason=%s signal=SIGKILL detail=pid_reused",
					os.Getpid(), pid, buildinfo.Channel, string(reason))
				return ErrOMLXUnverifiedOwner
			}
			if err := m.sendSignal(pid, 0, reason, syscall.SIGKILL, func() error {
				return m.signalProcess(pid, syscall.SIGKILL)
			}); err != nil && !errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.ESRCH) {
				return err
			}
			killed = true
			timeoutCh = m.after(m.killTimeout())
		}
	}

	if meta != nil {
		_ = m.removePIDIfOwned(dir, pid, meta.Generation, meta.InstanceID)
	}
	return nil
}

func (m *OMLXManager) StopManagedServer(ctx context.Context) error {
	m.stateMu.Lock()
	m.userStopped = true
	m.intentGen++
	cancel := m.recoveryCancel
	m.stateMu.Unlock()
	if cancel != nil {
		cancel()
	}

	m.processMu.Lock()
	err := m.stopLocked(ctx, stopReasonUserStop, true)
	m.processMu.Unlock()
	m.verified.Store(nil)
	m.publishLifecycleEvent("user_stop")
	return err
}

func (m *OMLXManager) RestartManagedServer(ctx context.Context) (OMLXManagedConfig, error) {
	m.stateMu.Lock()
	if m.closed {
		m.stateMu.Unlock()
		return OMLXManagedConfig{}, ErrOMLXClosed
	}
	m.userStopped = false
	m.circuitTripped = false
	m.lastAutoErr = ""
	m.intentGen++
	intent := m.intentGen
	cancel := m.recoveryCancel
	m.stateMu.Unlock()
	if cancel != nil {
		cancel()
	}

	m.processMu.Lock()
	if err := m.stopLocked(ctx, stopReasonRestart, true); err != nil {
		m.processMu.Unlock()
		return OMLXManagedConfig{}, err
	}
	cfg, err := m.startLocked(ctx, intent, true)
	m.processMu.Unlock()
	if err == nil {
		m.stateMu.Lock()
		m.autoAttempts = nil
		m.circuitTripped = false
		m.lastAutoErr = ""
		m.stateMu.Unlock()
	}
	m.publishLifecycleEvent("user_restart")
	return cfg, err
}

// Close marks the manager permanently closed, cancels its lifecycle and any
// in-flight recovery, and stops ONLY a child process started by this manager.
// It NEVER reads server.pid from disk to signal or delete another process's state.
func (m *OMLXManager) Close() {
	if m == nil {
		return
	}
	m.stateMu.Lock()
	m.closed = true
	m.intentGen++
	recCancel := m.recoveryCancel
	cancel := m.cancel
	ownRun := m.activeRun
	m.stateMu.Unlock()

	if recCancel != nil {
		recCancel()
	}
	if cancel != nil {
		cancel()
	}

	if ownRun != nil {
		m.processMu.Lock()
		m.stateMu.Lock()
		current := m.activeRun
		m.stateMu.Unlock()
		if current != nil {
			_ = m.stopOwnRunLocked(context.Background(), current, stopReasonClose)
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

func (m *OMLXManager) StartServer(ctx context.Context, baseURL, credKey string) error {
	_, err := m.StartManagedServer(ctx)
	return err
}
