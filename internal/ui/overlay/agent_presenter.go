package overlay

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/agentcli"
)

// AgentDisplayMode represents where the Agent session UI is currently presented.
type AgentDisplayMode string

const (
	ModeDocked   AgentDisplayMode = "docked"
	ModeFloating AgentDisplayMode = "floating"
	ModeHidden   AgentDisplayMode = "hidden"
)

// AgentDetailMode selects which expanded detail pane is shown.
type AgentDetailMode string

const (
	DetailLogs AgentDetailMode = "logs"
	DetailDiff AgentDetailMode = "diff"
)

const (
	autoHideNoChangeDuration  = 6 * time.Second
	autoHideChangesDuration   = 12 * time.Second
	autoHideFailedDuration    = 15 * time.Second
	autoHideHoverResetDelay   = 4 * time.Second
	maxCompactStreamLines     = 4
	maxCompletedChangePreview = 2
)

// AgentQueueItem describes a single queued task waiting behind the active run.
type AgentQueueItem struct {
	Source string
	Label  string
}

// AgentTaskState holds the presentation-ready state of an Agent session.
type AgentTaskState struct {
	Status          string
	Trigger         string
	Source          string
	TaskTitle       string
	AgentName       string
	StageSummary    string
	CompactLines    []string
	Logs            []agentcli.LogEntry
	Summary         string
	ChangePreviews  []string
	Diffs           []agentcli.FileDiff
	HasChanges      bool
	ErrorMessage    string
	ErrorKind       string
	CanRetry        bool
	CanOpenSettings bool
	CanRevert       bool
	TokenSummary    string
	StartedAt       time.Time
	FinishedAt      time.Time
}

func (t AgentTaskState) clone() AgentTaskState {
	t.CompactLines = slices.Clone(t.CompactLines)
	t.Logs = slices.Clone(t.Logs)
	t.ChangePreviews = slices.Clone(t.ChangePreviews)
	t.Diffs = slices.Clone(t.Diffs)
	for i := range t.Diffs {
		t.Diffs[i].Lines = slices.Clone(t.Diffs[i].Lines)
	}
	return t
}

// AgentPresenterState is an immutable snapshot of the Agent presenter state.
type AgentPresenterState struct {
	Revision          uint64
	Mode              AgentDisplayMode
	Task              AgentTaskState
	Queued            *AgentQueueItem
	Expanded          bool
	DetailMode        AgentDetailMode
	Hovered           bool
	ScheduleTriggered bool
	AutoHideActive    bool
	AutoHideDuration  time.Duration
	Unread            bool
}

func (s AgentPresenterState) clone() AgentPresenterState {
	s.Task = s.Task.clone()
	if s.Queued != nil {
		q := *s.Queued
		s.Queued = &q
	}
	return s
}

// AgentPresenterCallbacks wires user actions from the presenter to the host app.
type AgentPresenterCallbacks struct {
	OnDock         func()
	OnFloat        func()
	OnHide         func()
	OnStop         func()
	OnRetry        func()
	OnRevert       func()
	OnCancelQueued func()
	OnOpenSettings func()
}

type timerHandle interface {
	Stop() bool
}

// AgentPresenter coordinates display mode transitions (docked / floating / hidden),
// task presentation state, hover-aware auto-hide timers, and action callbacks.
type AgentPresenter struct {
	mu        sync.Mutex
	state     AgentPresenterState
	callbacks AgentPresenterCallbacks
	subs      map[int]chan AgentPresenterState
	nextSub   int

	autoHideTimer timerHandle
	autoHideGen   uint64
	autoHideArmed bool
	afterFunc     func(time.Duration, func()) timerHandle
}

// NewAgentPresenter creates a presenter defaulting to ModeHidden.
func NewAgentPresenter() *AgentPresenter {
	return &AgentPresenter{
		state: AgentPresenterState{
			Mode:       ModeHidden,
			DetailMode: DetailLogs,
			Task:       AgentTaskState{Status: "idle"},
		},
		subs: make(map[int]chan AgentPresenterState),
		afterFunc: func(d time.Duration, fn func()) timerHandle {
			return time.AfterFunc(d, fn)
		},
	}
}

// SetCallbacks updates the presenter's action callbacks.
func (p *AgentPresenter) SetCallbacks(cb AgentPresenterCallbacks) {
	p.mu.Lock()
	p.callbacks = cb
	p.mu.Unlock()
}

// State returns a snapshot of the current presenter state.
func (p *AgentPresenter) State() AgentPresenterState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state.clone()
}

// Mode returns the current display mode.
func (p *AgentPresenter) Mode() AgentDisplayMode {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state.Mode
}

// Subscribe emits the current state immediately and all subsequent updates until ctx is done.
func (p *AgentPresenter) Subscribe(ctx context.Context) <-chan AgentPresenterState {
	if ctx == nil {
		ctx = context.Background()
	}
	ch := make(chan AgentPresenterState, 8)

	p.mu.Lock()
	id := p.nextSub
	p.nextSub++
	p.subs[id] = ch
	ch <- p.state.clone()
	p.mu.Unlock()

	context.AfterFunc(ctx, func() {
		p.mu.Lock()
		if sub, ok := p.subs[id]; ok {
			delete(p.subs, id)
			close(sub)
		}
		p.mu.Unlock()
	})
	return ch
}

// Float switches to the floating overlay mode manually and cancels any auto-hide timer.
func (p *AgentPresenter) Float() {
	p.mu.Lock()
	p.state.Mode = ModeFloating
	p.state.ScheduleTriggered = false
	p.state.Unread = false
	p.cancelAutoHideLocked()
	cb := p.callbacks.OnFloat
	p.publishLocked()
	p.mu.Unlock()

	if cb != nil {
		cb()
	}
}

// Dock moves the session back into the main application window and cancels any auto-hide timer.
func (p *AgentPresenter) Dock() {
	p.mu.Lock()
	p.state.Mode = ModeDocked
	p.state.ScheduleTriggered = false
	p.state.Unread = false
	p.cancelAutoHideLocked()
	cb := p.callbacks.OnDock
	p.publishLocked()
	p.mu.Unlock()

	if cb != nil {
		cb()
	}
}

// Hide moves the session to background hidden mode and cancels any auto-hide timer.
func (p *AgentPresenter) Hide() {
	p.mu.Lock()
	p.state.Mode = ModeHidden
	p.state.ScheduleTriggered = false
	p.cancelAutoHideLocked()
	cb := p.callbacks.OnHide
	p.publishLocked()
	p.mu.Unlock()

	if cb != nil {
		cb()
	}
}

// ShowForSchedule presents the floating overlay for a scheduled run, enabling auto-hide on completion.
func (p *AgentPresenter) ShowForSchedule() {
	p.mu.Lock()
	p.state.Mode = ModeFloating
	p.state.ScheduleTriggered = true
	p.state.Unread = false
	p.state.Expanded = false
	p.cancelAutoHideLocked()
	p.maybeArmAutoHideLocked()
	cb := p.callbacks.OnFloat
	p.publishLocked()
	p.mu.Unlock()

	if cb != nil {
		cb()
	}
}

// SetHovered pauses auto-hide while hovered and resets a 4s countdown when leaving.
func (p *AgentPresenter) SetHovered(hovered bool) {
	p.mu.Lock()
	if p.state.Hovered == hovered {
		p.mu.Unlock()
		return
	}
	p.state.Hovered = hovered
	if hovered {
		if p.autoHideTimer != nil {
			p.autoHideTimer.Stop()
			p.autoHideTimer = nil
		}
		p.state.AutoHideActive = false
	} else if p.autoHideArmed && p.canAutoHideLocked() {
		p.armAutoHideTimerLocked(autoHideHoverResetDelay)
	}
	p.publishLocked()
	p.mu.Unlock()
}

// SetExpanded expands or collapses the detail panel; expanding cancels auto-hide.
func (p *AgentPresenter) SetExpanded(expanded bool) {
	p.mu.Lock()
	p.state.Expanded = expanded
	if expanded {
		p.state.ScheduleTriggered = false
		p.cancelAutoHideLocked()
	}
	p.publishLocked()
	p.mu.Unlock()
}

// ToggleExpanded toggles the expanded detail panel.
func (p *AgentPresenter) ToggleExpanded() {
	p.mu.Lock()
	next := !p.state.Expanded
	p.state.Expanded = next
	if next {
		p.state.ScheduleTriggered = false
		p.cancelAutoHideLocked()
	}
	p.publishLocked()
	p.mu.Unlock()
}

// ShowDiff expands the detail panel focused on file diffs and cancels auto-hide.
func (p *AgentPresenter) ShowDiff() {
	p.mu.Lock()
	p.state.Expanded = true
	p.state.DetailMode = DetailDiff
	p.state.ScheduleTriggered = false
	p.cancelAutoHideLocked()
	p.publishLocked()
	p.mu.Unlock()
}

// ShowLogs expands the detail panel focused on structured logs and cancels auto-hide.
func (p *AgentPresenter) ShowLogs() {
	p.mu.Lock()
	p.state.Expanded = true
	p.state.DetailMode = DetailLogs
	p.state.ScheduleTriggered = false
	p.cancelAutoHideLocked()
	p.publishLocked()
	p.mu.Unlock()
}

// SetQueued updates or clears the queued task micro-bar.
func (p *AgentPresenter) SetQueued(item *AgentQueueItem) {
	p.mu.Lock()
	if item == nil {
		p.state.Queued = nil
	} else {
		cp := *item
		p.state.Queued = &cp
	}
	p.publishLocked()
	p.mu.Unlock()
}

// ClearUnread clears the unread indicator (e.g. when the user opens the AI assistant page).
func (p *AgentPresenter) ClearUnread() {
	p.mu.Lock()
	if !p.state.Unread {
		p.mu.Unlock()
		return
	}
	p.state.Unread = false
	p.publishLocked()
	p.mu.Unlock()
}

// SetTask updates the task presentation state and arms auto-hide if applicable.
func (p *AgentPresenter) SetTask(task AgentTaskState) {
	p.mu.Lock()
	prevStatus := p.state.Task.Status
	p.state.Task = task.clone()

	if task.Status == "running" {
		p.cancelAutoHideLocked()
		if prevStatus != "running" {
			p.state.DetailMode = DetailLogs
		}
	} else if isTerminalTaskStatus(task.Status) {
		if task.Status == "succeeded" && len(task.Diffs) > 0 && prevStatus == "running" {
			p.state.DetailMode = DetailDiff
		}
		p.maybeArmAutoHideLocked()
	}

	p.publishLocked()
	p.mu.Unlock()
}

// UpdateFromRunState converts an agentcli.RunState into presentation state.
func (p *AgentPresenter) UpdateFromRunState(rs agentcli.RunState) {
	p.SetTask(taskStateFromRunState(rs))
}

// Stop invokes the OnStop callback.
func (p *AgentPresenter) Stop() {
	p.mu.Lock()
	cb := p.callbacks.OnStop
	p.mu.Unlock()
	if cb != nil {
		cb()
	}
}

// Retry invokes the OnRetry callback.
func (p *AgentPresenter) Retry() {
	p.mu.Lock()
	cb := p.callbacks.OnRetry
	p.mu.Unlock()
	if cb != nil {
		cb()
	}
}

// Revert invokes the OnRevert callback.
func (p *AgentPresenter) Revert() {
	p.mu.Lock()
	cb := p.callbacks.OnRevert
	p.mu.Unlock()
	if cb != nil {
		cb()
	}
}

// CancelQueued invokes the OnCancelQueued callback.
func (p *AgentPresenter) CancelQueued() {
	p.mu.Lock()
	cb := p.callbacks.OnCancelQueued
	p.mu.Unlock()
	if cb != nil {
		cb()
	}
}

// OpenSettings invokes the OnOpenSettings callback.
func (p *AgentPresenter) OpenSettings() {
	p.mu.Lock()
	cb := p.callbacks.OnOpenSettings
	p.mu.Unlock()
	if cb != nil {
		cb()
	}
}

func (p *AgentPresenter) canAutoHideLocked() bool {
	return p.state.Mode == ModeFloating &&
		p.state.ScheduleTriggered &&
		!p.state.Expanded &&
		isTerminalTaskStatus(p.state.Task.Status)
}

func (p *AgentPresenter) maybeArmAutoHideLocked() {
	if !p.canAutoHideLocked() {
		return
	}
	delay := autoHideNoChangeDuration
	switch {
	case p.state.Task.Status == "failed":
		delay = autoHideFailedDuration
	case p.state.Task.HasChanges:
		delay = autoHideChangesDuration
	}
	p.autoHideArmed = true
	if p.state.Hovered {
		p.state.AutoHideActive = false
		p.state.AutoHideDuration = delay
		return
	}
	p.armAutoHideTimerLocked(delay)
}

func (p *AgentPresenter) armAutoHideTimerLocked(delay time.Duration) {
	if p.autoHideTimer != nil {
		p.autoHideTimer.Stop()
		p.autoHideTimer = nil
	}
	p.autoHideGen++
	gen := p.autoHideGen
	p.autoHideArmed = true
	p.state.AutoHideActive = true
	p.state.AutoHideDuration = delay
	p.autoHideTimer = p.afterFunc(delay, func() {
		p.onAutoHideTimeout(gen)
	})
}

func (p *AgentPresenter) cancelAutoHideLocked() {
	p.autoHideGen++
	p.autoHideArmed = false
	p.state.AutoHideActive = false
	p.state.AutoHideDuration = 0
	if p.autoHideTimer != nil {
		p.autoHideTimer.Stop()
		p.autoHideTimer = nil
	}
}

func (p *AgentPresenter) onAutoHideTimeout(gen uint64) {
	p.mu.Lock()
	if gen != p.autoHideGen || !p.canAutoHideLocked() || p.state.Hovered {
		p.mu.Unlock()
		return
	}
	p.autoHideArmed = false
	p.autoHideTimer = nil
	p.state.AutoHideActive = false
	p.state.AutoHideDuration = 0
	p.state.ScheduleTriggered = false
	p.state.Mode = ModeHidden
	if p.state.Task.HasChanges || p.state.Task.Status == "failed" {
		p.state.Unread = true
	}
	cb := p.callbacks.OnHide
	p.publishLocked()
	p.mu.Unlock()

	if cb != nil {
		cb()
	}
}

func (p *AgentPresenter) publishLocked() {
	p.state.Revision++
	snap := p.state.clone()
	for _, ch := range p.subs {
		select {
		case ch <- snap:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- snap:
			default:
			}
		}
	}
}

func isTerminalTaskStatus(status string) bool {
	switch status {
	case "succeeded", "failed", "cancelled":
		return true
	default:
		return false
	}
}

func taskStateFromRunState(rs agentcli.RunState) AgentTaskState {
	hasChanges := rs.RulesChanged > 0 || rs.WordsChanged > 0 || len(rs.ChangedFiles) > 0 || len(rs.Diffs) > 0
	agentName := strings.TrimSpace(rs.AgentName)
	if agentName == "" {
		agentName = strings.TrimSpace(rs.AgentProvider)
	}

	task := AgentTaskState{
		Status:       rs.Status,
		Trigger:      rs.Trigger,
		Source:       rs.Source,
		AgentName:    agentName,
		StageSummary: strings.TrimSpace(rs.Stage),
		CompactLines: filterCompactStreamLines(rs.Logs, rs.LogLines, maxCompactStreamLines),
		Logs:         filterStructuredLogs(rs.Logs),
		Summary:      strings.TrimSpace(rs.Summary),
		Diffs:        slices.Clone(rs.Diffs),
		HasChanges:   hasChanges,
		CanRetry:     rs.Status == "failed",
		CanRevert:    rs.Status == "succeeded" && hasChanges,
		TokenSummary: formatTokenSummary(rs),
		StartedAt:    rs.StartedAt,
		FinishedAt:   rs.FinishedAt,
	}

	if task.Summary != "" && rs.Status == "failed" {
		task.ErrorMessage = task.Summary
	}
	if len(rs.Diffs) > 0 {
		task.ChangePreviews = extractChangePreviews(rs.Diffs, maxCompletedChangePreview)
	}
	return task
}

func filterStructuredLogs(logs []agentcli.LogEntry) []agentcli.LogEntry {
	out := make([]agentcli.LogEntry, 0, len(logs))
	for _, entry := range logs {
		if entry.Kind == agentcli.LogKindCommand {
			continue
		}
		text := strings.TrimSpace(entry.Text)
		if text == "" {
			continue
		}
		entry.Text = text
		out = append(out, entry)
	}
	return out
}

func filterCompactStreamLines(logs []agentcli.LogEntry, fallbackLines []string, limit int) []string {
	if limit <= 0 {
		return nil
	}
	lines := make([]string, 0, limit)
	appendClean := func(prefix, text string) {
		text = strings.TrimSpace(text)
		if text == "" || isPathNoiseLine(text) {
			return
		}
		if prefix != "" && !strings.HasPrefix(text, prefix) {
			text = prefix + text
		}
		lines = append(lines, text)
	}

	for _, entry := range logs {
		if entry.Kind == agentcli.LogKindCommand {
			continue
		}
		var prefix string
		switch entry.Kind {
		case agentcli.LogKindTool:
			prefix = "⚙ "
		case agentcli.LogKindError:
			prefix = "✗ "
		case agentcli.LogKindSystem, agentcli.LogKindThinking:
			prefix = "· "
		}
		appendClean(prefix, entry.Text)
	}
	if len(lines) == 0 {
		for _, line := range fallbackLines {
			appendClean("· ", line)
		}
	}
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	return lines
}

func isPathNoiseLine(text string) bool {
	if strings.HasPrefix(text, "/") || strings.HasPrefix(text, "~/") || strings.HasPrefix(text, "--") {
		return true
	}
	return false
}

func extractChangePreviews(diffs []agentcli.FileDiff, limit int) []string {
	if limit <= 0 {
		return nil
	}
	var previews []string
	for _, d := range diffs {
		for _, line := range d.Lines {
			if strings.HasPrefix(line, "+ ") {
				item := strings.TrimSpace(strings.TrimPrefix(line, "+ "))
				item = strings.TrimPrefix(item, "- ")
				if item != "" {
					previews = append(previews, item)
					if len(previews) >= limit {
						return previews
					}
				}
			}
		}
	}
	return previews
}

func formatTokenSummary(rs agentcli.RunState) string {
	var parts []string
	if rs.Usage != nil && (rs.Usage.InputTokens > 0 || rs.Usage.OutputTokens > 0) {
		parts = append(parts, fmt.Sprintf("%s / %s tok", compactTokenCount(rs.Usage.InputTokens), compactTokenCount(rs.Usage.OutputTokens)))
	}
	if rs.Cost != nil && rs.Cost.TotalUSD > 0 {
		parts = append(parts, fmt.Sprintf("$%.3f", rs.Cost.TotalUSD))
	}
	return strings.Join(parts, " · ")
}

func compactTokenCount(n int64) string {
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000.0)
	}
	return fmt.Sprintf("%d", n)
}
