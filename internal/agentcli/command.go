package agentcli

import (
	"slices"
	"strings"
	"unicode"

	"github.com/ybbapp/mypeless/internal/domain"
)

func ShellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func SplitArgs(raw string) []string {
	var args []string
	var word strings.Builder
	var quote rune
	started, escaped := false, false
	for _, char := range raw {
		switch {
		case escaped:
			if quote == '"' && !strings.ContainsRune("\\\"$`\n", char) {
				word.WriteByte('\\')
			}
			if char != '\n' {
				word.WriteRune(char)
				started = true
			}
			escaped = false
		case char == '\\' && quote != '\'':
			escaped = true
		case quote != 0 && char == quote:
			quote = 0
		case quote == 0 && (char == '\'' || char == '"'):
			quote, started = char, true
		case quote == 0 && unicode.IsSpace(char):
			if started {
				args = append(args, word.String())
				word.Reset()
				started = false
			}
		default:
			word.WriteRune(char)
			started = true
		}
	}
	if escaped {
		word.WriteByte('\\')
	}
	if started || escaped {
		args = append(args, word.String())
	}
	return args
}

func BuildCommand(cfg domain.AgentCLIConfig, det Detection, prompt string) ([]string, bool) {
	agent := det.Active
	if agent == nil || agent.Path == "" {
		return nil, false
	}
	return buildCommandForAgent(cfg, *agent, prompt)
}

func extraArgsFor(cfg domain.AgentCLIConfig, agent DetectedAgent) string {
	if cfg.Provider != agent.Provider {
		return ""
	}
	return cfg.ExtraArgs
}

func buildCommandForAgent(cfg domain.AgentCLIConfig, agent DetectedAgent, prompt string) ([]string, bool) {
	extra := extraArgsFor(cfg, agent)
	args := SplitArgs(extra)
	if agent.Provider == "custom" {
		for index, arg := range args {
			args[index] = strings.ReplaceAll(arg, "{prompt}", prompt)
		}
		if strings.Contains(extra, "{prompt}") {
			prompt = ""
		}
	}
	argv := append([]string{agent.Path}, args...)
	if prompt != "" {
		switch agent.Provider {
		case "agy", "gemini":
			argv = append(argv, "-i")
		case "opencode":
			argv = append(argv, "--prompt")
		}
		argv = append(argv, prompt)
	}
	return argv, true
}

func BuildHeadlessCommand(cfg domain.AgentCLIConfig, det Detection, prompt string) ([]string, bool) {
	agent := det.Active
	if agent == nil || agent.Path == "" {
		return nil, false
	}
	return buildHeadlessCommandForAgent(cfg, *agent, prompt)
}

func buildHeadlessCommandForAgent(cfg domain.AgentCLIConfig, agent DetectedAgent, prompt string) ([]string, bool) {
	argv := []string{agent.Path}
	extra := SplitArgs(extraArgsFor(cfg, agent))
	switch agent.Provider {
	case "codex":
		argv = append(argv, "exec")
		if !slices.Contains(extra, "--json") {
			argv = append(argv, "--json")
		}
		if !slices.Contains(extra, "--skip-git-repo-check") {
			argv = append(argv, "--skip-git-repo-check")
		}
		if !slices.ContainsFunc(extra, func(arg string) bool {
			return arg == "-s" || arg == "--sandbox" || strings.HasPrefix(arg, "--sandbox=") || arg == "--dangerously-bypass-approvals-and-sandbox"
		}) {
			argv = append(argv, "--sandbox", "workspace-write")
		}
	case "claude", "agy":
		if !slices.ContainsFunc(extra, func(arg string) bool { return arg == "--output-format" || strings.HasPrefix(arg, "--output-format=") }) {
			argv = append(argv, "--output-format", "stream-json")
			if agent.Provider == "claude" && !slices.Contains(extra, "--verbose") {
				argv = append(argv, "--verbose")
			}
		}
	case "opencode":
		argv = append(argv, "run")
	}
	argv = append(argv, extra...)
	switch agent.Provider {
	case "agy":
		if !slices.Contains(extra, "--dangerously-skip-permissions") {
			argv = append(argv, "--dangerously-skip-permissions")
		}
		return append(argv, "--mode", "auto", "-p", prompt), true
	case "claude":
		return append(argv, "-p", prompt, "--permission-mode", "acceptEdits"), true
	case "pi", "gemini":
		return append(argv, "-p", prompt), true
	case "custom":
		return buildCommandForAgent(cfg, agent, prompt)
	case "codex", "opencode":
	default:
		return nil, false
	}
	return append(argv, prompt), true
}
