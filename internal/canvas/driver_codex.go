package canvas

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
)

var (
	// ErrCodexUnavailable indicates the codex binary is missing, unauthenticated, or failed to start.
	ErrCodexUnavailable = errors.New("codex app-server unavailable")
	// ErrCodexIsolationFailed indicates thread/start did not confirm isolated dynamic tools mode.
	ErrCodexIsolationFailed = errors.New("codex isolation verification failed")
)

const (
	defaultCodexStartTimeout = 3 * time.Second
	defaultCodexIdleClose    = 20 * time.Minute
	maxCodexStderrBytes      = 8 * 1024
)

// CodexConfig configures the persistent codex app-server --stdio pool.
type CodexConfig struct {
	BinaryPath     string   // optional explicit binary; empty uses FindBinary("codex")
	Args           []string // optional override args (default: ["app-server", "--stdio"])
	PreferredModel string   // optional preferred model ID
	StartTimeout   time.Duration
	IdleTimeout    time.Duration
	FindBinary     func(provider string) string
}

func (c CodexConfig) resolveBinary() string {
	if p := strings.TrimSpace(c.BinaryPath); p != "" {
		return p
	}
	finder := c.FindBinary
	if finder == nil {
		finder = agentcli.FindBinary
	}
	return finder("codex")
}

func (c CodexConfig) args() []string {
	if len(c.Args) > 0 {
		return c.Args
	}
	return []string{"app-server", "--stdio"}
}

func (c CodexConfig) startTimeout() time.Duration {
	if c.StartTimeout > 0 {
		return c.StartTimeout
	}
	return defaultCodexStartTimeout
}

func (c CodexConfig) idleTimeout() time.Duration {
	if c.IdleTimeout > 0 {
		return c.IdleTimeout
	}
	return defaultCodexIdleClose
}

type boundedStderr struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (b *boundedStderr) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.max <= 0 {
		b.max = maxCodexStderrBytes
	}
	if len(p) >= b.max {
		b.buf.Reset()
		b.buf.Write(p[len(p)-b.max:])
		return len(p), nil
	}
	if b.buf.Len()+len(p) > b.max {
		drop := b.buf.Len() + len(p) - b.max
		rest := append([]byte(nil), b.buf.Bytes()[drop:]...)
		b.buf.Reset()
		b.buf.Write(rest)
	}
	return b.buf.Write(p)
}

func (b *boundedStderr) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(b.buf.String())
}

type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message)
}

type codexModelInfo struct {
	ID                        string `json:"id"`
	Model                     string `json:"model"`
	DefaultReasoningEffort    string `json:"defaultReasoningEffort"`
	SupportedReasoningEfforts []struct {
		ReasoningEffort string `json:"reasoningEffort"`
	} `json:"supportedReasoningEfforts"`
}

type codexTokenCounts struct {
	InputTokens           int64 `json:"inputTokens"`
	CachedInputTokens     int64 `json:"cachedInputTokens"`
	CacheWriteInputTokens int64 `json:"cacheWriteInputTokens"`
	OutputTokens          int64 `json:"outputTokens"`
	ReasoningOutputTokens int64 `json:"reasoningOutputTokens"`
}

type activeTurnSink struct {
	threadID string
	onEvent  func(rpcEnvelope)
}

type codexProcess struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stderr *boundedStderr

	writeMu sync.Mutex
	nextID  atomic.Int64

	pendingMu sync.Mutex
	pending   map[string]chan rpcEnvelope

	turnsMu sync.RWMutex
	turns   map[string]*activeTurnSink

	selectedModel  string
	selectedEffort string

	doneOnce sync.Once
	done     chan struct{}
	readErr  error
	closed   atomic.Bool
}

func startCodexProcess(ctx context.Context, binary string, args []string) (*codexProcess, error) {
	cmd := exec.Command(binary, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("%w: stdin pipe: %v", ErrCodexUnavailable, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("%w: stdout pipe: %v", ErrCodexUnavailable, err)
	}
	stderrBuf := &boundedStderr{max: maxCodexStderrBytes}
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("%w: start: %v", ErrCodexUnavailable, err)
	}

	p := &codexProcess{
		cmd:     cmd,
		stdin:   stdin,
		stderr:  stderrBuf,
		pending: make(map[string]chan rpcEnvelope),
		turns:   make(map[string]*activeTurnSink),
		done:    make(chan struct{}),
	}

	go p.readLoop(stdout)

	// 1. initialize
	initResp, err := p.call(ctx, "initialize", map[string]any{
		"clientInfo": map[string]any{
			"name":    "mypeless",
			"title":   "Mypeless Live Subtitle Canvas",
			"version": "0.3.001",
		},
		"capabilities": map[string]any{
			"experimentalApi":    true,
			"requestAttestation": false,
		},
	})
	if err != nil {
		_ = p.close()
		return nil, wrapCodexErr(err, stderrBuf.String())
	}
	if initResp.Error != nil {
		_ = p.close()
		return nil, wrapCodexErr(initResp.Error, stderrBuf.String())
	}

	// 2. initialized notification
	if err := p.notify("initialized", map[string]any{}); err != nil {
		_ = p.close()
		return nil, wrapCodexErr(err, stderrBuf.String())
	}

	return p, nil
}

func (p *codexProcess) readLoop(stdout io.ReadCloser) {
	defer p.doneOnce.Do(func() {
		p.closed.Store(true)
		p.pendingMu.Lock()
		for id, ch := range p.pending {
			close(ch)
			delete(p.pending, id)
		}
		p.pendingMu.Unlock()
		p.turnsMu.Lock()
		clear(p.turns)
		p.turnsMu.Unlock()
		_ = stdout.Close()
		_ = p.cmd.Wait()
		close(p.done)
	})

	reader := bufio.NewReaderSize(stdout, 64*1024)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				var env rpcEnvelope
				if jsonErr := json.Unmarshal(trimmed, &env); jsonErr == nil {
					p.dispatch(env)
				}
			}
		}
		if err != nil {
			p.readErr = err
			return
		}
	}
}

func (p *codexProcess) dispatch(env rpcEnvelope) {
	// Server-initiated request (has both method and id), e.g. item/tool/call.
	if env.Method != "" && len(env.ID) > 0 && string(env.ID) != "null" {
		p.turnsMu.RLock()
		// Route to matching thread sink, or sole active sink if threadId omitted.
		var target *activeTurnSink
		tid := extractThreadID(env.Params)
		if tid != "" {
			target = p.turns[tid]
		}
		if target == nil && len(p.turns) == 1 {
			for _, sink := range p.turns {
				target = sink
			}
		}
		p.turnsMu.RUnlock()
		if target != nil && target.onEvent != nil {
			target.onEvent(env)
		}
		return
	}

	// Response to a client request.
	if env.Method == "" && len(env.ID) > 0 {
		key := string(bytes.TrimSpace(env.ID))
		p.pendingMu.Lock()
		ch := p.pending[key]
		delete(p.pending, key)
		p.pendingMu.Unlock()
		if ch != nil {
			ch <- env
			close(ch)
		}
		return
	}

	// Server notification.
	if env.Method != "" {
		p.turnsMu.RLock()
		var target *activeTurnSink
		tid := extractThreadID(env.Params)
		if tid != "" {
			target = p.turns[tid]
		}
		if target == nil && len(p.turns) == 1 {
			for _, sink := range p.turns {
				target = sink
			}
		}
		p.turnsMu.RUnlock()
		if target != nil && target.onEvent != nil {
			target.onEvent(env)
		}
	}
}

func extractThreadID(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var peek struct {
		ThreadID string `json:"threadId"`
	}
	if json.Unmarshal(raw, &peek) == nil {
		return peek.ThreadID
	}
	return ""
}

func (p *codexProcess) writeJSON(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if p.closed.Load() {
		return ErrCodexUnavailable
	}
	_, err = p.stdin.Write(data)
	return err
}

func (p *codexProcess) notify(method string, params any) error {
	return p.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
}

func (p *codexProcess) call(ctx context.Context, method string, params any) (rpcEnvelope, error) {
	id := p.nextID.Add(1)
	key := fmt.Sprintf("%d", id)
	ch := make(chan rpcEnvelope, 1)

	p.pendingMu.Lock()
	if p.closed.Load() {
		p.pendingMu.Unlock()
		return rpcEnvelope{}, ErrCodexUnavailable
	}
	p.pending[key] = ch
	p.pendingMu.Unlock()

	err := p.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		p.pendingMu.Lock()
		delete(p.pending, key)
		p.pendingMu.Unlock()
		return rpcEnvelope{}, err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return rpcEnvelope{}, ErrCodexUnavailable
		}
		return resp, nil
	case <-ctx.Done():
		p.pendingMu.Lock()
		delete(p.pending, key)
		p.pendingMu.Unlock()
		return rpcEnvelope{}, ctx.Err()
	case <-p.done:
		return rpcEnvelope{}, ErrCodexUnavailable
	}
}

func (p *codexProcess) selectModelAndEffort(ctx context.Context, preferredModel string) (model, effort string, err error) {
	resp, err := p.call(ctx, "model/list", map[string]any{"includeHidden": true})
	if err != nil {
		return "", "", err
	}
	if resp.Error != nil {
		return "", "", resp.Error
	}
	var decoded struct {
		Data []codexModelInfo `json:"data"`
	}
	if err := json.Unmarshal(resp.Result, &decoded); err != nil {
		return "", "", fmt.Errorf("decode model/list: %w", err)
	}
	if len(decoded.Data) == 0 {
		return preferredModel, "", nil
	}
	var chosen codexModelInfo
	found := false
	if preferredModel != "" {
		for _, m := range decoded.Data {
			id := m.ID
			if id == "" {
				id = m.Model
			}
			if id == preferredModel {
				chosen = m
				found = true
				break
			}
		}
	}
	if !found {
		chosen = decoded.Data[0]
	}
	modelID := chosen.ID
	if modelID == "" {
		modelID = chosen.Model
	}
	var efforts []string
	for _, e := range chosen.SupportedReasoningEfforts {
		if e.ReasoningEffort != "" {
			efforts = append(efforts, e.ReasoningEffort)
		}
	}
	effort = pickLowestEffort(efforts, chosen.DefaultReasoningEffort)
	return modelID, effort, nil
}

func pickLowestEffort(supported []string, fallback string) string {
	if len(supported) == 0 {
		return fallback
	}
	for _, cand := range []string{"none", "minimal", "low"} {
		if slices.Contains(supported, cand) {
			return cand
		}
	}
	return supported[0]
}

func (p *codexProcess) registerTurnSink(threadID string, sink *activeTurnSink) {
	p.turnsMu.Lock()
	p.turns[threadID] = sink
	p.turnsMu.Unlock()
}

func (p *codexProcess) unregisterTurnSink(threadID string) {
	p.turnsMu.Lock()
	delete(p.turns, threadID)
	p.turnsMu.Unlock()
}

func (p *codexProcess) alive() bool {
	return !p.closed.Load()
}

func (p *codexProcess) close() error {
	p.closed.Store(true)
	_ = p.stdin.Close()
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
	select {
	case <-p.done:
	case <-time.After(2 * time.Second):
	}
	return nil
}

func wrapCodexErr(err error, stderr string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrCodexIsolationFailed) || errors.Is(err, ErrCodexUnavailable) {
		return err
	}
	msg := err.Error()
	if stderr != "" {
		msg += " (stderr: " + truncateDiffPreview(stderr, 240) + ")"
	}
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "auth") || strings.Contains(lower, "login") || strings.Contains(lower, "unauth") || strings.Contains(lower, "credential") || strings.Contains(lower, "token") {
		return fmt.Errorf("%w: %s", ErrCodexUnavailable, msg)
	}
	return fmt.Errorf("%w: %s", ErrCodexUnavailable, msg)
}

// CodexPool reuses a single codex app-server --stdio subprocess across dictation
// sessions, creating a fresh ephemeral isolated thread per session and closing
// the subprocess automatically after idle timeout or explicit Close().
type CodexPool struct {
	cfg CodexConfig

	mu        sync.Mutex
	proc      *codexProcess
	lastUsed  time.Time
	idleTimer *time.Timer
	closed    bool
}

// NewCodexPool creates a reusable pool for codex app-server --stdio.
func NewCodexPool(cfg CodexConfig) *CodexPool {
	return &CodexPool{cfg: cfg}
}

// Available reports whether the codex executable can be found.
func (pool *CodexPool) Available() bool {
	return pool.cfg.resolveBinary() != ""
}

// OpenSession ensures the persistent process is running and opens a new
// isolated ephemeral thread for init. If isolation verification fails, the
// subprocess is immediately terminated and ErrCodexIsolationFailed is returned.
func (pool *CodexPool) OpenSession(ctx context.Context, init SessionInit) (*CodexSession, error) {
	proc, err := pool.ensureProcess(ctx)
	if err != nil {
		return nil, err
	}

	startCtx, cancel := context.WithTimeout(ctx, pool.cfg.startTimeout())
	defer cancel()

	tools := init.Tools
	if tools == nil {
		tools = []ToolSpec{}
	}
	// Hard contract: NEVER pass approvalPolicy, sandbox, or cwd to thread/start.
	params := map[string]any{
		"ephemeral":               true,
		"isolatedDynamicTools":    true,
		"environments":            []any{},
		"selectedCapabilityRoots": []any{},
		"baseInstructions":        init.BaseInstructions,
		"developerInstructions":   init.DeveloperInstructions,
		"dynamicTools":            tools,
	}
	if proc.selectedModel != "" {
		params["model"] = proc.selectedModel
	}

	resp, err := proc.call(startCtx, "thread/start", params)
	if err != nil {
		pool.killProcess(proc)
		return nil, wrapCodexErr(err, proc.stderr.String())
	}
	if resp.Error != nil {
		pool.killProcess(proc)
		return nil, wrapCodexErr(resp.Error, proc.stderr.String())
	}

	var result struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		Model                string   `json:"model"`
		IsolatedDynamicTools bool     `json:"isolatedDynamicTools"`
		InstructionSources   []string `json:"instructionSources"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		pool.killProcess(proc)
		return nil, fmt.Errorf("%w: decode thread/start: %v", ErrCodexIsolationFailed, err)
	}

	// Mandatory isolation verification: abort immediately if not strictly isolated.
	if !result.IsolatedDynamicTools || len(result.InstructionSources) > 0 {
		pool.killProcess(proc)
		return nil, fmt.Errorf("%w: isolatedDynamicTools=%v instructionSources=%d",
			ErrCodexIsolationFailed, result.IsolatedDynamicTools, len(result.InstructionSources))
	}

	model := result.Model
	if model == "" {
		model = proc.selectedModel
	}
	pool.touchIdle()

	return &CodexSession{
		pool:     pool,
		proc:     proc,
		threadID: result.Thread.ID,
		model:    model,
		effort:   proc.selectedEffort,
	}, nil
}

func (pool *CodexPool) ensureProcess(ctx context.Context) (*codexProcess, error) {
	pool.mu.Lock()
	if pool.closed {
		pool.mu.Unlock()
		return nil, ErrCodexUnavailable
	}
	if pool.proc != nil && pool.proc.alive() {
		proc := pool.proc
		pool.lastUsed = time.Now()
		pool.mu.Unlock()
		return proc, nil
	}
	pool.mu.Unlock()

	binary := pool.cfg.resolveBinary()
	if binary == "" {
		return nil, fmt.Errorf("%w: binary not found", ErrCodexUnavailable)
	}

	startCtx, cancel := context.WithTimeout(ctx, pool.cfg.startTimeout())
	defer cancel()

	proc, err := startCodexProcess(startCtx, binary, pool.cfg.args())
	if err != nil {
		return nil, err
	}

	model, effort, err := proc.selectModelAndEffort(startCtx, pool.cfg.PreferredModel)
	if err != nil {
		_ = proc.close()
		return nil, wrapCodexErr(err, proc.stderr.String())
	}
	proc.selectedModel = model
	proc.selectedEffort = effort

	pool.mu.Lock()
	if pool.closed {
		pool.mu.Unlock()
		_ = proc.close()
		return nil, ErrCodexUnavailable
	}
	if pool.proc != nil && pool.proc.alive() {
		existing := pool.proc
		pool.mu.Unlock()
		_ = proc.close()
		return existing, nil
	}
	pool.proc = proc
	pool.lastUsed = time.Now()
	pool.resetIdleTimerLocked()
	pool.mu.Unlock()
	return proc, nil
}

func (pool *CodexPool) killProcess(target *codexProcess) {
	pool.mu.Lock()
	if pool.proc == target {
		pool.proc = nil
	}
	pool.mu.Unlock()
	if target != nil {
		_ = target.close()
	}
}

func (pool *CodexPool) touchIdle() {
	pool.mu.Lock()
	pool.lastUsed = time.Now()
	pool.resetIdleTimerLocked()
	pool.mu.Unlock()
}

func (pool *CodexPool) resetIdleTimerLocked() {
	if pool.idleTimer != nil {
		pool.idleTimer.Stop()
	}
	idle := pool.cfg.idleTimeout()
	pool.idleTimer = time.AfterFunc(idle, func() {
		pool.mu.Lock()
		proc := pool.proc
		if proc != nil && time.Since(pool.lastUsed) >= idle {
			pool.proc = nil
			pool.mu.Unlock()
			_ = proc.close()
			return
		}
		pool.mu.Unlock()
	})
}

// Close terminates the managed codex subprocess cleanly with zero orphan processes.
func (pool *CodexPool) Close() error {
	pool.mu.Lock()
	pool.closed = true
	if pool.idleTimer != nil {
		pool.idleTimer.Stop()
		pool.idleTimer = nil
	}
	proc := pool.proc
	pool.proc = nil
	pool.mu.Unlock()
	if proc != nil {
		return proc.close()
	}
	return nil
}

// CodexSession implements DriverSession over one isolated ephemeral thread.
type CodexSession struct {
	pool      *CodexPool
	proc      *codexProcess
	threadID  string
	model     string
	effort    string
	prevTotal codexTokenCounts
	mu        sync.Mutex
	closed    bool
}

// DriverName returns "codex".
func (s *CodexSession) DriverName() string { return "codex" }

// Model returns the active model reported by thread/start or model/list.
func (s *CodexSession) Model() string { return s.model }

// Effort returns the automatically selected lowest reasoning effort.
func (s *CodexSession) Effort() string { return s.effort }

// RunTurn dispatches a DeltaTurn, handles synchronous item/tool/call callbacks,
// tracks token usage, and exits early on Final turns once all batch segments
// have been successfully patched (skipping the tail 'ok' overhead).
func (s *CodexSession) RunTurn(ctx context.Context, turn DeltaTurn, onTool ToolCallHandler) (TurnMeta, error) {
	s.mu.Lock()
	if s.closed || !s.proc.alive() {
		s.mu.Unlock()
		return TurnMeta{Driver: "codex"}, ErrCodexUnavailable
	}
	prevTotal := s.prevTotal
	s.mu.Unlock()

	startedAt := time.Now()
	envelope := FormatDeltaEnvelope(turn)

	batchSet := make(map[string]bool, len(turn.Segments))
	for _, seg := range turn.Segments {
		batchSet[seg.ID] = true
	}
	appliedSet := make(map[string]bool, len(turn.Segments))

	type eventMsg struct {
		env rpcEnvelope
	}
	events := make(chan eventMsg, 32)
	s.proc.registerTurnSink(s.threadID, &activeTurnSink{
		threadID: s.threadID,
		onEvent: func(env rpcEnvelope) {
			select {
			case events <- eventMsg{env: env}:
			case <-ctx.Done():
			}
		},
	})
	defer s.proc.unregisterTurnSink(s.threadID)

	params := map[string]any{
		"threadId": s.threadID,
		"input": []map[string]any{
			{
				"type":          "text",
				"text":          envelope,
				"text_elements": []any{},
			},
		},
	}
	if s.effort != "" {
		params["effort"] = s.effort
	}

	turnResp, err := s.proc.call(ctx, "turn/start", params)
	if err != nil {
		return TurnMeta{Driver: "codex", DurationMS: time.Since(startedAt).Milliseconds()}, wrapCodexErr(err, s.proc.stderr.String())
	}
	if turnResp.Error != nil {
		return TurnMeta{Driver: "codex", DurationMS: time.Since(startedAt).Milliseconds()}, wrapCodexErr(turnResp.Error, s.proc.stderr.String())
	}

	latestTotal := prevTotal
	earlyExit := false

loop:
	for {
		select {
		case <-ctx.Done():
			_ = s.Interrupt()
			return TurnMeta{Driver: "codex", DurationMS: time.Since(startedAt).Milliseconds()}, ctx.Err()
		case <-s.proc.done:
			return TurnMeta{Driver: "codex", DurationMS: time.Since(startedAt).Milliseconds()}, ErrCodexUnavailable
		case item := <-events:
			env := item.env
			switch env.Method {
			case "item/tool/call":
				var callParams struct {
					Tool      string          `json:"tool"`
					Arguments json.RawMessage `json:"arguments"`
				}
				if err := json.Unmarshal(env.Params, &callParams); err != nil {
					_ = s.replyToolCall(env.ID, false, `{"ok":false,"error":"invalid_tool_call_params"}`)
					continue
				}
				respJSON, ok := onTool(ctx, callParams.Tool, callParams.Arguments)
				if len(respJSON) == 0 {
					respJSON = json.RawMessage(`{"ok":false}`)
				}
				_ = s.replyToolCall(env.ID, ok, string(respJSON))

				if callParams.Tool == "subtitle_patch" {
					recordAppliedSegs(respJSON, appliedSet)
					if turn.Final && allBatchSegsApplied(batchSet, appliedSet) {
						earlyExit = true
						// Fire-and-forget interrupt to let thread unwind cleanly.
						go func() {
							_ = s.proc.notify("turn/interrupt", map[string]any{"threadId": s.threadID})
						}()
						break loop
					}
				}

			case "thread/tokenUsage/updated":
				var tu struct {
					TokenUsage struct {
						Total codexTokenCounts `json:"total"`
					} `json:"tokenUsage"`
				}
				if json.Unmarshal(env.Params, &tu) == nil {
					latestTotal = tu.TokenUsage.Total
				}

			case "turn/completed":
				break loop
			}
		}
	}

	durationMS := time.Since(startedAt).Milliseconds()
	turnIn := max(0, latestTotal.InputTokens-prevTotal.InputTokens)
	turnCached := max(0, latestTotal.CachedInputTokens-prevTotal.CachedInputTokens)
	turnCacheWrite := max(0, latestTotal.CacheWriteInputTokens-prevTotal.CacheWriteInputTokens)
	turnOut := max(0, latestTotal.OutputTokens-prevTotal.OutputTokens)
	turnReasoning := max(0, latestTotal.ReasoningOutputTokens-prevTotal.ReasoningOutputTokens)

	s.mu.Lock()
	s.prevTotal = latestTotal
	s.mu.Unlock()
	s.pool.touchIdle()

	patched := make([]string, 0, len(appliedSet))
	for id := range appliedSet {
		patched = append(patched, id)
	}

	if turnIn > 0 || turnOut > 0 {
		domain.EmitLLMUsage(ctx, domain.LLMCallUsage{
			Provider:           "codex",
			Model:              s.model,
			InputTokens:        turnIn,
			CacheReadTokens:    turnCached,
			CacheWriteTokens:   turnCacheWrite,
			OutputTokens:       turnOut,
			InputIncludesCache: true,
			DurationMS:         durationMS,
			TokensPerSec:       domain.TokenRate(turnOut, durationMS),
		})
	}

	return TurnMeta{
		Driver:           "codex",
		EarlyExit:        earlyExit,
		InputTokens:      turnIn,
		CachedTokens:     turnCached,
		CacheWriteTokens: turnCacheWrite,
		OutputTokens:     turnOut,
		ReasoningTokens:  turnReasoning,
		DurationMS:       durationMS,
		PatchedSegIDs:    patched,
	}, nil
}

func (s *CodexSession) replyToolCall(id json.RawMessage, success bool, text string) error {
	return s.proc.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result": map[string]any{
			"success": success,
			"contentItems": []map[string]any{
				{
					"type": "inputText",
					"text": text,
				},
			},
		},
	})
}

// Interrupt sends turn/interrupt to the active thread without killing the process.
func (s *CodexSession) Interrupt() error {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed || !s.proc.alive() {
		return nil
	}
	return s.proc.notify("turn/interrupt", map[string]any{"threadId": s.threadID})
}

// Close ends this session reference (leaving the pooled app-server process alive for reuse).
func (s *CodexSession) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.proc.unregisterTurnSink(s.threadID)
	return nil
}

func recordAppliedSegs(respJSON json.RawMessage, applied map[string]bool) {
	var parsed PatchResponse
	if json.Unmarshal(respJSON, &parsed) != nil {
		return
	}
	for _, r := range parsed.Results {
		if r.Applied {
			applied[r.SegID] = true
		}
	}
}

func allBatchSegsApplied(batch, applied map[string]bool) bool {
	if len(batch) == 0 {
		return false
	}
	for id := range batch {
		if !applied[id] {
			return false
		}
	}
	return true
}
