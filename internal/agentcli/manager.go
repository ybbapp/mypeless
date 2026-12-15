package agentcli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

type DetectedAgent struct {
	Provider, Name, Path string
	Installed            bool
}

type Detection struct {
	NotInstalled, Candidates []DetectedAgent
	FallbackUsed             bool
	Agents, Available        []DetectedAgent
	Active                   *DetectedAgent
	MissingConfigured        bool
	ConfiguredProvider       string
	AvailableTerminals       []string
}

var DefaultPriorityOrder = []string{"agy", "codex", "claude", "pi", "opencode", "gemini"}

var agentNames = map[string]string{
	"agy": "Antigravity (agy)", "codex": "Codex (codex)", "claude": "Claude Code (claude)",
	"pi": "Pi (pi)", "opencode": "OpenCode (opencode)", "gemini": "Gemini CLI (gemini)",
}

func NormalizePriorityOrder(order []string) []string {
	result := make([]string, 0, len(DefaultPriorityOrder))
	for _, providers := range [][]string{order, DefaultPriorityOrder} {
		for _, provider := range providers {
			if agentNames[provider] != "" && !slices.Contains(result, provider) {
				result = append(result, provider)
			}
		}
	}
	return result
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
	for _, provider := range NormalizePriorityOrder(cfg.PriorityOrder) {
		agent := DetectedAgent{Provider: provider, Name: agentNames[provider]}
		command := provider
		if cfg.Provider == provider && cfg.Command != "" {
			command = cfg.Command
		}
		agent.Path = manager.resolve(command)
		agent.Installed = agent.Path != ""
		det.Agents = append(det.Agents, agent)
		if agent.Installed {
			det.Available = append(det.Available, agent)
			if cfg.Provider == provider {
				det.Candidates = append(det.Candidates, agent)
			}
		} else {
			det.NotInstalled = append(det.NotInstalled, agent)
		}
	}
	if cfg.Provider == "custom" {
		path := manager.resolve(cfg.Command)
		custom := DetectedAgent{Provider: "custom", Name: "Custom", Path: path, Installed: path != ""}
		det.Agents = append(det.Agents, custom)
		if custom.Installed {
			det.Candidates = append(det.Candidates, custom)
		}
	}
	det.MissingConfigured = !auto && len(det.Candidates) == 0
	if auto || cfg.AutoFallback() {
		for _, agent := range det.Available {
			if agent.Provider != cfg.Provider {
				det.Candidates = append(det.Candidates, agent)
			}
		}
	}
	if len(det.Candidates) > 0 {
		det.Active = new(det.Candidates[0])
		det.FallbackUsed = det.MissingConfigured
	}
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
