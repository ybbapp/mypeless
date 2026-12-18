package stt

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/native"
)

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
	rand.Read(key[:])
	return hex.EncodeToString(key[:])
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
	if err = os.MkdirAll(dir, 0700); err != nil {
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
	if !filepath.IsAbs(home) {
		return errors.New("oMLX: missing home directory")
	}
	if info, err := os.Lstat(managedDir(home)); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return errors.New("oMLX: private directory must not be a symlink")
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
		port, err := freePort(start)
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
	return cfg, writePrivateJSON(filepath.Join(managedDir(home), "managed.json"), cfg)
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
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode()&0111 != 0 {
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
	if err != nil {
		return false, false
	}
	_, err = readManaged(home)
	return defaultDetectOMLXInstall(home) != "", err == nil
}

func (m *OMLXManager) pidPath() string { return filepath.Join(managedDir(m.home()), "server.pid") }

func matchesManagedOMLXCommand(cmdLine, basePath string) bool {
	trimmed := strings.TrimSpace(cmdLine)
	if trimmed == "" {
		return false
	}
	marker := " serve --headless --base-path " + basePath + " --model-dir "
	if strings.Contains(trimmed, marker) {
		return true
	}
	// Real oMLX invokes setproctitle("omlx-server") right after startup, replacing argv in ps output.
	return trimmed == "omlx-server" || strings.HasPrefix(trimmed, "omlx-server ")
}

// Managers in this process can verify their own live children even when
// sandbox restrictions prevent running ps. Never trust the PID file alone.
var managedChildren sync.Map // PID -> managed directory

func (m *OMLXManager) managedPID() int {
	if pid := int(m.childPID.Load()); pid > 0 {
		return pid
	}
	if checkManagedDir(m.home()) != nil {
		return 0
	}
	raw, err := os.ReadFile(m.pidPath())
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 1 {
		return 0
	}
	if dir, ok := managedChildren.Load(pid); ok && dir == managedDir(m.home()) {
		return pid
	}
	output, err := exec.Command("/bin/ps", "-ww", "-p", strconv.Itoa(pid), "-o", "command=").Output()
	if err != nil || !matchesManagedOMLXCommand(string(output), managedDir(m.home())) {
		return 0
	}
	return pid
}

func (m *OMLXManager) process() *os.Process {
	if m.child != nil {
		select {
		case <-m.exited:
			m.child = nil
			m.exited = nil
		default:
			return m.child
		}
	}
	if pid := m.managedPID(); pid > 0 {
		proc, _ := os.FindProcess(pid)
		return proc
	}
	return nil
}

func (m *OMLXManager) StartManagedServer(ctx context.Context) (OMLXManagedConfig, error) {
	m.processMu.Lock()
	defer m.processMu.Unlock()
	return m.start(ctx)
}

func (m *OMLXManager) start(parent context.Context) (OMLXManagedConfig, error) {
	ctx, cancel := context.WithTimeout(parent, 60*time.Second)
	defer cancel()
	detach := context.AfterFunc(m.lifetime, cancel)
	defer detach()
	if err := m.lifetime.Err(); err != nil {
		return OMLXManagedConfig{}, err
	}
	cfg, err := m.updateConfig(nil)
	if err != nil {
		return cfg, err
	}
	cli := cliPath(m.detectInstall(m.home()))
	if cli == "" {
		return cfg, errors.New("oMLX: omlx-cli not installed")
	}
	if proc := m.process(); proc != nil {
		if m.healthy(ctx, cfg) {
			return cfg, nil
		}
		if ctx.Err() != nil {
			return cfg, ctx.Err()
		}
		if err = m.stop(ctx); err != nil {
			return cfg, err
		}
	}
	port, err := freePort(cfg.Port)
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
	if err = writeIdleTimeout(dir, cfg.IdleTimeoutSeconds); err != nil {
		return cfg, err
	}
	logPath := m.ManagedLogPath()
	if err = os.MkdirAll(filepath.Dir(logPath), 0700); err != nil {
		return cfg, err
	}
	logFile, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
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
	cmd := exec.Command(cli, args...)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err = cmd.Start(); err != nil {
		return cfg, err
	}
	exited := make(chan struct{})
	m.child = cmd.Process
	m.childPID.Store(int64(cmd.Process.Pid))
	m.exited = exited
	startedPID := int64(cmd.Process.Pid)
	managedChildren.Store(cmd.Process.Pid, dir)
	go func() {
		_ = cmd.Wait()
		managedChildren.CompareAndDelete(cmd.Process.Pid, dir)
		m.childPID.CompareAndSwap(startedPID, 0)
		close(exited)
	}()
	if err = writePrivateJSON(m.pidPath(), cmd.Process.Pid); err != nil {
		_ = m.stop(context.Background())
		return cfg, err
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = m.stop(context.Background())
			return cfg, ctx.Err()
		case <-exited:
			_ = os.Remove(m.pidPath())
			return cfg, fmt.Errorf("oMLX exited before startup; see %s", logPath)
		case <-ticker.C:
			if m.healthy(ctx, cfg) {
				return cfg, nil
			}
		}
	}
}

func (m *OMLXManager) stop(ctx context.Context) error {
	proc := m.process()
	if proc != nil {
		if err := proc.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		timeout := time.NewTimer(4 * time.Second)
		defer timeout.Stop()
		poll := time.NewTicker(50 * time.Millisecond)
		defer poll.Stop()
		killed := false
	waiting:
		for {
			select {
			case <-m.exited:
				break waiting
			case <-poll.C:
				if m.exited == nil && m.managedPID() != proc.Pid {
					break waiting
				}
			case <-ctx.Done():
				if killed {
					return ctx.Err()
				}
				timeout.Reset(0)
				ctx = context.Background()
			case <-timeout.C:
				if killed {
					return errors.New("oMLX: process did not exit")
				}
				if m.exited == nil && m.managedPID() != proc.Pid {
					break waiting
				}
				if err := proc.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
					return err
				}
				killed = true
				timeout.Reset(2 * time.Second)
			}
		}
	}
	m.child = nil
	m.childPID.Store(0)
	m.exited = nil
	if err := checkManagedDir(m.home()); err != nil {
		return err
	}
	if err := os.Remove(m.pidPath()); !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (m *OMLXManager) StopManagedServer(ctx context.Context) error {
	m.processMu.Lock()
	defer m.processMu.Unlock()
	return m.stop(ctx)
}

func (m *OMLXManager) RestartManagedServer(ctx context.Context) (OMLXManagedConfig, error) {
	m.processMu.Lock()
	defer m.processMu.Unlock()
	if err := m.stop(ctx); err != nil {
		return OMLXManagedConfig{}, err
	}
	return m.start(ctx)
}

func (m *OMLXManager) Close() {
	m.cancel()
	_ = m.StopManagedServer(context.Background())
}

func (m *OMLXManager) StartServer(ctx context.Context, baseURL, credKey string) error {
	_, err := m.StartManagedServer(ctx)
	return err
}
