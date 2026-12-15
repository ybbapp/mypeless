package agentcli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

type DetectedAgent struct {
	Provider, Name, Path string
	Installed            bool
}

type Detection struct {
	Agents, Available  []DetectedAgent
	Active             *DetectedAgent
	MissingConfigured  bool
	ConfiguredProvider string
	AvailableTerminals []string
}

type Manager struct {
	lookPath   func(string) (string, error)
	statFn     func(string) (os.FileInfo, error)
	execRunner func(context.Context, string, ...string) error
	home       string
	runner     *Runner
}

func NewManager() *Manager {
	home, _ := os.UserHomeDir()
	manager := &Manager{lookPath: exec.LookPath, statFn: os.Stat, home: home, execRunner: func(ctx context.Context, path string, args ...string) error {
		return exec.CommandContext(ctx, path, args...).Run()
	}}
	manager.runner = NewRunner(manager)
	return manager
}

func (manager *Manager) Runner() *Runner {
	return manager.runner
}

func (manager Manager) resolve(name string) string {
	if name == "" {
		return ""
	}
	if strings.HasPrefix(name, "~/") && manager.home != "" {
		name = filepath.Join(manager.home, name[2:])
	}
	if !strings.Contains(name, "/") {
		for _, dir := range []string{".local/bin", "/opt/homebrew/bin", "/usr/local/bin", ".opencode/bin", ".npm-global/bin", ".bun/bin", ".volta/bin", ".cargo/bin"} {
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(manager.home, dir)
			}
			path := filepath.Join(dir, name)
			if filepath.IsAbs(path) && manager.executable(path) {
				return path
			}
		}
		path, err := manager.lookPath(name)
		if err != nil {
			return ""
		}
		name = path
	}
	if filepath.IsAbs(name) && manager.executable(name) {
		return name
	}
	return ""
}

func (manager Manager) executable(path string) bool {
	info, err := manager.statFn(path)
	return err == nil && info.Mode().IsRegular() && info.Mode()&0111 != 0
}

func (manager Manager) Detect(cfg domain.AgentCLIConfig) Detection {
	return manager.detect(context.Background(), cfg, true)
}

func (manager Manager) detect(ctx context.Context, cfg domain.AgentCLIConfig, listAll bool) Detection {
	det := manager.detectAgents(cfg)
	if !listAll && det.Active == nil {
		return det
	}
	return manager.detectTerminals(ctx, cfg, listAll, det)
}

func (manager Manager) detectAgents(cfg domain.AgentCLIConfig) Detection {
	if manager.statFn == nil {
		manager = *NewManager()
	}
	det := Detection{ConfiguredProvider: cfg.Provider}
	auto := cfg.Provider == "" || cfg.Provider == "auto"
	presets := []DetectedAgent{
		{Provider: "agy", Name: "Antigravity (agy)"},
		{Provider: "codex", Name: "Codex (codex)"},
		{Provider: "claude", Name: "Claude Code (claude)"},
		{Provider: "pi", Name: "Pi (pi)"},
		{Provider: "opencode", Name: "OpenCode (opencode)"},
		{Provider: "gemini", Name: "Gemini CLI (gemini)"},
	}
	if cfg.Provider == "custom" {
		presets = append(presets, DetectedAgent{Provider: "custom", Name: "Custom"})
	}
	for _, agent := range presets {
		command := agent.Provider
		if cfg.Provider == agent.Provider && (cfg.Command != "" || agent.Provider == "custom") {
			command = cfg.Command
		}
		agent.Path = manager.resolve(command)
		agent.Installed = agent.Path != ""
		det.Agents = append(det.Agents, agent)
		if agent.Installed {
			det.Available = append(det.Available, agent)
			if det.Active == nil && (auto || cfg.Provider == agent.Provider) {
				det.Active = &agent
			}
		}
	}
	det.MissingConfigured = !auto && det.Active == nil
	return det
}

func (manager Manager) detectTerminals(ctx context.Context, cfg domain.AgentCLIConfig, listAll bool, det Detection) Detection {
	if manager.statFn == nil {
		manager = *NewManager()
	}
	if listAll || cfg.LaunchMode == "herdr" {
		if path := manager.resolve("herdr-app"); path != "" {
			probe, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
			defer cancel()
			if manager.execRunner(probe, path, "ls") == nil {
				det.AvailableTerminals = append(det.AvailableTerminals, "herdr")
			}
		}
	}
	for _, terminal := range []string{"ghostty", "iterm", "terminal"} {
		if info, err := manager.statFn(apps[terminal]); err == nil && info.IsDir() {
			det.AvailableTerminals = append(det.AvailableTerminals, terminal)
		}
	}
	return det
}
