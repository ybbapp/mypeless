package agentcli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	SourceTest         = "test"
	SourceDiagnosis    = "diagnosis"
	SourceMaintenance  = "maintenance"
	SourceTroubleshoot = "troubleshoot"
)

type LaunchRequest struct {
	Title, WorkDir, Prompt, Source string
}

type LaunchResult struct {
	FallbackUsed                               bool
	Launched, FallbackCopy                     bool
	AgentProvider, AgentPath, Terminal, Reason string
}

var tabSequence atomic.Uint64

var apps = map[string]string{
	"ghostty":  "/Applications/Ghostty.app",
	"iterm":    "/Applications/iTerm.app",
	"terminal": "/System/Applications/Utilities/Terminal.app",
}

func (manager Manager) Launch(ctx context.Context, cfg domain.AgentCLIConfig, req LaunchRequest) LaunchResult {
	if manager.statFn == nil {
		manager = *NewManager()
	}
	if req.Source == SourceSetup {
		if agentNames[cfg.Provider] == "" || strings.TrimSpace(req.Prompt) == "" || strings.HasPrefix(strings.TrimSpace(req.Prompt), "-") {
			return LaunchResult{FallbackCopy: true, Reason: "not_installed"}
		}
		cfg = domain.AgentCLIConfig{Provider: cfg.Provider, Terminal: cfg.Terminal, LaunchMode: "terminal", FallbackEnabled: new(false)}
		req.WorkDir = ""
	}
	switch cfg.LaunchMode {
	case "herdr":
		cfg.Terminal = "herdr"
	case "terminal":
	default:
		if manager.runner == nil {
			manager.runner = NewRunner(&manager)
		}
		started, fallback := manager.runner.Start(ctx, cfg, req, "manual", nil)
		if fallback {
			return LaunchResult{FallbackCopy: true, Reason: "not_installed"}
		}
		if !started {
			return LaunchResult{Reason: "busy"}
		}
		state := manager.runner.State()
		return LaunchResult{Launched: true, AgentProvider: state.AgentProvider, FallbackUsed: state.FallbackNote != ""}
	}
	det := manager.detect(ctx, cfg, false)
	argv, ok := BuildCommand(cfg, det, req.Prompt)
	if !ok {
		return LaunchResult{FallbackCopy: true, Reason: "not_installed"}
	}
	if len(det.AvailableTerminals) == 0 || cfg.LaunchMode == "herdr" && !cfg.AutoFallback() && !slices.Contains(det.AvailableTerminals, "herdr") {
		return LaunchResult{FallbackCopy: true, Reason: "no_terminal"}
	}
	terminal := cfg.Terminal
	if !slices.Contains(det.AvailableTerminals, terminal) {
		terminal = det.AvailableTerminals[0]
	}
	result := LaunchResult{AgentProvider: det.Active.Provider, AgentPath: argv[0], Terminal: terminal}
	result.FallbackUsed = det.FallbackUsed || cfg.LaunchMode == "herdr" && terminal != "herdr"
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := manager.open(ctx, terminal, argv, req); err != nil {
		result.FallbackCopy, result.Reason = true, "launch_failed"
	} else {
		result.Launched = true
	}
	return result
}

func (manager Manager) open(ctx context.Context, terminal string, argv []string, req LaunchRequest) error {
	if strings.ContainsRune(req.WorkDir, 0) {
		return os.ErrInvalid
	}
	for _, arg := range argv {
		if strings.ContainsRune(arg, 0) {
			return os.ErrInvalid
		}
	}
	if terminal == "herdr" {
		payload := map[string]any{"argv": argv, "focus": true}
		title := req.Title
		if title == "" {
			title = "Mypeless"
		}
		payload["name"] = fmt.Sprintf("%s · %s #%d", title, time.Now().Format("15:04:05"), tabSequence.Add(1))
		if req.WorkDir != "" {
			payload["folder"] = req.WorkDir
		}
		encoded, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		return manager.execRunner(ctx, manager.resolve("herdr-app"), "do", "tab.new", string(encoded))
	}
	var script strings.Builder
	script.WriteString("#!/bin/sh\n/bin/rm -f \"$0\"\n")
	if req.WorkDir != "" {
		script.WriteString("cd -- " + ShellQuote(req.WorkDir) + " || exit 1\n")
	}
	if req.Source == SourceSetup {
		script.WriteString(`work=$(/usr/bin/mktemp -d /tmp/mypeless-setup.XXXXXXXX) || exit 1
trap '/bin/rmdir "$work" 2>/dev/null || true' EXIT
cd "$work" || exit 1
/usr/bin/env -i HOME=` + ShellQuote(manager.home) + " PATH=/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin TERM=xterm-256color LANG=en_US.UTF-8")
	} else {
		script.WriteString("exec")
	}
	for _, arg := range argv {
		script.WriteString(" " + ShellQuote(arg))
	}
	script.WriteByte('\n')
	file, err := os.CreateTemp("", "mypeless-*.command")
	if err != nil {
		return err
	}
	path := file.Name()
	defer func() {
		if err != nil {
			os.Remove(path)
		} else {
			time.AfterFunc(time.Minute, func() { os.Remove(path) })
		}
	}()
	_, err = file.WriteString(script.String())
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Chmod(path, 0700); err != nil {
		return err
	}
	args := []string{"-a", apps[terminal], path}
	if terminal == "ghostty" {
		args = []string{"-na", apps[terminal], "--args", "-e", path}
	}
	err = manager.execRunner(ctx, "/usr/bin/open", args...)
	return err
}
