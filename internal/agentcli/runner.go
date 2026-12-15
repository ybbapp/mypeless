package agentcli

import (
	"bytes"
	"context"
	"maps"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/pricing"
)

type RunState struct {
	FallbackCopy                                       bool
	TriedAgents                                        []string
	FallbackNote                                       string
	Usage                                              *pricing.TokenUsage
	Cost                                               *pricing.CostEstimate
	Status, Trigger, AgentProvider, AgentName          string
	Stage, LastLine, Summary                           string
	LogLines, ChangedFiles                             []string
	RulesChanged, WordsChanged                         int
	RulesAdded, RulesRemoved, WordsAdded, WordsRemoved int
	Diffs                                              []FileDiff
	StartedAt, FinishedAt                              time.Time
}

func (state RunState) clone() RunState {
	if state.Usage != nil {
		usage := *state.Usage
		state.Usage = &usage
	}
	if state.Cost != nil {
		cost := *state.Cost
		state.Cost = &cost
	}
	state.LogLines = slices.Clone(state.LogLines)
	state.TriedAgents = slices.Clone(state.TriedAgents)
	state.ChangedFiles = slices.Clone(state.ChangedFiles)
	state.Diffs = slices.Clone(state.Diffs)
	for index := range state.Diffs {
		state.Diffs[index].Lines = slices.Clone(state.Diffs[index].Lines)
	}
	return state
}

type Runner struct {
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
	runner := &Runner{manager: manager, catalog: pricing.NewCatalog("", nil), cmdFactory: exec.CommandContext, timeout: 5 * time.Minute,
		state: RunState{Status: "idle"}, subs: make(map[chan RunState]struct{}), DiffHook: diffFiles}
	if manager.home != "" {
		runner.HistoryPath = filepath.Join(manager.home, "Library", "Application Support", "Mypeless", "agent-maintenance-history.json")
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
	if runner.cancel != nil {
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

func (runner *Runner) Start(ctx context.Context, cfg domain.AgentCLIConfig, req LaunchRequest, trigger string, onDone func(RunState)) (started, fallbackCopy bool) {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if runner.cancel != nil || ctx.Err() != nil {
		return false, false
	}
	det := runner.manager.detectAgents(cfg)
	if len(det.Candidates) == 0 {
		return false, true
	}
	if !cfg.AutoFallback() {
		det.Candidates = det.Candidates[:1]
	}
	run := &runSession{cfg: cfg, req: req, remaining: det.Candidates, before: snapshot(req.WorkDir, true)}
	if det.FallbackUsed {
		run.chain = append(run.chain, cfg.Provider)
	}
	ctx, cancel := context.WithTimeout(ctx, runner.timeout)
	runner.state = RunState{Status: "running", Stage: "starting", Trigger: trigger, StartedAt: time.Now()}
	cmd, output := runner.startNextLocked(ctx, run)
	if cmd == nil {
		runner.state.Status, runner.state.Stage = "failed", "failed"
		runner.state.FinishedAt = time.Now()
		runner.publishLocked()
		fallback := ctx.Err() == nil
		cancel()
		return false, fallback
	}
	runner.cancel = cancel
	go runner.wait(ctx, cmd, output, run, onDone)
	return true, false
}

type runSession struct {
	cfg       domain.AgentCLIConfig
	req       LaunchRequest
	remaining []DetectedAgent
	chain     []string
	before    workSnapshot
}

func (runner *Runner) startNextLocked(ctx context.Context, run *runSession) (*exec.Cmd, *lineWriter) {
	for len(run.remaining) > 0 && ctx.Err() == nil {
		agent := run.remaining[0]
		run.remaining = run.remaining[1:]
		argv, ok := buildHeadlessCommandForAgent(run.cfg, agent, run.req.Prompt)
		if !ok {
			continue
		}
		run.chain = append(run.chain, agent.Provider)
		runner.state.TriedAgents = append(runner.state.TriedAgents, agent.Provider)
		if len(run.chain) > 1 {
			runner.state.FallbackNote = strings.Join(run.chain, " → ")
		}
		cmd := runner.cmdFactory(ctx, argv[0], argv[1:]...)
		cmd.Dir = run.req.WorkDir
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.WaitDelay = time.Second
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
		output := &lineWriter{runner: runner, usage: newUsageTracker(agent.Provider, extraArgsFor(run.cfg, agent)), source: run.cfg.PricingSourceURL}
		cmd.Stdout, cmd.Stderr = output, output
		if err := cmd.Start(); err != nil {
			runner.state.LogLines = append(runner.state.LogLines, agent.Provider+": start failed")
			continue
		}
		runner.state.AgentProvider, runner.state.AgentName = agent.Provider, agent.Name
		runner.state.Stage, runner.state.LastLine = "starting", ""
		runner.publishLocked()
		return cmd, output
	}
	return nil, nil
}

func (runner *Runner) wait(ctx context.Context, cmd *exec.Cmd, output *lineWriter, run *runSession, onDone func(RunState)) {
	err := cmd.Wait()
	if ctx.Err() != nil {
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	output.flush()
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
		runner.state.LogLines = append(runner.state.LogLines, runner.state.AgentProvider+": failed without changes")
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
	final.Usage, final.Cost = output.usage.estimate(ctx, runner.catalog, output.source)
	if runner.OnUsage != nil && (final.Usage != nil || final.Cost != nil) {
		runner.OnUsage(final.clone())
	}
	runner.record(final)
	runner.mu.Lock()
	runner.cancel()
	runner.cancel = nil
	runner.state = final
	runner.publishLocked()
	runner.mu.Unlock()
	if onDone != nil {
		onDone(final.clone())
	}
}

var ansi = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-_])`)

type lineWriter struct {
	usage       *usageTracker
	source      string
	runner      *Runner
	line        strings.Builder
	lastPublish time.Time
	pending     *time.Timer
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

func (output *lineWriter) flush() {
	line := ansi.ReplaceAllString(output.line.String(), "")
	output.line.Reset()
	if output.usage != nil {
		line = output.usage.consume(line)
	}
	text := make([]rune, 0, 160)
	for _, char := range strings.TrimSpace(line) {
		if !unicode.IsControl(char) {
			text = append(text, char)
		}
		if len(text) == 160 {
			break
		}
	}
	if len(text) == 0 {
		return
	}
	runner := output.runner
	runner.mu.Lock()
	defer runner.mu.Unlock()
	state := &runner.state
	state.Stage, state.LastLine = "running", string(text)
	state.LogLines = append(state.LogLines, state.LastLine)
	if len(state.LogLines) > 40 {
		state.LogLines = state.LogLines[1:]
	}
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
