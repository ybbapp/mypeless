package buffer

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/codexrpc"
)

const (
	defaultMaxThreadTurns = codexrpc.MaxSessionTurns
	defaultThreadIdleTTL  = codexrpc.MaxSessionIdleTTL
)

// CodexOption configures a CodexMerger.
type CodexOption func(*CodexMerger)

// WithCodexModel overrides the auto-selected Codex model ID.
func WithCodexModel(model string) CodexOption {
	return func(m *CodexMerger) { m.model = model }
}

// WithCodexEffort overrides the auto-selected Codex reasoning effort.
func WithCodexEffort(effort string) CodexOption {
	return func(m *CodexMerger) { m.effort = effort }
}

// WithCodexClock injects a custom clock for thread idle-TTL tests.
func WithCodexClock(now func() time.Time) CodexOption {
	return func(m *CodexMerger) {
		if now != nil {
			m.now = now
		}
	}
}

// WithCodexMaxTurns overrides the per-thread rotation limit (default 512).
func WithCodexMaxTurns(n int) CodexOption {
	return func(m *CodexMerger) {
		if n > 0 {
			m.maxTurns = n
		}
	}
}

// WithCodexIdleTTL overrides the per-thread idle rotation TTL (default 4h).
func WithCodexIdleTTL(d time.Duration) CodexOption {
	return func(m *CodexMerger) {
		if d > 0 {
			m.idleTTL = d
		}
	}
}

// CodexMerger merges multi-turn voice buffer updates over one ephemeral
// codexrpc.Thread per SessionID, reusing a shared *codexrpc.CodexPool.
type CodexMerger struct {
	pool     *codexrpc.CodexPool
	model    string
	effort   string
	now      func() time.Time
	maxTurns int
	idleTTL  time.Duration

	runMu sync.Mutex // serializes turns against the reusable thread

	mu                   sync.Mutex
	sessionID            string
	devKey               string
	thread               *codexrpc.Thread
	turnCount            int
	lastInput            int64
	consecutiveSlowTurns int
	lastUsed             time.Time
	closed               bool
}

// NewCodexMerger creates a Codex-backed buffer merger over the shared pool.
func NewCodexMerger(pool *codexrpc.CodexPool, opts ...CodexOption) *CodexMerger {
	m := &CodexMerger{
		pool:     pool,
		now:      time.Now,
		maxTurns: defaultMaxThreadTurns,
		idleTTL:  defaultThreadIdleTTL,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

// ThreadID returns the active ephemeral thread ID, or "" if none is open.
func (m *CodexMerger) ThreadID() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.thread == nil {
		return ""
	}
	return m.thread.ID()
}

// Merge dispatches a single buffer merge turn on the session's ephemeral Codex
// thread, reseeding the draft after a rotation.
func (m *CodexMerger) Merge(ctx context.Context, req MergeRequest) (MergeResult, error) {
	if m.pool == nil {
		return MergeResult{Driver: "codex"}, codexrpc.ErrCodexUnavailable
	}
	if err := ctx.Err(); err != nil {
		return MergeResult{Driver: "codex"}, err
	}

	m.runMu.Lock()
	defer m.runMu.Unlock()

	dev := DeveloperInstructions(PromptInput{Instructions: req.Instructions})
	if req.AppName == "" {
		req.AppName = req.BundleID
		req.BundleID = ""
	}
	guidance := DeveloperInstructions(PromptInput{
		AppName:     req.AppName,
		BundleID:    req.BundleID,
		VocabWords:  req.VocabWords,
		ScenePrompt: req.ScenePrompt,
	})

	thread, isSeedTurn, err := m.ensureThread(ctx, req.SessionID, dev)
	if err != nil {
		return MergeResult{Driver: "codex"}, err
	}

	var input string
	if isSeedTurn {
		input = FormatSeedMergeEnvelope(req)
	} else {
		input = FormatMergeEnvelope(req)
	}

	input = "<context>\n" + html.EscapeString(guidance) + "\n</context>\n" + input
	var (
		captured  BufferUpdateArgs
		gotUpdate bool
	)
	turnStarted := m.now()
	res, err := thread.RunToolTurn(ctx, codexrpc.ToolTurnOptions{
		Input: input, RejectDirty: true,
		Kind: "buffer_merge", RawInput: req.NewSpeech, ContextSummary: guidance, AppName: req.AppName,
		OutputText: func() string { return captured.MergedText },
		EarlyExit: func(tool string, _ json.RawMessage) bool {
			return tool == ToolBufferUpdate && gotUpdate
		},
	}, func(_ context.Context, tool string, args json.RawMessage) (json.RawMessage, bool) {
		if tool != ToolBufferUpdate {
			return json.RawMessage(`{"ok":false,"error":"unknown_tool"}`), false
		}
		parsed, parseErr := parseBufferUpdate(args)
		if parseErr != nil {
			errPayload, _ := json.Marshal(map[string]any{
				"ok":    false,
				"error": parseErr.Error(),
			})
			return errPayload, false
		}
		captured = parsed
		gotUpdate = true
		return json.RawMessage(`{"ok":true}`), true
	})

	m.mu.Lock()
	if m.thread == thread {
		now := m.now()
		m.turnCount++
		m.lastUsed = now
		if res.ContextTokens > 0 {
			m.lastInput = res.ContextTokens
		} else if res.InputTokens > 0 {
			m.lastInput = res.InputTokens
		}
		dur := time.Duration(res.DurationMS) * time.Millisecond
		if clockDur := now.Sub(turnStarted); clockDur > dur {
			dur = clockDur
		}
		m.consecutiveSlowTurns = codexrpc.TrackSlowTurn(
			m.consecutiveSlowTurns,
			m.lastInput,
			dur,
			codexrpc.SlowLatencyInputTokens,
			codexrpc.SlowLatencyTurnThreshold,
		)
	}
	m.mu.Unlock()

	if !gotUpdate {
		if err != nil {
			return MergeResult{
				Driver:           "codex",
				Model:            codexrpc.FormatModelDisplayName(thread.Model(), ""),
				InputTokens:      res.InputTokens,
				CachedTokens:     res.CachedTokens,
				CacheWriteTokens: res.CacheWriteTokens,
				OutputTokens:     res.OutputTokens,
				DurationMS:       res.DurationMS,
			}, err
		}
		return MergeResult{
			Driver:     "codex",
			Model:      codexrpc.FormatModelDisplayName(thread.Model(), ""),
			DurationMS: res.DurationMS,
		}, fmt.Errorf("codex buffer merge returned no %s call", ToolBufferUpdate)
	}

	// If EarlyExit already captured a valid buffer_update, ignore trailing turn errors
	// caused by our own interrupt.
	if err != nil && !res.EarlyExit {
		return MergeResult{
			Driver:     "codex",
			Model:      codexrpc.FormatModelDisplayName(thread.Model(), ""),
			DurationMS: res.DurationMS,
		}, err
	}

	return MergeResult{
		MergedText:       captured.MergedText,
		Mode:             captured.Mode,
		Summary:          captured.Summary,
		Driver:           "codex",
		Model:            codexrpc.FormatModelDisplayName(thread.Model(), ""),
		InputTokens:      res.InputTokens,
		CachedTokens:     res.CachedTokens,
		CacheWriteTokens: res.CacheWriteTokens,
		OutputTokens:     res.OutputTokens,
		DurationMS:       res.DurationMS,
		EarlyExit:        res.EarlyExit,
	}, nil
}

func (m *CodexMerger) ensureThread(ctx context.Context, sessionID, dev string) (*codexrpc.Thread, bool, error) {
	now := m.now()
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, false, context.Canceled
	}
	reason := "cold_start"
	switch {
	case m.thread == nil:
	case m.sessionID != sessionID:
		reason = "manual_reset"
	case m.devKey != dev:
		reason = "config_changed"
	case m.turnCount >= m.maxTurns:
		reason = "turn_limit"
	case !m.lastUsed.IsZero() && now.Sub(m.lastUsed) >= m.idleTTL:
		reason = "idle_expired"
	case !m.thread.Healthy():
		reason = "error_recovery"
	case m.lastInput >= codexrpc.MaxSessionInputTokens:
		reason = "token_limit"
	case m.consecutiveSlowTurns >= codexrpc.SlowLatencyConsecutiveTurns && m.lastInput >= codexrpc.SlowLatencyInputTokens:
		reason = "slow_latency"
	default:
		m.lastUsed = now
		th := m.thread
		m.mu.Unlock()
		return th, false, nil
	}
	old := m.thread
	m.thread = nil
	m.turnCount = 0
	m.consecutiveSlowTurns = 0
	m.mu.Unlock()

	if old != nil {
		_ = old.Close()
	}

	th, err := m.pool.OpenThread(ctx, codexrpc.ThreadInit{RotationReason: reason,
		BaseInstructions:      BaseInstructions() + "\nUse only this turn’s <context> for scene, vocabulary and application guidance.",
		DeveloperInstructions: dev,
		Tools:                 BufferTools(),
		Model:                 m.model,
		ReasoningEffort:       m.effort,
	})
	if err != nil {
		return nil, false, err
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		_ = th.Close()
		return nil, false, context.Canceled
	}
	m.thread = th
	m.sessionID = sessionID
	m.devKey = dev
	m.turnCount = 0
	m.lastInput = 0
	m.consecutiveSlowTurns = 0
	m.lastUsed = now
	m.mu.Unlock()
	return th, true, nil
}

// Close interrupts and releases the active thread reference while leaving the
// shared CodexPool subprocess alive for reuse.
func (m *CodexMerger) Close() error {
	m.mu.Lock()
	m.closed = true
	th := m.thread
	m.thread = nil
	m.turnCount = 0
	m.consecutiveSlowTurns = 0
	m.mu.Unlock()
	if th != nil {
		_ = th.Interrupt()
		return th.Close()
	}
	return nil
}
