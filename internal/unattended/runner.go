package unattended

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Runner executes external commands so Manager can be tested completely offline.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	return cmd.CombinedOutput()
}

// State is the unprivileged read-only status snapshot of the unattended service.
type State struct {
	Supported       bool
	Installed       bool
	Running         bool
	NeedsRepair     bool
	DaemonInstalled bool
	AgentInstalled  bool
	BinaryPath      string
	CurrentBinary   string
	Detail          string
}

// Manager queries, installs, and uninstalls the macOS unattended launchd service.
type Manager struct {
	cfg       Config
	runner    Runner
	supported bool
	readFile  func(string) ([]byte, error)
	exePath   func() (string, error)
}

// Option customizes a Manager instance.
type Option func(*Manager)

// WithRunner injects a custom command runner (used in unit tests).
func WithRunner(r Runner) Option {
	return func(m *Manager) {
		if r != nil {
			m.runner = r
		}
	}
}

// WithSupported overrides platform support detection (used in unit tests).
func WithSupported(supported bool) Option {
	return func(m *Manager) { m.supported = supported }
}

// WithReadFile overrides file reading (used in unit tests).
func WithReadFile(fn func(string) ([]byte, error)) Option {
	return func(m *Manager) {
		if fn != nil {
			m.readFile = fn
		}
	}
}

// WithExecutablePath overrides current executable resolution (used in unit tests).
func WithExecutablePath(fn func() (string, error)) Option {
	return func(m *Manager) {
		if fn != nil {
			m.exePath = fn
		}
	}
}

// NewManager creates a Manager using DefaultConfig() and system defaults.
func NewManager(opts ...Option) *Manager {
	return NewManagerWithConfig(DefaultConfig(), opts...)
}

// NewManagerWithConfig creates a Manager with an explicit Config.
func NewManagerWithConfig(cfg Config, opts ...Option) *Manager {
	m := &Manager{
		cfg:       cfg.normalized(),
		runner:    execRunner{},
		supported: IsSupported(),
		readFile:  os.ReadFile,
		exePath:   defaultExecutablePath,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

func defaultExecutablePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
		return filepath.Clean(resolved), nil
	}
	return filepath.Clean(exe), nil
}

// Config returns the normalized configuration used by this Manager.
func (m *Manager) Config() Config {
	if m == nil {
		return DefaultConfig()
	}
	return m.cfg
}

// CurrentExecutable returns the resolved path to the current application binary.
func (m *Manager) CurrentExecutable() (string, error) {
	if m == nil {
		return defaultExecutablePath()
	}
	if m.cfg.BinaryPath != "" {
		return ValidateBinaryPath(m.cfg.BinaryPath)
	}
	return m.exePath()
}

// Status inspects plist presence, binary path freshness, and launchd daemon state.
// It never requests root privileges.
func (m *Manager) Status(ctx context.Context) State {
	if m == nil {
		return State{Detail: "uninitialized"}
	}
	if !m.supported {
		return State{Supported: false, Detail: "unsupported_os"}
	}
	state := State{Supported: true}
	if cur, err := m.CurrentExecutable(); err == nil {
		state.CurrentBinary = filepath.Clean(cur)
	}

	daemonData, daemonErr := m.readFile(m.cfg.DaemonPlistPath())
	agentData, agentErr := m.readFile(m.cfg.AgentPlistPath())
	state.DaemonInstalled = daemonErr == nil
	state.AgentInstalled = agentErr == nil

	if !state.DaemonInstalled && !state.AgentInstalled {
		state.Detail = "not_installed"
		return state
	}

	state.Installed = state.DaemonInstalled && state.AgentInstalled
	daemonBin := ParseProgramBinary(daemonData)
	agentBin := ParseProgramBinary(agentData)
	if daemonBin != "" {
		state.BinaryPath = filepath.Clean(daemonBin)
	} else if agentBin != "" {
		state.BinaryPath = filepath.Clean(agentBin)
	}

	switch {
	case !state.DaemonInstalled || !state.AgentInstalled:
		state.NeedsRepair = true
		state.Detail = "missing_plist"
	case daemonBin == "" || agentBin == "":
		state.NeedsRepair = true
		state.Detail = "invalid_plist"
	case filepath.Clean(daemonBin) != filepath.Clean(agentBin):
		state.NeedsRepair = true
		state.Detail = "binary_mismatch"
	case state.CurrentBinary != "" && filepath.Clean(daemonBin) != state.CurrentBinary:
		state.NeedsRepair = true
		state.Detail = "binary_path_stale"
	}

	if state.DaemonInstalled {
		out, err := m.runner.Run(ctx, "launchctl", "print", "system/"+m.cfg.DaemonLabel())
		if err == nil && parseDaemonRunning(string(out)) {
			state.Running = true
		}
	}

	if state.Detail == "" {
		if state.Running {
			state.Detail = "running"
		} else {
			state.Detail = "stopped"
		}
	}
	return state
}

// Install writes both launchd plists and bootstraps the daemon via macOS native
// administrator authorization (osascript). Never invokes shell commands on non-darwin.
func (m *Manager) Install(ctx context.Context, appBinaryPath string) error {
	if m == nil {
		return ErrUnsupported
	}
	if !m.supported {
		return ErrUnsupported
	}
	script, err := m.cfg.BuildInstallScript(appBinaryPath)
	if err != nil {
		return err
	}
	return m.runPrivileged(ctx, script)
}

// Uninstall unloads the daemon and removes both plists and shared runtime state files.
func (m *Manager) Uninstall(ctx context.Context) error {
	if m == nil {
		return ErrUnsupported
	}
	if !m.supported {
		return ErrUnsupported
	}
	script, err := m.cfg.BuildUninstallScript()
	if err != nil {
		return err
	}
	return m.runPrivileged(ctx, script)
}

func (m *Manager) runPrivileged(ctx context.Context, shellScript string) error {
	out, err := m.runner.Run(ctx, "osascript", "-e", WrapOsascript(shellScript))
	if err == nil {
		return nil
	}
	msg := strings.TrimSpace(string(out))
	if isUserCanceled(msg, err) {
		return ErrCanceled
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if msg != "" {
		return fmt.Errorf("privileged operation failed: %s: %w", msg, err)
	}
	return fmt.Errorf("privileged operation failed: %w", err)
}

func isUserCanceled(output string, err error) bool {
	lower := strings.ToLower(output + " " + err.Error())
	return strings.Contains(lower, "user canceled") ||
		strings.Contains(lower, "user cancelled") ||
		strings.Contains(lower, "(-128)")
}
