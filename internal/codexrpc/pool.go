// Package codexrpc manages a single persistent `codex app-server --stdio`
// subprocess shared by both the LLM text client and the live subtitle canvas.
// Every session opens an ephemeral, strictly isolated thread with zero ambient
// instructions, filesystems, or MCP capabilities.
package codexrpc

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
	// ErrCodexIsolationFailed indicates thread/start did not confirm isolated dynamic tools mode,
	// or a text-only turn unexpectedly received a tool call.
	ErrCodexIsolationFailed = errors.New("codex isolation verification failed")
)

const (
	defaultCodexStartTimeout = 3 * time.Second
	defaultCodexIdleClose    = 20 * time.Minute
	maxCodexStderrBytes      = 8 * 1024
	turnEventBufferSize      = 256
)

// ToolSpec defines a dynamic tool schema sent in thread/start dynamicTools.
type ToolSpec struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// ToolCallHandler executes a dynamic tool call issued by the server.
type ToolCallHandler func(ctx context.Context, tool string, args json.RawMessage) (resp json.RawMessage, ok bool)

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

// ThreadInit supplies immutable per-thread instructions and dynamic tools.
// Pure-text LLM callers leave Tools empty (encoded as []).
type ThreadInit struct {
	BaseInstructions      string
	DeveloperInstructions string
	Tools                 []ToolSpec
}

// TextTurnResult summarizes one streaming or non-streaming text-only turn.
type TextTurnResult struct {
	Text             string
	InputTokens      int64
	CachedTokens     int64
	CacheWriteTokens int64
	OutputTokens     int64
	ReasoningTokens  int64
	DurationMS       int64
	TTFTMS           int64
}

// ToolTurnOptions configures a tool-calling turn (e.g. live subtitle canvas).
type ToolTurnOptions struct {
	Input string
	// EarlyExit, when returning true after a tool call response has been written,
	// triggers a best-effort turn/interrupt and returns immediately without waiting
	// for the trailing assistant confirmation token.
	EarlyExit func(tool string, respJSON json.RawMessage) bool
}

// ToolTurnResult summarizes one tool-calling turn.
type ToolTurnResult struct {
	EarlyExit        bool
	InputTokens      int64
	CachedTokens     int64
	CacheWriteTokens int64
	OutputTokens     int64
	ReasoningTokens  int64
	DurationMS       int64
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
			"title":   "Mypeless",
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

func truncatePreview(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes])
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
		msg += " (stderr: " + truncatePreview(stderr, 240) + ")"
	}
	return fmt.Errorf("%w: %s", ErrCodexUnavailable, msg)
}

// CodexPool reuses a single codex app-server --stdio subprocess across all
// LLM and live canvas requests, creating a fresh ephemeral isolated thread per
// call/session and closing the subprocess after idle timeout or explicit Close.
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
	if pool == nil {
		return false
	}
	return pool.cfg.resolveBinary() != ""
}

// HasProcess reports whether a live app-server subprocess is currently held by the pool.
func (pool *CodexPool) HasProcess() bool {
	if pool == nil {
		return false
	}
	pool.mu.Lock()
	defer pool.mu.Unlock()
	return pool.proc != nil && pool.proc.alive()
}

// ProbeModel ensures the persistent subprocess is initialized and returns the
// automatically selected model ID from model/list without starting a turn.
func (pool *CodexPool) ProbeModel(ctx context.Context) (string, error) {
	proc, err := pool.ensureProcess(ctx)
	if err != nil {
		return "", err
	}
	pool.touchIdle()
	return proc.selectedModel, nil
}

// OpenThread ensures the persistent process is running and opens a new
// isolated ephemeral thread for init. If isolation verification fails, the
// subprocess is immediately terminated and ErrCodexIsolationFailed is returned.
func (pool *CodexPool) OpenThread(ctx context.Context, init ThreadInit) (*Thread, error) {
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

	return &Thread{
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

// Thread represents one isolated ephemeral thread over the pooled subprocess.
type Thread struct {
	pool      *CodexPool
	proc      *codexProcess
	threadID  string
	model     string
	effort    string
	prevTotal codexTokenCounts
	mu        sync.Mutex
	closed    bool
}

// ID returns the thread identifier assigned by thread/start.
func (t *Thread) ID() string { return t.threadID }

// Model returns the active model reported by thread/start or model/list.
func (t *Thread) Model() string { return t.model }

// Effort returns the automatically selected lowest reasoning effort.
func (t *Thread) Effort() string { return t.effort }

// ProcessPID returns the PID of the backing app-server subprocess, or 0 if unavailable.
func (t *Thread) ProcessPID() int {
	if t.proc == nil || t.proc.cmd == nil || t.proc.cmd.Process == nil {
		return 0
	}
	return t.proc.cmd.Process.Pid
}

// RunTextTurn dispatches a text-only prompt turn, streams assistant deltas via
// onDelta, tracks incremental token usage, and enforces the no-tools contract:
// if the server unexpectedly emits item/tool/call, the call is immediately
// rejected with tools_disabled and ErrCodexIsolationFailed is returned.
func (t *Thread) RunTextTurn(ctx context.Context, prompt string, onDelta func(string)) (TextTurnResult, error) {
	t.mu.Lock()
	if t.closed || !t.proc.alive() {
		t.mu.Unlock()
		return TextTurnResult{}, ErrCodexUnavailable
	}
	prevTotal := t.prevTotal
	t.mu.Unlock()

	startedAt := time.Now()
	events := make(chan rpcEnvelope, turnEventBufferSize)
	turnDone := make(chan struct{})
	defer close(turnDone)

	t.proc.registerTurnSink(t.threadID, &activeTurnSink{
		threadID: t.threadID,
		onEvent: func(env rpcEnvelope) {
			select {
			case events <- env:
			case <-turnDone:
			case <-ctx.Done():
			}
		},
	})
	defer t.proc.unregisterTurnSink(t.threadID)

	params := map[string]any{
		"threadId": t.threadID,
		"input": []map[string]any{
			{
				"type":          "text",
				"text":          prompt,
				"text_elements": []any{},
			},
		},
	}
	if t.effort != "" {
		params["effort"] = t.effort
	}

	turnResp, err := t.proc.call(ctx, "turn/start", params)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			_ = t.Interrupt()
			return TextTurnResult{DurationMS: time.Since(startedAt).Milliseconds()}, err
		}
		return TextTurnResult{DurationMS: time.Since(startedAt).Milliseconds()}, wrapCodexErr(err, t.proc.stderr.String())
	}
	if turnResp.Error != nil {
		return TextTurnResult{DurationMS: time.Since(startedAt).Milliseconds()}, wrapCodexErr(turnResp.Error, t.proc.stderr.String())
	}

	var text strings.Builder
	var ttftMS int64
	latestTotal := prevTotal
	var turnErr error

loop:
	for {
		select {
		case <-ctx.Done():
			_ = t.Interrupt()
			return TextTurnResult{
				Text:       text.String(),
				DurationMS: time.Since(startedAt).Milliseconds(),
				TTFTMS:     ttftMS,
			}, ctx.Err()
		case <-t.proc.done:
			return TextTurnResult{
				Text:       text.String(),
				DurationMS: time.Since(startedAt).Milliseconds(),
				TTFTMS:     ttftMS,
			}, ErrCodexUnavailable
		case env := <-events:
			switch env.Method {
			case "item/agentMessage/delta":
				var d struct {
					Delta string `json:"delta"`
				}
				if json.Unmarshal(env.Params, &d) == nil && d.Delta != "" {
					if text.Len() == 0 {
						ttftMS = time.Since(startedAt).Milliseconds()
					}
					text.WriteString(d.Delta)
					if onDelta != nil {
						onDelta(d.Delta)
					}
				}

			case "item/tool/call":
				// Defensive rejection: text-only turns must never execute tools.
				_ = t.replyToolCall(env.ID, false, "tools_disabled")
				go func() {
					_ = t.proc.notify("turn/interrupt", map[string]any{"threadId": t.threadID})
				}()
				turnErr = fmt.Errorf("%w: unexpected item/tool/call in text-only turn", ErrCodexIsolationFailed)
				break loop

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
				turnErr = parseTurnCompletedError(env.Params)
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

	t.mu.Lock()
	t.prevTotal = latestTotal
	t.mu.Unlock()
	t.pool.touchIdle()

	if turnIn > 0 || turnOut > 0 {
		domain.EmitLLMUsage(ctx, domain.LLMCallUsage{
			Provider:           string(domain.LLMCodex),
			Model:              t.model,
			InputTokens:        turnIn,
			CacheReadTokens:    turnCached,
			CacheWriteTokens:   turnCacheWrite,
			OutputTokens:       turnOut,
			InputIncludesCache: true,
			DurationMS:         durationMS,
			TTFTMS:             ttftMS,
			TokensPerSec:       domain.TokenRate(turnOut, durationMS),
		})
	}

	return TextTurnResult{
		Text:             text.String(),
		InputTokens:      turnIn,
		CachedTokens:     turnCached,
		CacheWriteTokens: turnCacheWrite,
		OutputTokens:     turnOut,
		ReasoningTokens:  turnReasoning,
		DurationMS:       durationMS,
		TTFTMS:           ttftMS,
	}, turnErr
}

// RunToolTurn dispatches a prompt turn, handles synchronous item/tool/call
// callbacks, tracks incremental token usage, and exits early whenever
// opts.EarlyExit returns true after replying to a tool call.
func (t *Thread) RunToolTurn(ctx context.Context, opts ToolTurnOptions, onTool ToolCallHandler) (ToolTurnResult, error) {
	t.mu.Lock()
	if t.closed || !t.proc.alive() {
		t.mu.Unlock()
		return ToolTurnResult{}, ErrCodexUnavailable
	}
	prevTotal := t.prevTotal
	t.mu.Unlock()

	startedAt := time.Now()
	events := make(chan rpcEnvelope, turnEventBufferSize)
	turnDone := make(chan struct{})
	defer close(turnDone)

	t.proc.registerTurnSink(t.threadID, &activeTurnSink{
		threadID: t.threadID,
		onEvent: func(env rpcEnvelope) {
			select {
			case events <- env:
			case <-turnDone:
			case <-ctx.Done():
			}
		},
	})
	defer t.proc.unregisterTurnSink(t.threadID)

	params := map[string]any{
		"threadId": t.threadID,
		"input": []map[string]any{
			{
				"type":          "text",
				"text":          opts.Input,
				"text_elements": []any{},
			},
		},
	}
	if t.effort != "" {
		params["effort"] = t.effort
	}

	turnResp, err := t.proc.call(ctx, "turn/start", params)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			_ = t.Interrupt()
			return ToolTurnResult{DurationMS: time.Since(startedAt).Milliseconds()}, err
		}
		return ToolTurnResult{DurationMS: time.Since(startedAt).Milliseconds()}, wrapCodexErr(err, t.proc.stderr.String())
	}
	if turnResp.Error != nil {
		return ToolTurnResult{DurationMS: time.Since(startedAt).Milliseconds()}, wrapCodexErr(turnResp.Error, t.proc.stderr.String())
	}

	latestTotal := prevTotal
	earlyExit := false
	var turnErr error

loop:
	for {
		select {
		case <-ctx.Done():
			_ = t.Interrupt()
			return ToolTurnResult{DurationMS: time.Since(startedAt).Milliseconds()}, ctx.Err()
		case <-t.proc.done:
			return ToolTurnResult{DurationMS: time.Since(startedAt).Milliseconds()}, ErrCodexUnavailable
		case env := <-events:
			switch env.Method {
			case "item/tool/call":
				var callParams struct {
					Tool      string          `json:"tool"`
					Arguments json.RawMessage `json:"arguments"`
				}
				if err := json.Unmarshal(env.Params, &callParams); err != nil {
					_ = t.replyToolCall(env.ID, false, `{"ok":false,"error":"invalid_tool_call_params"}`)
					continue
				}
				var respJSON json.RawMessage
				var ok bool
				if onTool != nil {
					respJSON, ok = onTool(ctx, callParams.Tool, callParams.Arguments)
				}
				if len(respJSON) == 0 {
					respJSON = json.RawMessage(`{"ok":false}`)
				}
				_ = t.replyToolCall(env.ID, ok, string(respJSON))

				if opts.EarlyExit != nil && opts.EarlyExit(callParams.Tool, respJSON) {
					earlyExit = true
					go func() {
						_ = t.proc.notify("turn/interrupt", map[string]any{"threadId": t.threadID})
					}()
					break loop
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
				turnErr = parseTurnCompletedError(env.Params)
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

	t.mu.Lock()
	t.prevTotal = latestTotal
	t.mu.Unlock()
	t.pool.touchIdle()

	if turnIn > 0 || turnOut > 0 {
		domain.EmitLLMUsage(ctx, domain.LLMCallUsage{
			Provider:           string(domain.LLMCodex),
			Model:              t.model,
			InputTokens:        turnIn,
			CacheReadTokens:    turnCached,
			CacheWriteTokens:   turnCacheWrite,
			OutputTokens:       turnOut,
			InputIncludesCache: true,
			DurationMS:         durationMS,
			TokensPerSec:       domain.TokenRate(turnOut, durationMS),
		})
	}

	return ToolTurnResult{
		EarlyExit:        earlyExit,
		InputTokens:      turnIn,
		CachedTokens:     turnCached,
		CacheWriteTokens: turnCacheWrite,
		OutputTokens:     turnOut,
		ReasoningTokens:  turnReasoning,
		DurationMS:       durationMS,
	}, turnErr
}

func parseTurnCompletedError(params json.RawMessage) error {
	if len(params) == 0 {
		return nil
	}
	var payload struct {
		Turn struct {
			Status string `json:"status"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		} `json:"turn"`
	}
	if json.Unmarshal(params, &payload) != nil {
		return nil
	}
	switch payload.Turn.Status {
	case "", "completed":
		return nil
	default:
		detail := payload.Turn.Status
		if payload.Turn.Error != nil && strings.TrimSpace(payload.Turn.Error.Message) != "" {
			detail += ": " + strings.TrimSpace(payload.Turn.Error.Message)
		}
		return fmt.Errorf("%w: turn %s", ErrCodexUnavailable, detail)
	}
}

func (t *Thread) replyToolCall(id json.RawMessage, success bool, text string) error {
	return t.proc.writeJSON(map[string]any{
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
func (t *Thread) Interrupt() error {
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed || !t.proc.alive() {
		return nil
	}
	return t.proc.notify("turn/interrupt", map[string]any{"threadId": t.threadID})
}

// Close ends this thread reference (leaving the pooled app-server process alive for reuse).
func (t *Thread) Close() error {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	t.proc.unregisterTurnSink(t.threadID)
	return nil
}
