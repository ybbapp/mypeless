// Package cli implements the versioned management interface of the desktop app.
package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/stt"
)

const (
	protocol = 1
	timeout  = 20 * time.Second
)

type Options struct {
	Version      string
	Language     domain.Language
	DatabasePath func() (string, error)
}

type settingsStore interface {
	LoadSettings(context.Context) (domain.Settings, error)
	CheckEndpoints(context.Context, domain.Settings) error
}

// Desktop supplies only the operations that may run in the signed app.
// The CLI process never initializes recording or starts the UI.
type Desktop struct {
	Controller interface {
		Snapshot() domain.AppSnapshot
		HotkeysActive() bool
		EditSettings(context.Context, func(*domain.Settings) error) error
		CheckPermissions(context.Context) (domain.PermissionStatus, error)
		OpenPermissionSettings(context.Context, domain.Permission) error
		ListAudioDevices(context.Context) ([]domain.AudioDevice, error)
		HasCredential(context.Context, string) (bool, error)
		TestSTTConnection(context.Context, domain.STTConfig) error
		TestLLMConnection(context.Context, domain.LLMConfig) error
	}
	// VerifiedOMLX reads an already authenticated, in-memory snapshot only.
	VerifiedOMLX func() (healthy bool, models []stt.OMLXModelInfo, known bool)
	Setup        *SetupCoordinator
	Store        settingsStore
	Version      string
}

type command struct {
	Name            string `json:"name"`
	Usage           string `json:"usage"`
	Effect          string `json:"effect"`
	RequiresDesktop bool   `json:"requiresDesktop"`
	Description     string `json:"description"`
}

var commands = []command{
	{"dictate", "dictate [DURATION] [--no-polish|--raw]", "provider_request", true, ""},
	{"listen", "listen [DURATION] [--no-polish|--raw]", "provider_request", true, ""},
	{"transcribe", "transcribe FILE [--no-polish|--raw]", "provider_request", true, ""},
	{"setup doctor", "setup doctor SID --json", "read", true, ""},
	{"setup inventory", "setup inventory SID --json", "read", true, ""},
	{"setup plan", "setup plan SID --dry-run KEY=VALUE ... --json", "preview", true, ""},
	{"setup submit", "setup submit SID PLAN --json", "review", true, ""},
	{"setup status", "setup status SID --json", "read", true, ""},
	{"help", "help [COMMAND]", "read", false, ""},
	{"version", "version", "read", false, ""},
	{"schema", "schema", "read", false, ""},
	{"status", "status", "read", false, ""},
	{"doctor", "doctor", "read", false, ""},
	{"config show", "config show", "read", false, ""},
	{"config get", "config get KEY", "read", false, ""},
	{"config set", "config set KEY=VALUE ... [--dry-run]", "write", false, ""},
	{"config reset", "config reset KEY ... [--dry-run]", "write", false, ""},
	{"devices", "devices", "read", true, ""},
	{"permissions", "permissions", "read", true, ""},
	{"permissions open", "permissions open PERMISSION", "open", true, ""},
	{"test", "test stt|llm", "provider_request", true, ""},
}

type invocation struct {
	command
	args         []string
	lang         domain.Language
	version      string
	source       string
	json, dryRun bool
	raw          bool
	duration     time.Duration
}

func (c invocation) t(key string, args ...any) string {
	return i18n.T(c.lang, "cli."+key, args...)
}

type problem struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Field   string `json:"field,omitempty"`
}

type envelope struct {
	SchemaVersion int      `json:"schemaVersion"`
	Version       string   `json:"version"`
	Command       string   `json:"command"`
	Source        string   `json:"source"`
	OK            bool     `json:"ok"`
	Data          any      `json:"data,omitempty"`
	Error         *problem `json:"error,omitempty"`
}

// Never include a raw snapshot, error or command line in a reply.
type output struct {
	Warning string `json:"warning,omitempty"`
	Exit    int    `json:"exit"`
	Body    string `json:"body"`
	Stderr  bool   `json:"stderr,omitempty"`
}

func (c invocation) result(data any, text string, issue *problem) output {
	var out output
	if issue != nil {
		out.Exit = 1
		switch issue.Code {
		case "usage", "unknown_field", "invalid_value", "duplicate_field", "read_only":
			out.Exit = 2
		}
		if text == "" {
			out.Stderr = !c.json
			text = issue.Message
		}
	}
	if c.json {
		encoded, err := json.Marshal(envelope{protocol, c.version, c.Name, c.source, issue == nil, data, issue})
		if err != nil {
			return c.fail("internal")
		}
		text = string(encoded)
	}
	out.Body = strings.TrimRight(text, "\n") + "\n"
	return out
}

func (c invocation) fail(code string) output {
	return c.result(nil, "", &problem{Code: code, Message: c.t("error." + code)})
}

func parse(args []string, lang domain.Language, version string) (invocation, bool) {
	c := invocation{lang: lang, version: version, source: "cli", json: slices.Contains(args, "--json")}
	var words []string
	help := false
	polishFlag := false
	for _, arg := range args {
		switch arg {
		case "--json":
		case "--polish", "--polish=true", "--polish=false", "--raw", "--no-polish":
			if polishFlag {
				return c, false
			}
			polishFlag = true
			c.raw = arg != "--polish" && arg != "--polish=true"
		case "--dry-run":
			c.dryRun = true
		case "-h", "--help":
			help = true
		case "-v", "--version":
			words = append(words, "version")
		default:
			if strings.HasPrefix(arg, "--") || len(arg) > 512 {
				return c, false
			}
			words = append(words, arg)
		}
	}
	if len(words) == 0 && !help {
		return c, false
	}
	if help && (len(words) == 0 || words[0] != "help") {
		words = append([]string{"help"}, words...)
	}
	if len(words) == 1 && words[0] == "config" {
		words = []string{"config", "show"}
	}
	for _, cmd := range commands {
		parts := strings.Fields(cmd.Name)
		if len(words) < len(parts) || !slices.Equal(words[:len(parts)], parts) || len(cmd.Name) <= len(c.Name) {
			continue
		}
		c.command, c.args = cmd, words[len(parts):]
	}
	if polishFlag && !c.speech() {
		return c, false
	}
	if strings.HasPrefix(c.Name, "setup ") {
		return c, c.validSetup()
	}
	if c.Name == "" || (c.dryRun && c.Effect != "write") {
		return c, false
	}
	switch c.Name {
	case "dictate", "listen":
		c.duration = 5 * time.Second
		if len(c.args) == 0 {
			return c, true
		}
		duration, err := time.ParseDuration(c.args[0])
		c.duration = duration
		return c, len(c.args) == 1 && err == nil && duration > 0 && duration <= time.Hour
	case "transcribe":
		return c, len(c.args) == 1 && c.args[0] != ""
	case "help":
		return c, len(c.args) <= 2
	case "config get":
		return c, len(c.args) == 1
	case "config set", "config reset":
		return c, len(c.args) > 0 && len(c.args) <= len(fields)
	case "test":
		return c, len(c.args) == 1 && (c.args[0] == "stt" || c.args[0] == "llm")
	case "permissions open":
		return c, len(c.args) == 1 && slices.Contains(permissionNames, domain.Permission(c.args[0]))
	default:
		return c, len(c.args) == 0
	}
}

func (c invocation) help() output {
	filter := strings.Join(c.args, " ")
	var entries []command
	var human strings.Builder
	fmt.Fprintln(&human, c.t("usage"))
	for _, cmd := range commands {
		if filter != "" && cmd.Name != filter && !strings.HasPrefix(cmd.Name, filter+" ") {
			continue
		}
		if strings.HasPrefix(cmd.Name, "setup ") {
			cmd.Description = setupDescription(c.lang, cmd.Name)
		} else {
			cmd.Description = c.t("command." + strings.ReplaceAll(cmd.Name, " ", "."))
		}
		entries = append(entries, cmd)
		fmt.Fprintf(&human, "  %-42s %s\n", cmd.Usage, cmd.Description)
	}
	if len(entries) == 0 {
		return c.fail("usage")
	}
	fmt.Fprintln(&human, c.t("guide"))
	data := map[string]any{"commands": entries, "guide": c.t("guide"), "permissions": permissionNames,
		"exitCodes": map[string]string{"0": "success", "1": "failure_or_failed_checks", "2": "invalid_arguments"}}
	if c.Name == "schema" || filter == "config" || strings.HasPrefix(filter, "config ") {
		data["fields"] = describeFields(&human, c)
	}
	if c.Name == "schema" || strings.HasPrefix(filter, "setup") {
		data["setup"] = setupSchema()
	}
	return c.result(data, human.String(), nil)
}

// Run handles commands before desktop logging, the single instance lock or
// app startup. JSON clients always receive one object on stdout.
func Run(ctx context.Context, opts Options, args []string, stdout, stderr io.Writer) int {
	c, valid := parse(args, opts.Language, opts.Version)
	var out output
	switch {
	case !valid:
		out = c.fail("usage")
	case c.Name == "help" || c.Name == "schema":
		out = c.help()
	case strings.HasPrefix(c.Name, "setup "):
		ctx, cancel := context.WithTimeout(ctx, timeout+2*time.Second)
		defer cancel()
		out = c.dispatch(ctx, "", args)
	case c.Name == "version":
		out = c.result(map[string]string{"version": opts.Version}, "Mypeless v"+opts.Version, nil)
	default:
		ctx, cancel := context.WithTimeout(ctx, c.timeout()+2*time.Second)
		defer cancel()
		path, err := opts.DatabasePath()
		if err != nil || path == "" {
			out = c.fail("database")
		} else {
			out = c.dispatch(ctx, path, args)
		}
	}
	if out.Warning != "" {
		fmt.Fprintln(stderr, out.Warning)
	}
	if out.Stderr {
		stdout = stderr
	}
	if _, err := io.WriteString(stdout, out.Body); err != nil {
		return 1
	}
	return out.Exit
}
