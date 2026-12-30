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
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/ybbapp/mypeless/internal/agentcli"
	"github.com/ybbapp/mypeless/internal/domain"
)

var (
	// ErrCodexUnavailable indicates the codex binary is missing, unauthenticated, or failed to start.
	ErrCodexUnavailable = errors.New("codex app-server unavailable")
	// ErrCodexIsolationFailed indicates thread/start did not confirm isolated dynamic tools mode,
	// or a text-only turn unexpectedly received a tool call.
	ErrCodexIsolationFailed = errors.New("codex isolation verification failed")
	// ErrCodexThreadDirty indicates the thread has an unsettled or interrupted turn
	// and must not be reused for subsequent turn/start calls.
	ErrCodexThreadDirty = errors.New("codex thread dirty")
)

const (
	// Keep warm sessions sticky across continuous dictation: only rotate when
	// context grows very large (160k), turns hit a safety cap (512), the
	// session stays idle for 4 hours, or consecutive turns become persistently
	// slow once context is large (>= 64k tokens and >= 8s for 2 turns in a row).
	MaxSessionTurns             = 512
	MaxSessionInputTokens       = 160000
	MaxSessionIdleTTL           = 4 * time.Hour
	SlowLatencyInputTokens      = 64000
	SlowLatencyTurnThreshold    = 8 * time.Second
	SlowLatencyConsecutiveTurns = 2
	defaultCodexStartTimeout    = 3 * time.Second
	defaultCodexIdleClose       = MaxSessionIdleTTL + 15*time.Minute
	maxCodexStderrBytes         = 8 * 1024
	turnEventBufferSize         = 256
	turnInterruptCallTimeout    = 200 * time.Millisecond
	turnSettleGrace             = 200 * time.Millisecond
	earlyExitSettleGrace        = 500 * time.Millisecond
)

// TrackSlowTurn updates consecutiveSlowTurns for adaptive slow-latency rotation.
// Only turns whose context occupancy is at least minTokens and whose duration is
// at least threshold increment the streak. Any fast turn (< threshold) or
// small-context turn (< minTokens) immediately resets the streak to 0 so a
// single network hiccup never rotates the active agent session.
func TrackSlowTurn(consecutive int, contextTokens int64, duration time.Duration, minTokens int64, threshold time.Duration) int {
	if minTokens <= 0 {
		minTokens = SlowLatencyInputTokens
	}
	if threshold <= 0 {
		threshold = SlowLatencyTurnThreshold
	}
	if duration >= threshold && contextTokens >= minTokens {
		return consecutive + 1
	}
	return 0
}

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
	RotationReason        string
	BaseInstructions      string
	DeveloperInstructions string
	Tools                 []ToolSpec
	Model                 string // optional explicit model override; empty uses smart auto-selection
	ReasoningEffort       string // optional explicit reasoning effort override; empty uses smart auto-selection
}

// ModelOption describes one text-capable model returned by Codex model/list.
type ModelOption struct {
	ID                     string   `json:"id"`
	DisplayName            string   `json:"displayName,omitempty"`
	Description            string   `json:"description,omitempty"`
	DefaultReasoningEffort string   `json:"defaultReasoningEffort,omitempty"`
	SupportedEfforts       []string `json:"supportedEfforts,omitempty"`
	IsDefault              bool     `json:"isDefault,omitempty"`
	Hidden                 bool     `json:"hidden,omitempty"`
	InputModalities        []string `json:"inputModalities,omitempty"`
	OutputModalities       []string `json:"outputModalities,omitempty"`
}

// ModelCatalog summarizes the probed Codex model/list catalog and active selection.
type ModelCatalog struct {
	Models              []ModelOption `json:"models,omitempty"`
	SelectedModel       string        `json:"selectedModel,omitempty"`
	SelectedDisplayName string        `json:"selectedDisplayName,omitempty"`
	SelectedEffort      string        `json:"selectedEffort,omitempty"`
	AutoSelected        bool          `json:"autoSelected,omitempty"`
}

// TextTurnResult summarizes one streaming or non-streaming text-only turn.
type TextTurnResult struct {
	Text             string
	ContextTokens    int64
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
	Kind           string
	RawInput       string
	ContextSummary string
	SceneID        string
	AppName        string
	OutputText     func() string
	Input          string
	Images         []domain.ImageAttachment
	// RejectDirty refuses to dispatch turn/start if the thread was left dirty
	// by an earlier unsettled interrupt or early exit, returning ErrCodexThreadDirty.
	RejectDirty bool
	// EarlyExit, when returning true after a tool call response has been written,
	// triggers turn/interrupt and waits briefly for turn/completed and usage
	// without waiting for the trailing assistant confirmation token.
	EarlyExit func(tool string, respJSON json.RawMessage) bool
}

// ToolTurnResult summarizes one tool-calling turn.
type ToolTurnResult struct {
	CacheUnknown     bool
	EstimatedTokens  bool
	ContextTokens    int64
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

type codexReasoningEffort struct {
	ReasoningEffort string `json:"reasoningEffort"`
}

func (e *codexReasoningEffort) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		e.ReasoningEffort = s
		return nil
	}
	var obj struct {
		ReasoningEffort string `json:"reasoningEffort"`
	}
	if err := json.Unmarshal(data, &obj); err != nil {
		return err
	}
	e.ReasoningEffort = obj.ReasoningEffort
	return nil
}

type codexModelInfo struct {
	ID                        string                 `json:"id"`
	Model                     string                 `json:"model"`
	DisplayName               string                 `json:"displayName"`
	Description               string                 `json:"description"`
	IsDefault                 bool                   `json:"isDefault"`
	Hidden                    bool                   `json:"hidden"`
	DefaultReasoningEffort    string                 `json:"defaultReasoningEffort"`
	SupportedReasoningEfforts []codexReasoningEffort `json:"supportedReasoningEfforts"`
	InputModalities           []string               `json:"inputModalities"`
	OutputModalities          []string               `json:"outputModalities"`
	Modalities                []string               `json:"modalities"`
	Capabilities              map[string]any         `json:"capabilities"`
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
	models         []ModelOption
	catalog        ModelCatalog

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

	// MyGo embeds the packaged desktop version on both platforms.
	version := "dev"
	if mygo.App != nil {
		if packaged := strings.TrimSpace(mygo.App.Version()); packaged != "" {
			version = packaged
		}
	}

	// 1. initialize
	initResp, err := p.call(ctx, "initialize", map[string]any{
		"clientInfo": map[string]any{
			"name":    "mypeless",
			"title":   "Mypeless",
			"version": version,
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
		if tid == "" && len(p.turns) == 1 {
			for _, sink := range p.turns {
				target = sink
			}
		}
		p.turnsMu.RUnlock()
		if target != nil && target.onEvent != nil {
			target.onEvent(env)
		} else if env.Method == "item/tool/call" {
			// Unblock orphaned tool calls from previously abandoned/closed threads
			// without blocking the readLoop.
			reqID := append(json.RawMessage(nil), env.ID...)
			go func() {
				_ = p.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      reqID,
					"result": map[string]any{
						"success": false,
						"contentItems": []map[string]any{
							{
								"type": "inputText",
								"text": `{"ok":false,"error":"thread_closed"}`,
							},
						},
					},
				})
			}()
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
		if tid == "" && len(p.turns) == 1 {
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
		Snake    string `json:"thread_id"`
		ThreadID string `json:"threadId"`
	}
	if json.Unmarshal(raw, &peek) == nil {
		if peek.ThreadID == "" {
			return peek.Snake
		}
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

func (p *codexProcess) startCall(method string, params any) (string, <-chan rpcEnvelope, error) {
	id := p.nextID.Add(1)
	key := fmt.Sprintf("%d", id)
	ch := make(chan rpcEnvelope, 1)

	p.pendingMu.Lock()
	if p.closed.Load() {
		p.pendingMu.Unlock()
		return "", nil, ErrCodexUnavailable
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
		p.cancelCall(key)
		return "", nil, err
	}
	return key, ch, nil
}

func (p *codexProcess) cancelCall(key string) {
	if key == "" {
		return
	}
	p.pendingMu.Lock()
	delete(p.pending, key)
	p.pendingMu.Unlock()
}

func (p *codexProcess) call(ctx context.Context, method string, params any) (rpcEnvelope, error) {
	key, ch, err := p.startCall(method, params)
	if err != nil {
		return rpcEnvelope{}, err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return rpcEnvelope{}, ErrCodexUnavailable
		}
		return resp, nil
	case <-ctx.Done():
		p.cancelCall(key)
		return rpcEnvelope{}, ctx.Err()
	case <-p.done:
		return rpcEnvelope{}, ErrCodexUnavailable
	}
}

func (p *codexProcess) loadCatalog(ctx context.Context, preferredModel, preferredEffort string) (ModelCatalog, error) {
	resp, err := p.call(ctx, "model/list", map[string]any{"includeHidden": true})
	if err != nil {
		return ModelCatalog{}, err
	}
	if resp.Error != nil {
		return ModelCatalog{}, resp.Error
	}
	var decoded struct {
		Data []codexModelInfo `json:"data"`
	}
	if err := json.Unmarshal(resp.Result, &decoded); err != nil {
		return ModelCatalog{}, fmt.Errorf("decode model/list: %w", err)
	}
	options := filterTextModels(decoded.Data)
	cat := selectFromCatalog(options, preferredModel, preferredEffort)
	p.models = cat.Models
	p.catalog = cat
	return cat, nil
}

func filterTextModels(raw []codexModelInfo) []ModelOption {
	seen := make(map[string]bool, len(raw))
	out := make([]ModelOption, 0, len(raw))
	for _, m := range raw {
		if !isTextCapableModel(m) {
			continue
		}
		id := strings.TrimSpace(m.ID)
		if id == "" {
			id = strings.TrimSpace(m.Model)
		}
		key := strings.ToLower(id)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		efforts := make([]string, 0, len(m.SupportedReasoningEfforts))
		seenEff := make(map[string]bool, len(m.SupportedReasoningEfforts))
		for _, e := range m.SupportedReasoningEfforts {
			eff := normalizeEffort(e.ReasoningEffort)
			if eff != "" && !seenEff[eff] {
				seenEff[eff] = true
				efforts = append(efforts, eff)
			}
		}
		out = append(out, ModelOption{
			ID:                     id,
			DisplayName:            FormatModelDisplayName(id, m.DisplayName),
			Description:            strings.TrimSpace(m.Description),
			DefaultReasoningEffort: normalizeEffort(m.DefaultReasoningEffort),
			SupportedEfforts:       efforts,
			IsDefault:              m.IsDefault,
			Hidden:                 m.Hidden,
			InputModalities:        normalizeModalities(m.InputModalities),
			OutputModalities:       normalizeModalities(m.OutputModalities),
		})
	}
	return out
}

func normalizeModalities(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, m := range in {
		if s := strings.ToLower(strings.TrimSpace(m)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func containsFold(list []string, target string) bool {
	for _, item := range list {
		if strings.EqualFold(strings.TrimSpace(item), target) {
			return true
		}
	}
	return false
}

var nonTextSubstrings = []string{
	"text-embedding",
	"embedding",
	"embed-",
	"whisper",
	"transcribe",
	"text-to-speech",
	"dall-e",
	"dalle",
	"gpt-image",
	"imagen",
	"sora",
	"audio-preview",
	"gpt-audio",
	"audio-only",
	"image-gen",
	"video-gen",
	"moderation",
	"rerank",
}

func hasNonTextToken(id string) bool {
	low := strings.ToLower(strings.TrimSpace(id))
	for _, sub := range nonTextSubstrings {
		if strings.Contains(low, sub) {
			return true
		}
	}
	tokens := strings.FieldsFunc(low, func(r rune) bool {
		return r == '-' || r == '_' || r == '/' || r == '.' || r == ':' || r == ' '
	})
	for _, tok := range tokens {
		switch tok {
		case "tts", "asr", "whisper", "sora", "dalle", "imagen", "realtime", "embedding", "embeddings", "rerank", "moderation", "transcribe", "clip":
			return true
		}
	}
	return false
}

func isTextCapableModel(m codexModelInfo) bool {
	id := strings.TrimSpace(m.ID)
	if id == "" {
		id = strings.TrimSpace(m.Model)
	}
	if id == "" {
		return false
	}
	outMods := normalizeModalities(m.OutputModalities)
	allMods := normalizeModalities(m.Modalities)
	inMods := normalizeModalities(m.InputModalities)
	if len(outMods) > 0 {
		if !containsFold(outMods, "text") {
			return false
		}
	} else if len(allMods) > 0 {
		if !containsFold(allMods, "text") {
			return false
		}
	}
	if len(inMods) > 0 && !containsFold(inMods, "text") {
		return false
	}
	if len(m.Capabilities) > 0 {
		textCap, hasTextCap := m.Capabilities["text"].(bool)
		chatCap, hasChatCap := m.Capabilities["chat"].(bool)
		if hasTextCap && !textCap {
			return false
		}
		if !hasTextCap && hasChatCap && !chatCap {
			return false
		}
	}
	if hasNonTextToken(id) {
		return false
	}
	if m.Model != "" && m.Model != id && hasNonTextToken(m.Model) {
		return false
	}
	return true
}

// FormatModelDisplayName returns a clean human-readable label for a Codex model ID.
func FormatModelDisplayName(id, displayName string) string {
	return domain.FormatModelDisplayName(id, displayName)
}

func scoreModelOption(m ModelOption) int {
	low := strings.ToLower(strings.TrimSpace(m.ID))
	base := low
	if idx := strings.LastIndexByte(base, '/'); idx >= 0 {
		base = base[idx+1:]
	}
	score := 100
	switch {
	case base == "gpt-6-luna" || strings.HasPrefix(base, "gpt-6-luna-"):
		score = 1200
	case strings.Contains(base, "luna") && strings.Contains(base, "gpt-6"):
		score = 1100
	case strings.Contains(base, "luna"):
		score = 1000
		if strings.Contains(base, "mini") || strings.Contains(base, "flash") || strings.Contains(base, "fast") {
			score += 50
		}
	case strings.HasPrefix(base, "gpt-6") && (strings.Contains(base, "mini") || strings.Contains(base, "nano") || strings.Contains(base, "flash")):
		score = 880
	case strings.HasPrefix(base, "gpt-5") && (strings.Contains(base, "mini") || strings.Contains(base, "nano") || strings.Contains(base, "flash")):
		score = 850
	case strings.HasPrefix(base, "gpt-6"):
		score = 800
		if strings.Contains(base, "pro") || strings.Contains(base, "heavy") {
			score -= 80
		}
	case strings.HasPrefix(base, "gpt-5"):
		score = 760
		if strings.Contains(base, "pro") || strings.Contains(base, "heavy") {
			score -= 80
		} else if strings.Contains(base, "codex") {
			score -= 30
		}
	case strings.Contains(base, "astra") || strings.Contains(base, "haiku") || strings.Contains(base, "flash"):
		score = 720
	case strings.Contains(base, "sonnet") || strings.HasPrefix(base, "gpt-4.1-mini") || strings.HasPrefix(base, "gpt-4o-mini"):
		score = 680
	case strings.HasPrefix(base, "gpt-4.1") || strings.HasPrefix(base, "gpt-4o"):
		score = 640
	case m.IsDefault:
		score = 500
	default:
		if !m.Hidden {
			score = 120
		}
	}
	if m.IsDefault && score < 1200 {
		score += 10
	}
	if !m.Hidden && score < 1000 {
		score += 5
	}
	return score
}

func normalizeEffort(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

func selectEffort(m ModelOption, preferredEffort string) string {
	pref := normalizeEffort(preferredEffort)
	if pref != "" && pref != "auto" {
		if len(m.SupportedEfforts) == 0 || slices.Contains(m.SupportedEfforts, pref) {
			return pref
		}
	}
	return pickLowestEffort(m.SupportedEfforts, m.DefaultReasoningEffort)
}

func selectFromCatalog(models []ModelOption, preferredModel, preferredEffort string) ModelCatalog {
	prefModel := strings.TrimSpace(preferredModel)
	if strings.EqualFold(prefModel, string(domain.LLMCodex)) {
		prefModel = ""
	}
	prefEffort := normalizeEffort(preferredEffort)
	if prefEffort == "auto" {
		prefEffort = ""
	}
	if len(models) == 0 {
		if prefModel == "" {
			return ModelCatalog{}
		}
		return ModelCatalog{
			SelectedModel:       prefModel,
			SelectedDisplayName: FormatModelDisplayName(prefModel, ""),
			SelectedEffort:      prefEffort,
			AutoSelected:        false,
		}
	}

	sorted := slices.Clone(models)
	slices.SortStableFunc(sorted, func(a, b ModelOption) int {
		sa, sb := scoreModelOption(a), scoreModelOption(b)
		if sa != sb {
			return sb - sa
		}
		if a.Hidden != b.Hidden {
			if !a.Hidden {
				return -1
			}
			return 1
		}
		if a.IsDefault != b.IsDefault {
			if a.IsDefault {
				return -1
			}
			return 1
		}
		return 0
	})

	if prefModel != "" {
		for _, m := range sorted {
			if strings.EqualFold(m.ID, prefModel) {
				return ModelCatalog{
					Models:              sorted,
					SelectedModel:       m.ID,
					SelectedDisplayName: m.DisplayName,
					SelectedEffort:      selectEffort(m, prefEffort),
					AutoSelected:        false,
				}
			}
		}
	}

	chosen := sorted[0]
	return ModelCatalog{
		Models:              sorted,
		SelectedModel:       chosen.ID,
		SelectedDisplayName: chosen.DisplayName,
		SelectedEffort:      selectEffort(chosen, prefEffort),
		AutoSelected:        true,
	}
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
	if fallback != "" && slices.Contains(supported, fallback) {
		return fallback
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

	mu          sync.Mutex
	proc        *codexProcess
	starting    chan struct{}
	lastUsed    time.Time
	idleTimer   *time.Timer
	activeCalls int
	closed      bool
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
	cat, err := pool.ProbeCatalog(ctx)
	if err != nil {
		return "", err
	}
	return cat.SelectedModel, nil
}

// ProbeCatalog ensures the persistent subprocess is initialized and returns the
// filtered text-capable model catalog plus smart auto-selection metadata without
// starting an inference turn.
func (pool *CodexPool) ProbeCatalog(ctx context.Context) (ModelCatalog, error) {
	return pool.ProbeCatalogWith(ctx, "", "")
}

// ProbeCatalogWith evaluates model and effort selection against optional explicit
// overrides using the probed text-capable model catalog.
func (pool *CodexPool) ProbeCatalogWith(ctx context.Context, preferredModel, preferredEffort string) (ModelCatalog, error) {
	defer pool.beginCall()()
	proc, err := pool.ensureProcess(ctx)
	if err != nil {
		return ModelCatalog{}, err
	}
	prefModel := strings.TrimSpace(preferredModel)
	if prefModel == "" {
		prefModel = strings.TrimSpace(pool.cfg.PreferredModel)
	}
	return selectFromCatalog(proc.models, prefModel, preferredEffort), nil
}

// OpenThread ensures the persistent process is running and opens a new
// isolated ephemeral thread for init. If isolation verification fails, the
// subprocess is immediately terminated and ErrCodexIsolationFailed is returned.
func (pool *CodexPool) OpenThread(ctx context.Context, init ThreadInit) (*Thread, error) {
	defer pool.beginCall()()
	proc, err := pool.ensureProcess(ctx)
	if err != nil {
		return nil, err
	}

	prefModel := strings.TrimSpace(init.Model)
	if prefModel == "" {
		prefModel = strings.TrimSpace(pool.cfg.PreferredModel)
	}
	selection := selectFromCatalog(proc.models, prefModel, init.ReasoningEffort)
	selectedModel := selection.SelectedModel
	selectedEffort := selection.SelectedEffort
	if selectedModel == "" {
		selectedModel = proc.selectedModel
	}
	if selectedEffort == "" {
		selectedEffort = proc.selectedEffort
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
	if selectedModel != "" {
		params["model"] = selectedModel
	}

	resp, err := proc.call(startCtx, "thread/start", params)
	if err != nil {
		return nil, wrapCodexErr(err, proc.stderr.String())
	}
	if resp.Error != nil {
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
		model = selectedModel
	}

	return &Thread{
		sequence:         threadSequence.Add(1),
		rotationReason:   init.RotationReason,
		pool:             pool,
		proc:             proc,
		threadID:         result.Thread.ID,
		model:            model,
		effort:           selectedEffort,
		initPromptTokens: EstimateInitTokens(init.BaseInstructions, init.DeveloperInstructions, tools),
	}, nil
}

// Warmup initializes the app-server without opening a thread or starting a turn.
func (pool *CodexPool) Warmup(ctx context.Context) error {
	defer pool.beginCall()()
	_, err := pool.ensureProcess(ctx)
	return err
}

func (pool *CodexPool) ensureProcess(ctx context.Context) (*codexProcess, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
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
		if pending := pool.starting; pending != nil {
			pool.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-pending:
				continue
			}
		}
		pool.starting = make(chan struct{})
		pool.mu.Unlock()
		defer func() {
			pool.mu.Lock()
			close(pool.starting)
			pool.starting = nil
			pool.mu.Unlock()
		}()
		return pool.startProcess(ctx)
	}
}

func (pool *CodexPool) startProcess(ctx context.Context) (*codexProcess, error) {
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

	cat, err := proc.loadCatalog(startCtx, pool.cfg.PreferredModel, "")
	if err != nil {
		_ = proc.close()
		return nil, wrapCodexErr(err, proc.stderr.String())
	}
	proc.selectedModel = cat.SelectedModel
	proc.selectedEffort = cat.SelectedEffort

	pool.mu.Lock()
	if pool.closed {
		pool.mu.Unlock()
		_ = proc.close()
		return nil, ErrCodexUnavailable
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

func (pool *CodexPool) beginCall() func() {
	pool.mu.Lock()
	pool.activeCalls++
	pool.lastUsed = time.Now()
	pool.mu.Unlock()
	return func() {
		pool.mu.Lock()
		defer pool.mu.Unlock()
		pool.activeCalls--
		pool.lastUsed = time.Now()
		if !pool.closed && pool.activeCalls == 0 {
			pool.resetIdleTimerLocked()
		}
	}
}

func (pool *CodexPool) resetIdleTimerLocked() {
	if pool.idleTimer != nil {
		pool.idleTimer.Stop()
	}
	idle := pool.cfg.idleTimeout()
	pool.idleTimer = time.AfterFunc(idle, func() {
		pool.mu.Lock()
		proc := pool.proc
		if pool.activeCalls == 0 && proc != nil && time.Since(pool.lastUsed) >= idle {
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
	sequence          uint64
	turnNumber        int
	historyStore      domain.HarnessHistoryStore
	historyWrites     sync.WaitGroup
	rotationReason    string
	pool              *CodexPool
	proc              *codexProcess
	threadID          string
	model             string
	effort            string
	prevTotal         codexTokenCounts
	usageGap          bool
	initPromptTokens  int64
	lastContextTokens int64

	mu                 sync.Mutex
	closed             bool
	startingTurn       bool
	turnActive         bool
	activeTurnID       string
	interruptSentFor   string
	interruptRequested bool
	turnSettled        chan struct{}
	turnExited         chan struct{}
	dirty              bool
}

// ID returns the thread identifier assigned by thread/start.
func (t *Thread) ID() string { return t.threadID }

// Model returns the active model reported by thread/start or model/list.
func (t *Thread) Model() string { return t.model }

// Effort returns the automatically selected lowest reasoning effort.
func (t *Thread) Effort() string { return t.effort }

// Dirty reports whether the thread has an unsettled, interrupted, or currently
// active turn and should not be reused for another turn/start.
func (t *Thread) Dirty() bool {
	if t == nil {
		return true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.dirty || t.turnActive || t.startingTurn
}

// Healthy reports whether the thread is open, backed by a live subprocess,
// and free of any unsettled or dirty turn state.
func (t *Thread) Healthy() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return !t.closed && !t.dirty && !t.turnActive && !t.startingTurn && t.proc != nil && t.proc.alive()
}

func (t *Thread) markDirty() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.dirty = true
	t.mu.Unlock()
}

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
func (t *Thread) RunTextTurn(ctx context.Context, prompt string, onDelta func(string)) (result TextTurnResult, runErr error) {
	t.mu.Lock()
	if t.closed || t.proc == nil || !t.proc.alive() {
		t.mu.Unlock()
		return TextTurnResult{}, ErrCodexUnavailable
	}
	if t.dirty || t.turnActive || t.startingTurn {
		t.mu.Unlock()
		return TextTurnResult{}, ErrCodexThreadDirty
	}
	defer t.pool.beginCall()()
	history := t.beginHistoryLocked(ctx)
	usage := turnUsage{baseline: t.prevTotal, gap: t.usageGap}
	turnSettled := make(chan struct{})
	turnExited := make(chan struct{})
	t.startingTurn = true
	t.interruptRequested = false
	t.interruptSentFor = ""
	t.turnSettled = turnSettled
	t.turnExited = turnExited
	t.mu.Unlock()

	defer func() { history.finish(usage, prompt, result.Text, false, runErr) }()
	var finishOnce sync.Once
	finishTurn := func(settled, markDirty bool) {
		finishOnce.Do(func() {
			t.mu.Lock()
			t.startingTurn = false
			t.turnActive = false
			t.activeTurnID = ""
			t.interruptRequested = false
			t.interruptSentFor = ""
			if markDirty {
				t.dirty = true
			}
			if t.turnSettled == turnSettled {
				t.turnSettled = nil
			}
			if t.turnExited == turnExited {
				t.turnExited = nil
			}
			t.mu.Unlock()
			if settled {
				close(turnSettled)
			}
			close(turnExited)
		})
	}
	defer finishTurn(false, true)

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
			finishTurn(false, true)
			return TextTurnResult{DurationMS: time.Since(startedAt).Milliseconds()}, err
		}
		finishTurn(false, true)
		return TextTurnResult{DurationMS: time.Since(startedAt).Milliseconds()}, wrapCodexErr(err, t.proc.stderr.String())
	}
	if turnResp.Error != nil {
		finishTurn(false, false)
		return TextTurnResult{DurationMS: time.Since(startedAt).Milliseconds()}, wrapCodexErr(turnResp.Error, t.proc.stderr.String())
	}

	var text strings.Builder
	var ttftMS int64
	turnID := eventTurnID(turnResp.Result)
	t.mu.Lock()
	t.startingTurn = false
	t.turnActive = true
	t.activeTurnID = turnID
	preInterrupted := t.interruptRequested
	t.mu.Unlock()

	if preInterrupted {
		settled := t.interruptAndDrain(events, turnID, &usage, false)
		finishTurn(settled, !settled)
		retErr := ctx.Err()
		if retErr == nil {
			retErr = context.Canceled
		}
		return TextTurnResult{
			Text:       text.String(),
			DurationMS: time.Since(startedAt).Milliseconds(),
			TTFTMS:     ttftMS,
		}, retErr
	}

	var turnErr error
	turnCompleted := false

loop:
	for {
		select {
		case <-ctx.Done():
			settled := t.interruptAndDrain(events, turnID, &usage, false)
			finishTurn(settled, !settled)
			return TextTurnResult{
				Text:       text.String(),
				DurationMS: time.Since(startedAt).Milliseconds(),
				TTFTMS:     ttftMS,
			}, ctx.Err()
		case <-t.proc.done:
			finishTurn(false, true)
			return TextTurnResult{
				Text:       text.String(),
				DurationMS: time.Since(startedAt).Milliseconds(),
				TTFTMS:     ttftMS,
			}, ErrCodexUnavailable
		case env := <-events:
			if id := eventTurnID(env.Params); id != "" {
				if turnID == "" {
					turnID = id
					t.mu.Lock()
					if t.turnActive && t.activeTurnID == "" {
						t.activeTurnID = turnID
					}
					t.mu.Unlock()
				} else if id != turnID {
					if env.Method == "thread/tokenUsage/updated" && usage.gap {
						usage.reconcile(env.Params)
					}
					continue
				}
			}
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
				_ = t.interruptAndDrain(events, turnID, &usage, false)
				finishTurn(false, true)
				turnErr = fmt.Errorf("%w: unexpected item/tool/call in text-only turn", ErrCodexIsolationFailed)
				break loop

			case "thread/tokenUsage/updated":
				usage.update(env.Params)
			case "turn/completed":
				turnErr = parseTurnCompletedError(env.Params)
				turnCompleted = true
				break loop
			}
		}
	}

	finishTurn(turnCompleted, !turnCompleted)

	durationMS := time.Since(startedAt).Milliseconds()
	counts := usage.delta
	turnIn, turnCached, turnCacheWrite := counts.InputTokens, counts.CachedInputTokens, counts.CacheWriteInputTokens
	turnOut, turnReasoning := counts.OutputTokens, counts.ReasoningOutputTokens
	t.mu.Lock()
	t.prevTotal, t.usageGap = usage.baseline, !usage.seen || usage.gap
	if ctxTok := usage.contextTokens(); usage.seen && ctxTok > 0 {
		t.lastContextTokens = ctxTok
	}
	t.mu.Unlock()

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
		ContextTokens:    usage.contextTokens(),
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
func (t *Thread) RunToolTurn(ctx context.Context, opts ToolTurnOptions, onTool ToolCallHandler) (result ToolTurnResult, runErr error) {
	t.mu.Lock()
	if t.closed || t.proc == nil || !t.proc.alive() {
		t.mu.Unlock()
		return ToolTurnResult{}, ErrCodexUnavailable
	}
	if opts.RejectDirty && (t.dirty || t.turnActive || t.startingTurn) {
		t.mu.Unlock()
		return ToolTurnResult{}, ErrCodexThreadDirty
	}
	if t.turnActive || t.startingTurn {
		t.dirty = true
		t.mu.Unlock()
		return ToolTurnResult{}, ErrCodexThreadDirty
	}
	defer t.pool.beginCall()()
	history := t.beginHistoryLocked(ctx)
	usage := turnUsage{baseline: t.prevTotal, gap: t.usageGap}
	turnSettled := make(chan struct{})
	turnExited := make(chan struct{})
	t.startingTurn = true
	t.interruptRequested = false
	t.interruptSentFor = ""
	t.turnSettled = turnSettled
	t.turnExited = turnExited
	t.mu.Unlock()

	defer func() {
		if opts.AppName != "" {
			history.turn.AppName = opts.AppName
		}
		history.turn.Kind = opts.Kind
		history.turn.RawInput = opts.RawInput
		history.turn.ContextSummary = opts.ContextSummary
		history.turn.SceneID = opts.SceneID
		var output string
		if history.observer.store != nil && opts.OutputText != nil {
			output = opts.OutputText()
		}
		history.finish(usage, opts.Input, output, result.EarlyExit, runErr)
	}()
	var finishOnce sync.Once
	finishTurn := func(settled, markDirty bool) {
		finishOnce.Do(func() {
			t.mu.Lock()
			t.startingTurn = false
			t.turnActive = false
			t.activeTurnID = ""
			t.interruptRequested = false
			t.interruptSentFor = ""
			if markDirty {
				t.dirty = true
			}
			if t.turnSettled == turnSettled {
				t.turnSettled = nil
			}
			if t.turnExited == turnExited {
				t.turnExited = nil
			}
			t.mu.Unlock()
			if settled {
				close(turnSettled)
			}
			close(turnExited)
		})
	}
	defer finishTurn(false, true)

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
			}
		},
	})
	defer t.proc.unregisterTurnSink(t.threadID)

	inputText := opts.Input
	if len(opts.Images) > 0 {
		if dir, paths, err := writeCodexVisualTempImages(opts.Images); err == nil {
			defer os.RemoveAll(dir)
			inputText += "\nAttached screen captures:\n" + strings.Join(paths, "\n")
		}
	}
	params := map[string]any{
		"threadId": t.threadID,
		"input": []map[string]any{
			{
				"type":          "text",
				"text":          inputText,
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
			finishTurn(false, true)
			return ToolTurnResult{DurationMS: time.Since(startedAt).Milliseconds()}, err
		}
		finishTurn(false, true)
		return ToolTurnResult{DurationMS: time.Since(startedAt).Milliseconds()}, wrapCodexErr(err, t.proc.stderr.String())
	}
	if turnResp.Error != nil {
		finishTurn(false, false)
		return ToolTurnResult{DurationMS: time.Since(startedAt).Milliseconds()}, wrapCodexErr(turnResp.Error, t.proc.stderr.String())
	}

	turnID := eventTurnID(turnResp.Result)
	t.mu.Lock()
	t.startingTurn = false
	t.turnActive = true
	t.activeTurnID = turnID
	preInterrupted := t.interruptRequested
	t.mu.Unlock()

	if preInterrupted {
		settled := t.interruptAndDrain(events, turnID, &usage, false)
		finishTurn(settled, !settled)
		retErr := ctx.Err()
		if retErr == nil {
			retErr = context.Canceled
		}
		return ToolTurnResult{DurationMS: time.Since(startedAt).Milliseconds()}, retErr
	}

	earlyExit := false
	turnCompleted := false
	var turnErr error
	var toolEstTokens int64

loop:
	for {
		select {
		case <-ctx.Done():
			settled := t.interruptAndDrain(events, turnID, &usage, false)
			finishTurn(settled, !settled)
			return ToolTurnResult{DurationMS: time.Since(startedAt).Milliseconds()}, ctx.Err()
		case <-t.proc.done:
			finishTurn(false, true)
			return ToolTurnResult{DurationMS: time.Since(startedAt).Milliseconds()}, ErrCodexUnavailable
		case env := <-events:
			if id := eventTurnID(env.Params); id != "" {
				if turnID == "" {
					turnID = id
					t.mu.Lock()
					if t.turnActive && t.activeTurnID == "" {
						t.activeTurnID = turnID
					}
					t.mu.Unlock()
				} else if id != turnID {
					if env.Method == "thread/tokenUsage/updated" && usage.gap {
						usage.reconcile(env.Params)
					}
					continue
				}
			}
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
				history.tool(callParams.Tool, callParams.Arguments, respJSON, ok)
				toolEstTokens += EstimateToolCallTokens(callParams.Tool, callParams.Arguments, respJSON)
				_ = t.replyToolCall(env.ID, ok, string(respJSON))

				if opts.EarlyExit != nil && opts.EarlyExit(callParams.Tool, respJSON) {
					earlyExit = true
					turnCompleted = t.interruptAndDrain(events, turnID, &usage, true)
					break loop
				}

			case "thread/tokenUsage/updated":
				usage.update(env.Params)
			case "turn/completed":
				turnErr = parseTurnCompletedError(env.Params)
				turnCompleted = true
				break loop
			}
		}
	}

	finishTurn(turnCompleted, !turnCompleted)

	durationMS := time.Since(startedAt).Milliseconds()
	counts := usage.delta
	turnIn, turnCached, turnCacheWrite := counts.InputTokens, counts.CachedInputTokens, counts.CacheWriteInputTokens
	turnOut, turnReasoning := counts.OutputTokens, counts.ReasoningOutputTokens
	ctxTokens := usage.contextTokens()
	realUsage := usage.seen && (turnIn > 0 || ctxTokens > 0)
	estimatedTokens := false
	t.mu.Lock()
	t.prevTotal, t.usageGap = usage.baseline, !usage.seen || usage.gap
	if realUsage {
		if ctxTokens > 0 {
			t.lastContextTokens = ctxTokens
		} else {
			t.lastContextTokens = turnIn
		}
	} else if earlyExit && turnIn == 0 && ctxTokens == 0 {
		base := t.lastContextTokens
		if base <= 0 {
			base = t.initPromptTokens
		}
		est := base + EstimateTurnTokens(opts.Input, toolEstTokens)
		t.lastContextTokens = est
		ctxTokens = est
		turnIn = est
		usage.estimatedInput = est
		usage.cacheUnknown = true
		estimatedTokens = true
	}
	t.mu.Unlock()

	if realUsage && (counts.InputTokens > 0 || counts.OutputTokens > 0) {
		domain.EmitLLMUsage(ctx, domain.LLMCallUsage{
			Provider:           string(domain.LLMCodex),
			Model:              t.model,
			InputTokens:        counts.InputTokens,
			CacheReadTokens:    turnCached,
			CacheWriteTokens:   turnCacheWrite,
			OutputTokens:       turnOut,
			InputIncludesCache: true,
			DurationMS:         durationMS,
			TokensPerSec:       domain.TokenRate(turnOut, durationMS),
		})
	}

	return ToolTurnResult{
		CacheUnknown:     usage.cacheUnknown,
		EstimatedTokens:  estimatedTokens,
		EarlyExit:        earlyExit,
		ContextTokens:    ctxTokens,
		InputTokens:      turnIn,
		CachedTokens:     turnCached,
		CacheWriteTokens: turnCacheWrite,
		OutputTokens:     turnOut,
		ReasoningTokens:  turnReasoning,
		DurationMS:       durationMS,
	}, turnErr
}

// sendInterruptRequest issues at most one JSON-RPC turn/interrupt request
// carrying both threadId and turnId (required by codex app-server TurnInterruptParams).
func (t *Thread) sendInterruptRequest(turnID string) (string, <-chan rpcEnvelope, bool, error) {
	t.mu.Lock()
	if t.closed || t.proc == nil || !t.proc.alive() {
		t.mu.Unlock()
		return "", nil, false, nil
	}
	if turnID == "" {
		turnID = t.activeTurnID
	}
	if turnID == "" {
		if t.startingTurn {
			t.interruptRequested = true
			t.dirty = true
		}
		t.mu.Unlock()
		return "", nil, false, nil
	}
	if t.interruptSentFor == turnID {
		t.mu.Unlock()
		return "", nil, false, nil
	}
	t.interruptSentFor = turnID
	t.mu.Unlock()

	key, respCh, err := t.proc.startCall("turn/interrupt", map[string]any{
		"threadId": t.threadID,
		"turnId":   turnID,
	})
	if err != nil {
		return "", nil, true, err
	}
	return key, respCh, true, nil
}

// interruptAndDrain sends turn/interrupt (if not already sent for turnID) and
// drains events up to turnSettleGrace waiting for turn/completed. It returns
// true only when turn/completed for this turn is explicitly observed.
func (t *Thread) interruptAndDrain(events <-chan rpcEnvelope, turnID string, usage *turnUsage, collectUsage bool) bool {
	key, respCh, _, sendErr := t.sendInterruptRequest(turnID)
	if key != "" {
		defer t.proc.cancelCall(key)
	}
	if sendErr != nil {
		return false
	}

	grace := turnSettleGrace
	if collectUsage {
		grace = earlyExitSettleGrace
	}
	timer := time.NewTimer(grace)
	defer timer.Stop()

	for {
		select {
		case <-t.proc.done:
			return false
		case <-timer.C:
			return false
		case _, ok := <-respCh:
			respCh = nil
			if !ok {
				return false
			}
		case env := <-events:
			if id := eventTurnID(env.Params); id != "" && turnID != "" && id != turnID {
				if collectUsage && usage != nil && env.Method == "thread/tokenUsage/updated" && usage.gap {
					usage.reconcile(env.Params)
				}
				continue
			}
			switch env.Method {
			case "item/tool/call":
				_ = t.replyToolCall(env.ID, false, `{"ok":false,"error":"turn_interrupted"}`)
			case "thread/tokenUsage/updated":
				if collectUsage && usage != nil {
					usage.update(env.Params)
				}
			case "turn/completed":
				// Drain any already-buffered usage event for this turn without blocking.
				if collectUsage && usage != nil && !usage.seen {
				drainBuffered:
					for {
						select {
						case extra := <-events:
							if extra.Method != "thread/tokenUsage/updated" {
								continue
							}
							if id := eventTurnID(extra.Params); id != "" && turnID != "" && id != turnID {
								continue
							}
							usage.update(extra.Params)
							if usage.seen {
								break drainBuffered
							}
						default:
							break drainBuffered
						}
					}
				}
				return true
			}
		}
	}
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

// Interrupt sends a turn/interrupt JSON-RPC request carrying threadId and the
// active turnId, then waits up to turnSettleGrace for the turn to settle.
// If no turn is active, Interrupt is a no-op. If the turn fails to settle
// within the grace window, the thread is marked dirty.
func (t *Thread) Interrupt() error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	if t.closed || t.proc == nil || !t.proc.alive() {
		t.mu.Unlock()
		return nil
	}
	if !t.turnActive && !t.startingTurn {
		t.mu.Unlock()
		return nil
	}
	turnID := t.activeTurnID
	settled := t.turnSettled
	exited := t.turnExited
	if turnID == "" {
		t.interruptRequested = true
		t.dirty = true
		t.mu.Unlock()
		return nil
	}
	t.mu.Unlock()

	key, respCh, _, sendErr := t.sendInterruptRequest(turnID)
	if key != "" {
		defer t.proc.cancelCall(key)
	}
	if sendErr != nil {
		t.markDirty()
		return sendErr
	}

	callTimer := time.NewTimer(turnInterruptCallTimeout)
	defer callTimer.Stop()
	settleTimer := time.NewTimer(turnSettleGrace)
	defer settleTimer.Stop()

	var callErr error
	for {
		select {
		case <-settled:
			return callErr
		case <-exited:
			return callErr
		case <-t.proc.done:
			t.markDirty()
			return ErrCodexUnavailable
		case resp, ok := <-respCh:
			respCh = nil
			if !ok {
				t.markDirty()
				return ErrCodexUnavailable
			}
			if resp.Error != nil {
				callErr = resp.Error
			}
			if settled == nil && exited == nil {
				return callErr
			}
		case <-callTimer.C:
			if respCh != nil {
				t.proc.cancelCall(key)
				key = ""
				respCh = nil
			}
			if settled == nil && exited == nil {
				t.markDirty()
				return callErr
			}
		case <-settleTimer.C:
			t.markDirty()
			return callErr
		}
	}
}

// Close ends this thread reference (leaving the pooled app-server process alive for reuse).
func (t *Thread) Close() error {
	t.mu.Lock()
	if !t.closed && t.historyStore != nil {
		go t.endHistory(t.historyStore, time.Now())
	}
	t.closed = true
	t.mu.Unlock()
	t.proc.unregisterTurnSink(t.threadID)
	return nil
}

func writeCodexVisualTempImages(images []domain.ImageAttachment) (string, []string, error) {
	dir, err := os.MkdirTemp("", "mypeless-canvas-visual-*")
	if err != nil {
		return "", nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, err
	}
	paths := make([]string, 0, len(images))
	for i, img := range images {
		if len(img.Data) == 0 {
			continue
		}
		ext := ".jpg"
		if strings.Contains(strings.ToLower(img.MIME), "png") {
			ext = ".png"
		}
		name := filepath.Join(dir, fmt.Sprintf("image-%d%s", i+1, ext))
		if err := os.WriteFile(name, img.Data, 0o600); err != nil {
			continue
		}
		paths = append(paths, name)
	}
	if len(paths) == 0 {
		_ = os.RemoveAll(dir)
		return "", nil, errors.New("no valid image files written")
	}
	return dir, paths, nil
}
