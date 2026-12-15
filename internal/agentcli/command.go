package agentcli

import (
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
	args := SplitArgs(cfg.ExtraArgs)
	if agent.Provider == "custom" {
		for index, arg := range args {
			args[index] = strings.ReplaceAll(arg, "{prompt}", prompt)
		}
		if strings.Contains(cfg.ExtraArgs, "{prompt}") {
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
