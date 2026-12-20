package agentcli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/pricing"
)

type LogKind string

const (
	LogKindSystem   LogKind = "system"
	LogKindCommand  LogKind = "command"
	LogKindTool     LogKind = "tool"
	LogKindThinking LogKind = "thinking"
	LogKindOutput   LogKind = "output"
	LogKindError    LogKind = "error"
	LogKindFallback LogKind = "fallback"
)

type LogEntry struct {
	streamStep int64     // One-based agy step, zero for complete entries.
	At         time.Time `json:"at,omitempty"`
	Kind       LogKind   `json:"kind"`
	Text       string    `json:"text"`
}

type ErrorKind string

const (
	ErrorNotInstalled      ErrorKind = "not_installed"
	ErrorFallbackExhausted ErrorKind = "fallback_exhausted"
	ErrorTimeout           ErrorKind = "timeout"
	ErrorAuthRateLimit     ErrorKind = "auth_rate_limit"
	ErrorBudgetExceeded    ErrorKind = "budget_exceeded"
	ErrorFailed            ErrorKind = "failed"
)

var (
	ErrQueueFull    = errors.New("agent queue full")
	ErrDuplicate    = errors.New("agent request already running or queued")
	ErrNotInstalled = errors.New("no available agent")
	ErrStartFailed  = errors.New("agent failed to start")
	ErrBusy         = errors.New("agent busy")
)

// QueuedRequest excludes prompts and credentials from published state.
type QueuedRequest struct{ Source, Title, Trigger string }

type runRequest struct {
	ctx     context.Context
	cfg     domain.AgentCLIConfig
	req     LaunchRequest
	trigger string
	onDone  func(RunState)
	stop    func() bool
	recheck func()
}

type RunState struct {
	QueuedRequest                                      *QueuedRequest
	ErrorKind                                          ErrorKind
	CanRevert                                          bool
	CommandLine, WorkDir                               string
	Logs                                               []LogEntry
	FallbackCopy                                       bool
	TriedAgents                                        []string
	FallbackNote                                       string
	Usage                                              *pricing.TokenUsage
	Cost                                               *pricing.CostEstimate
	Status, Trigger, Source, AgentProvider, AgentName  string
	Stage, LastLine, Summary                           string
	LogLines, ChangedFiles                             []string
	RulesChanged, WordsChanged                         int
	RulesAdded, RulesRemoved, WordsAdded, WordsRemoved int
	Diffs                                              []FileDiff
	StartedAt, FinishedAt                              time.Time
}

func (state RunState) clone() RunState {
	if state.QueuedRequest != nil {
		q := *state.QueuedRequest
		state.QueuedRequest = &q
	}
	if state.Usage != nil {
		usage := *state.Usage
		state.Usage = &usage
	}
	if state.Cost != nil {
		cost := *state.Cost
		state.Cost = &cost
	}
	state.LogLines = slices.Clone(state.LogLines)
	state.Logs = slices.Clone(state.Logs)
	state.TriedAgents = slices.Clone(state.TriedAgents)
	state.ChangedFiles = slices.Clone(state.ChangedFiles)
	state.Diffs = slices.Clone(state.Diffs)
	for index := range state.Diffs {
		state.Diffs[index].Lines = slices.Clone(state.Diffs[index].Lines)
	}
	return state
}

type Runner struct {
	lastRequest *runRequest
	Reload      func() error
	backup      *runBackup
	reverting   bool
	queued      *runRequest
	OnUsage     func(RunState)
	catalog     *pricing.Catalog
	HistoryPath string
	DiffHook    func(beforeFiles, afterFiles map[string][]byte) MaintenanceDiff
	manager     *Manager
	cmdFactory  func(context.Context, string, ...string) *exec.Cmd
	timeout     time.Duration
	mu          sync.Mutex
	state       RunState
	cancel      context.CancelFunc
	subs        map[chan RunState]struct{}
}

func (runner *Runner) PricingCatalog() *pricing.Catalog { return runner.catalog }

func NewRunner(manager *Manager) *Runner {
	if manager == nil {
		return NewManager().Runner()
	}
	runner := &Runner{manager: manager, catalog: pricing.NewCatalog("", nil), timeout: 5 * time.Minute,
		state: RunState{Status: "idle"}, subs: make(map[chan RunState]struct{}), DiffHook: diffFiles}
	if manager.home != "" {
		runner.HistoryPath = filepath.Join(manager.home, "Library", "Application Support", buildinfo.DataDirName, "agent-maintenance-history.json")
	}
	return runner
}

func (runner *Runner) State() RunState {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	return runner.state.clone()
}

func (runner *Runner) Subscribe(ctx context.Context) <-chan RunState {
	updates := make(chan RunState, 8)
	runner.mu.Lock()
	runner.subs[updates] = struct{}{}
	updates <- runner.state.clone()
	runner.mu.Unlock()
	context.AfterFunc(ctx, func() {
		runner.mu.Lock()
		defer runner.mu.Unlock()
		delete(runner.subs, updates)
		close(updates)
	})
	return updates
}

func (runner *Runner) publishLocked() {
	for updates := range runner.subs {
		select {
		case updates <- runner.state.clone():
		default:
			select {
			case <-updates:
			default:
			}
			updates <- runner.state.clone()
		}
	}
}

func (runner *Runner) skip(state RunState) bool {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if runner.cancel != nil || runner.reverting || runner.queued != nil {
		return false
	}
	runner.record(state)
	runner.state = state
	runner.publishLocked()
	return true
}

func (runner *Runner) Cancel() {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if runner.cancel != nil {
		runner.cancel()
	}
}

// Start reports whether a request was accepted, including queued work.
// Use Submit to distinguish duplicates, queue saturation and launch failures.
func (runner *Runner) Start(ctx context.Context, cfg domain.AgentCLIConfig, req LaunchRequest, trigger string, onDone func(RunState)) (started, fallbackCopy bool) {
	err := runner.Submit(ctx, cfg, req, trigger, onDone)
	return err == nil, errors.Is(err, ErrNotInstalled) || errors.Is(err, ErrStartFailed)
}

// Submit accepts one pending request. ErrDuplicate lets the UI focus the existing session.
func (runner *Runner) Submit(ctx context.Context, cfg domain.AgentCLIConfig, req LaunchRequest, trigger string, onDone func(RunState)) error {
	_, err := runner.submit(&runRequest{ctx: ctx, cfg: cfg, req: req, trigger: trigger, onDone: onDone})
	return err
}

func (runner *Runner) submit(task *runRequest) (queued bool, err error) {
	if task.req.Source == SourceSetup {
		return false, ErrNotInstalled
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if err := task.ctx.Err(); err != nil {
		return false, err
	}
	if runner.reverting {
		return false, ErrBusy
	}
	if runner.cancel == nil && runner.queued == nil {
		return false, runner.startLocked(task)
	}
	if runner.state.Source == task.req.Source || runner.queued != nil && runner.queued.req.Source == task.req.Source {
		runner.publishLocked()
		return false, ErrDuplicate
	}
	if runner.queued != nil {
		return false, ErrQueueFull
	}

	task.cfg.PriorityOrder = slices.Clone(task.cfg.PriorityOrder)
	if task.cfg.FallbackEnabled != nil {
		task.cfg.FallbackEnabled = new(*task.cfg.FallbackEnabled)
	}
	runner.queued = task
	runner.state.QueuedRequest = &QueuedRequest{Source: task.req.Source, Title: task.req.Title, Trigger: task.trigger}
	task.stop = context.AfterFunc(task.ctx, func() { runner.cancelQueued(task) })
	runner.publishLocked()
	return true, nil
}

func (runner *Runner) CancelQueued() bool { return runner.cancelQueued(nil) }

func (runner *Runner) cancelQueued(expected *runRequest) bool {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if runner.queued == nil || expected != nil && runner.queued != expected {
		return false
	}
	runner.queued.stop()
	runner.queued = nil
	runner.state.QueuedRequest = nil
	runner.publishLocked()
	return true
}

// Retry repeats only the failed request, keeping its prompt out of published UI state.
func (runner *Runner) Retry(ctx context.Context) error {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if runner.state.Status != "failed" || runner.lastRequest == nil || runner.cancel != nil || runner.queued != nil || runner.reverting {
		return ErrBusy
	}
	prev := runner.lastRequest
	return runner.startLocked(&runRequest{ctx: ctx, cfg: prev.cfg, req: prev.req, trigger: "manual", onDone: prev.onDone})
}

func (runner *Runner) startLocked(task *runRequest) error {
	runner.lastRequest = task
	ctx, cfg, req := task.ctx, task.cfg, task.req
	det := runner.manager.detectAgents(cfg)
	if len(det.Candidates) == 0 {
		runner.state = RunState{Status: "idle", Source: req.Source, Trigger: task.trigger, ErrorKind: ErrorNotInstalled, FallbackCopy: true}
		runner.publishLocked()
		return ErrNotInstalled
	}
	if !cfg.AutoFallback() {
		det.Candidates = det.Candidates[:1]
	}
	run := &runSession{cfg: cfg, req: req, remaining: det.Candidates, before: snapshot(req.WorkDir, true)}
	if det.FallbackUsed {
		run.chain = append(run.chain, cfg.Provider)
	}
	ctx, cancel := context.WithTimeout(ctx, runner.timeout)
	runner.state = RunState{Status: "running", Stage: "starting", Trigger: task.trigger, Source: req.Source, StartedAt: time.Now(), WorkDir: req.WorkDir}
	if req.Source == SourceMaintenance && req.WorkDir != "" {
		if err := runner.prepareBackup(req.WorkDir, &run.before); err != nil {
			cancel()
			runner.state.Status, runner.state.Stage, runner.state.ErrorKind = "failed", "failed", ErrorFailed
			runner.state.FinishedAt = time.Now()
			runner.publishLocked()
			return err
		}
	}
	cmd, output := runner.startNextLocked(ctx, run)
	if cmd == nil {
		runner.state.Status, runner.state.Stage = "failed", "failed"
		runner.state.FinishedAt = time.Now()
		runner.state.ErrorKind = runner.state.failureKind(ctx.Err())
		runner.state.FallbackCopy = ctx.Err() == nil
		runner.publishLocked()
		defer cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrStartFailed
	}
	runner.cancel = cancel
	go runner.wait(ctx, cmd, output, run, task.onDone)
	return nil
}

type runSession struct {
	cfg       domain.AgentCLIConfig
	req       LaunchRequest
	remaining []DetectedAgent
	chain     []string
	before    workSnapshot
}

func shouldUsePTY(provider string, argv []string) bool {
	if runtime.GOOS != "darwin" || provider == "codex" || provider == "claude" || provider == "agy" {
		return false
	}
	for _, arg := range argv {
		key, _, _ := strings.Cut(arg, "=")
		if key == "--json" || key == "--output-format" {
			return false
		}
	}
	info, err := os.Stat("/usr/bin/script")
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0
}

func commandTitle(argv []string, prompt string) string {
	parts := []string{"$", filepath.Base(argv[0])}
	for _, arg := range argv[1:] {
		if prompt != "" && strings.Contains(arg, prompt) {
			parts = append(parts, "<prompt>")
			continue
		}
		switch arg {
		case "exec", "run", "--json", "--skip-git-repo-check", "--sandbox", "workspace-write", "--output-format", "stream-json", "--verbose", "--dangerously-skip-permissions", "--mode", "auto", "-p", "--permission-mode", "acceptEdits":
			parts = append(parts, arg)
		default:
			if parts[len(parts)-1] != "…" {
				parts = append(parts, "…")
			}
		}
	}
	title := []rune(strings.Join(parts, " "))
	if len(title) > 90 {
		return string(title[:89]) + "…"
	}
	return string(title)
}

func (runner *Runner) startNextLocked(ctx context.Context, run *runSession) (*exec.Cmd, *commandOutput) {
	for len(run.remaining) > 0 && ctx.Err() == nil {
		agent := run.remaining[0]
		run.remaining = run.remaining[1:]
		argv, ok := buildHeadlessCommandForAgent(run.cfg, agent, run.req.Prompt)
		if !ok {
			continue
		}
		run.chain = append(run.chain, agent.Provider)
		runner.state.TriedAgents = append(runner.state.TriedAgents, agent.Provider)
		runner.state.AgentProvider, runner.state.AgentName = agent.Provider, agent.Name
		runner.state.CommandLine = commandTitle(argv, run.req.Prompt)
		starting := "Starting " + agent.Name
		if run.req.WorkDir != "" {
			starting += " · " + run.req.WorkDir
		}
		runner.state.appendLog(LogKindSystem, starting)
		if len(run.chain) > 1 {
			runner.state.FallbackNote = strings.Join(run.chain, " → ")
			runner.state.appendLog(LogKindFallback, runner.state.FallbackNote)
		}
		runner.state.appendLog(LogKindCommand, strings.TrimPrefix(runner.state.CommandLine, "$ "))
		output := &commandOutput{runner: runner, usage: newUsageTracker(agent.Provider, extraArgsFor(run.cfg, agent)), source: run.cfg.PricingSourceURL}
		cmd := runner.command(ctx, agent.Provider, argv, output)
		cmd.Dir = run.req.WorkDir
		cmd.WaitDelay = time.Second
		configureProcessGroup(cmd)
		if err := output.start(cmd); err != nil {
			runner.state.appendLog(LogKindError, agent.Provider+": start failed")
			continue
		}
		runner.state.Stage, runner.state.LastLine = "starting", ""
		runner.publishLocked()
		return cmd, output
	}
	return nil, nil
}

func (runner *Runner) wait(ctx context.Context, cmd *exec.Cmd, output *commandOutput, run *runSession, onDone func(RunState)) {
	err := cmd.Wait()
	if ctx.Err() != nil {
		killProcessGroup(cmd)
	}
	output.finish()
	runner.mu.Lock()
	if output.pending != nil {
		output.pending.Stop()
		output.pending = nil
	}
	runner.mu.Unlock()
	hook := runner.DiffHook
	if hook == nil {
		hook = diffFiles
	}
	failed := err != nil && ctx.Err() == nil
	after := snapshot(cmd.Dir, failed)
	diff := hook(run.before.markdown, after.markdown)
	unchanged := failed && !run.before.incomplete && !after.incomplete && len(diff.ChangedFiles) == 0 &&
		maps.Equal(run.before.other, after.other) && maps.EqualFunc(run.before.markdown, after.markdown, bytes.Equal)
	if unchanged && len(run.remaining) > 0 {
		runner.mu.Lock()
		runner.state.appendLog(LogKindError, runner.state.AgentProvider+": failed without changes")
		next, writer := runner.startNextLocked(ctx, run)
		runner.mu.Unlock()
		if next != nil {
			runner.wait(ctx, next, writer, run, onDone)
			return
		}
	}
	final := runner.State()
	final.FinishedAt = time.Now()
	final.Diffs = diff.Diffs
	final.RulesAdded, final.RulesRemoved = diff.RulesAdded, diff.RulesRemoved
	final.WordsAdded, final.WordsRemoved = diff.WordsAdded, diff.WordsRemoved
	final.ChangedFiles, final.RulesChanged, final.WordsChanged = diff.ChangedFiles, diff.RulesChanged, diff.WordsChanged
	final.Summary = strings.Join(diff.ChangedFiles, ", ")
	if final.Summary == "" {
		final.Summary = final.LastLine
	}
	switch {
	case ctx.Err() != nil:
		final.Status, final.Stage = "cancelled", "cancelled"
	case err != nil:
		final.Status, final.Stage = "failed", "failed"
		final.FallbackCopy = unchanged
	default:
		final.Status, final.Stage = "succeeded", "done"
	}
	if final.Status != "succeeded" {
		final.ErrorKind = final.failureKind(ctx.Err())
	}
	if run.req.Source == SourceMaintenance && cmd.Dir != "" {
		// Include inferred vocabulary feedback in the undo transaction.
		if runner.Reload != nil {
			if err := runner.Reload(); err != nil {
				final.Status, final.Stage, final.ErrorKind = "failed", "failed", ErrorFailed
			}
		}
		final.CanRevert = runner.finishBackup(after)
	}
	final.Usage, final.Cost = output.usage.estimate(ctx, runner.catalog, output.source)
	if runner.OnUsage != nil && (final.Usage != nil || final.Cost != nil) {
		runner.OnUsage(final.clone())
	}
	runner.record(final)
	runner.mu.Lock()
	runner.cancel()
	runner.cancel = nil
	queued := runner.queued
	final.QueuedRequest = runner.state.QueuedRequest
	runner.state = final
	runner.publishLocked()
	runner.mu.Unlock()
	if onDone != nil {
		onDone(final.clone())
	}
	if queued != nil {
		runner.advanceQueue(queued)
	}
}

// Finish reload callbacks before the next process snapshots the workspace.
func (runner *Runner) advanceQueue(task *runRequest) {
	runner.mu.Lock()
	if runner.queued != task {
		runner.mu.Unlock()
		return
	}
	task.stop()
	runner.queued = nil
	runner.state.QueuedRequest = nil
	if task.ctx.Err() != nil || task.recheck != nil {
		runner.publishLocked()
		runner.mu.Unlock()
		if task.recheck != nil && task.ctx.Err() == nil {
			task.recheck()
		}
		return
	}
	err := runner.startLocked(task)
	state := runner.state.clone()
	runner.mu.Unlock()
	if err != nil && task.onDone != nil {
		task.onDone(state)
	}
}

var ansi = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-_])`)

type commandOutput struct {
	stdout, stderr lineWriter
	reader, writer *os.File
	drained        chan struct{}
	usage          *usageTracker
	source         string
	runner         *Runner
	lastPublish    time.Time
	pending        *time.Timer
}

func (runner *Runner) command(ctx context.Context, provider string, argv []string, output *commandOutput) *exec.Cmd {
	output.stdout.output, output.stderr.output = output, output
	output.stderr.isStderr = true
	if runner.cmdFactory != nil {
		return runner.cmdFactory(ctx, argv[0], argv[1:]...)
	}
	if shouldUsePTY(provider, argv) {
		reader, writer, err := os.Pipe()
		if err == nil {
			output.reader, output.writer = reader, writer
			args := []string{"-q", "/dev/null", "/bin/sh", "-c", `exec "$@" 2>&3 3>&-`, "agent"}
			cmd := exec.CommandContext(ctx, "/usr/bin/script", append(args, argv...)...)
			cmd.ExtraFiles = []*os.File{writer}
			return cmd
		}
	}
	return exec.CommandContext(ctx, argv[0], argv[1:]...)
}

func (output *commandOutput) start(cmd *exec.Cmd) error {
	cmd.Stdout, cmd.Stderr = &output.stdout, &output.stderr
	if output.writer == nil {
		return cmd.Start()
	}
	cmd.Stderr = output.writer
	err := cmd.Start()
	output.writer.Close()
	if err != nil {
		output.reader.Close()
		return err
	}
	output.drained = make(chan struct{})
	go func() { defer close(output.drained); io.Copy(&output.stderr, output.reader) }()
	return nil
}

func (output *commandOutput) finish() {
	if output.reader != nil {
		select {
		case <-output.drained:
		case <-time.After(time.Second):
			output.reader.Close()
			<-output.drained
		}
		output.reader.Close()
	}
	output.stdout.flush()
	output.stderr.flush()
}

type lineWriter struct {
	output   *commandOutput
	isStderr bool
	line     strings.Builder
}

func (output *lineWriter) Write(data []byte) (int, error) {
	for _, char := range data {
		if char == '\n' || char == '\r' {
			output.flush()
		} else if output.line.Len() < 4<<20 {
			output.line.WriteByte(char)
		}
	}
	return len(data), nil
}

func cleanConsoleText(line string) string {
	if strings.ContainsRune(line, '\x1b') {
		line = ansi.ReplaceAllString(line, "")
	}
	if !strings.ContainsFunc(line, unicode.IsControl) {
		return line
	}
	var clean []rune
	for _, char := range line {
		if char == '\b' && len(clean) > 0 {
			clean = clean[:len(clean)-1]
		} else if char == '\n' || char == '\t' || !unicode.IsControl(char) {
			clean = append(clean, char)
		}
	}
	return string(clean)
}

func (state *RunState) appendLog(kind LogKind, line string) {
	value := strings.TrimSpace(cleanConsoleText(line))
	if value == "" {
		return
	}
	count := 0
	for index := range value {
		if count == 500 {
			value = value[:index]
			break
		}
		count++
	}
	state.pushLog(LogEntry{At: time.Now(), Kind: kind, Text: strings.Clone(value)})
}

func (state *RunState) appendDelta(entry LogEntry) {
	value := cleanConsoleText(entry.Text)
	if value == "" {
		return
	}
	if i := len(state.Logs) - 1; i >= 0 {
		prev := state.Logs[i]
		if prev.Kind == entry.Kind && prev.streamStep == entry.streamStep {
			value = prev.Text + value
			state.Logs = state.Logs[:i]
			state.LogLines = state.LogLines[:i]
			entry.At = prev.At
		}
	}
	if entry.At.IsZero() {
		entry.At = time.Now()
	}
	// Bound each row like regular logs, retaining overflow in following rows.
	start, count := 0, 0
	for i := range value {
		if count == 500 {
			entry.Text = strings.Clone(value[start:i])
			state.pushLog(entry)
			start, count = i, 0
		}
		count++
	}
	entry.Text = strings.Clone(value[start:])
	state.pushLog(entry)
}

func (state *RunState) pushLog(entry LogEntry) {
	value := entry.Text
	state.Logs = append(state.Logs, entry)
	state.LogLines = append(state.LogLines, value)
	if len(state.Logs) > 300 {
		state.Logs = state.Logs[1:]
		state.LogLines = state.LogLines[1:]
	}
}

func (writer *lineWriter) flush() {
	line := cleanConsoleText(writer.line.String())
	writer.line.Reset()
	if strings.TrimSpace(line) == "" {
		return
	}
	output := writer.output
	entries := []LogEntry{{Kind: LogKindError, Text: line}}
	if !writer.isStderr {
		entries = output.usage.consume(line)
	}
	if len(entries) == 0 {
		return
	}
	runner := output.runner
	runner.mu.Lock()
	defer runner.mu.Unlock()
	state := &runner.state
	for _, entry := range entries {
		if entry.streamStep != 0 {
			state.appendDelta(entry)
		} else {
			state.appendLog(entry.Kind, entry.Text)
		}
	}
	if len(state.LogLines) == 0 {
		return
	}
	state.Stage, state.LastLine = "running", state.LogLines[len(state.LogLines)-1]
	if output.pending != nil {
		return
	}
	delay := 50*time.Millisecond - time.Since(output.lastPublish)
	if delay <= 0 {
		runner.publishLocked()
		output.lastPublish = time.Now()
		return
	}
	output.pending = time.AfterFunc(delay, func() {
		runner.mu.Lock()
		defer runner.mu.Unlock()
		if output.pending == nil {
			return
		}
		output.pending = nil
		runner.publishLocked()
		output.lastPublish = time.Now()
	})
}

var accessFailure = regexp.MustCompile(`(?i)\b(401|403|429)\b|unauthorized|forbidden|authentication|invalid[ _]api[ _]key|not logged in|please log in|rate[ _-]?limit|too many requests|quota|限流|未登录|认证失败|额度不足`)

func (state RunState) failureKind(err error) ErrorKind {
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrorTimeout
	}
	if errors.Is(err, context.Canceled) {
		return ""
	}
	for _, entry := range state.Logs {
		if (entry.Kind == LogKindError || entry.Kind == LogKindOutput) && accessFailure.MatchString(entry.Text) {
			return ErrorAuthRateLimit
		}
	}
	if len(state.TriedAgents) > 1 {
		return ErrorFallbackExhausted
	}
	return ErrorFailed
}

var consoleNoise = regexp.MustCompile(`(?i)^(?:[$>{\[]|bash:|sh |zsh |codex |claude |git |cat |ls |rg )|(?:^|\s)-{1,2}[a-z]|[/\\]`)

func (runner *Runner) FloatingLines() []string { return runner.State().FloatingLines() }

func (state RunState) FloatingLines() []string {
	var lines []string
	for i := len(state.Logs) - 1; i >= 0 && len(lines) < 4; i-- {
		entry := state.Logs[i]
		switch entry.Kind {
		case LogKindTool, LogKindOutput, LogKindThinking, LogKindFallback:
		default:
			continue
		}
		for _, raw := range slices.Backward(strings.Split(entry.Text, "\n")) {
			line := strings.TrimSpace(cleanConsoleText(raw))
			if entry.Kind == LogKindTool {
				if action, path, ok := strings.Cut(line, " "); ok && strings.Contains(path, "/") && !strings.ContainsAny(path, " \t") && strings.HasSuffix(path, ".md") {
					line = action + " " + filepath.Base(path)
				}
			}
			if line == "" || consoleNoise.MatchString(line) || slices.Contains(lines, line) {
				continue
			}
			lines = append(lines, line)
			if len(lines) == 4 {
				break
			}
		}
	}
	slices.Reverse(lines)
	return lines
}
