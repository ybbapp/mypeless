package llm

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/scenes"
)

var _ domain.StreamingLLMClient = (*CodexClient)(nil)

type codexWarmKey struct {
	instructionsHash [32]byte
	model            string
	effort           string
}

func makeCodexWarmKey(baseInstructions, model, effort string) codexWarmKey {
	return codexWarmKey{
		instructionsHash: sha256.Sum256([]byte(baseInstructions)),
		model:            model,
		effort:           effort,
	}
}

type codexWarmEntry struct {
	key                  codexWarmKey
	thread               *codexrpc.Thread
	turns                int
	lastInputTokens      int64
	lastUsedAt           time.Time
	consecutiveSlowTurns int
}

// CodexClient implements domain.StreamingLLMClient over a shared codexrpc.CodexPool.
// Polish turns reuse a single persistent warm thread keyed by
// (sha256(baseInstructions), model, effort) with dynamicTools=[] and strict
// isolation verification, rotating only on config/key change, error/dirty
// thread, manual reset, 160k token / 512 turn / 4h idle limits, or consecutive
// slow large-context turns (slow_latency). Translate, Complete, and
// TestConnection always run on isolated one-shot threads so they never pollute
// or evict the active Polish thread.
type CodexClient struct {
	pool            *codexrpc.CodexPool
	now             func() time.Time
	warmTTL         time.Duration
	maxTurns        int
	maxInputTokens  int64
	slowMinTokens   int64
	slowThreshold   time.Duration
	slowConsecutive int

	warmMu             sync.Mutex
	warm               *codexWarmEntry
	warmGen            uint64
	nextRotationReason string
	closed             bool
}

// NewCodexClient constructs a CodexClient backed by the shared CodexPool.
func NewCodexClient(pool *codexrpc.CodexPool) *CodexClient {
	return &CodexClient{pool: pool}
}

// Warmup starts the Harness process without opening a conversation.
func (c *CodexClient) Warmup(ctx context.Context) error {
	if c == nil || c.pool == nil {
		return codexrpc.ErrCodexUnavailable
	}
	return c.pool.Warmup(ctx)
}

func (c *CodexClient) clock() time.Time {
	if c != nil && c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *CodexClient) ttl() time.Duration {
	if c != nil && c.warmTTL > 0 {
		return c.warmTTL
	}
	return codexrpc.MaxSessionIdleTTL
}

func (c *CodexClient) maxTurnsLimit() int {
	if c != nil && c.maxTurns > 0 {
		return c.maxTurns
	}
	return codexrpc.MaxSessionTurns
}

func (c *CodexClient) maxInputTokensLimit() int64 {
	if c != nil && c.maxInputTokens > 0 {
		return c.maxInputTokens
	}
	return codexrpc.MaxSessionInputTokens
}

func (c *CodexClient) slowMinTokensLimit() int64 {
	if c != nil && c.slowMinTokens > 0 {
		return c.slowMinTokens
	}
	return codexrpc.SlowLatencyInputTokens
}

func (c *CodexClient) slowThresholdLimit() time.Duration {
	if c != nil && c.slowThreshold > 0 {
		return c.slowThreshold
	}
	return codexrpc.SlowLatencyTurnThreshold
}

func (c *CodexClient) slowConsecutiveLimit() int {
	if c != nil && c.slowConsecutive > 0 {
		return c.slowConsecutive
	}
	return codexrpc.SlowLatencyConsecutiveTurns
}

// ThreadID returns the active reusable Polish thread ID, or "" if none is cached.
func (c *CodexClient) ThreadID() string {
	if c == nil {
		return ""
	}
	c.warmMu.Lock()
	defer c.warmMu.Unlock()
	if c.warm == nil || c.warm.thread == nil {
		return ""
	}
	return c.warm.thread.ID()
}

// ResetSession closes any cached reusable Polish thread so the next Polish
// turn opens a fresh thread recorded with manual_reset.
func (c *CodexClient) ResetSession() {
	if c == nil {
		return
	}
	c.warmMu.Lock()
	c.warmGen++
	var thread *codexrpc.Thread
	if c.warm != nil {
		thread = c.warm.thread
		c.warm = nil
	}
	if !c.closed {
		c.nextRotationReason = "manual_reset"
	}
	c.warmMu.Unlock()
	if thread != nil {
		_ = thread.Close()
	}
}

// Close closes any cached persistent Polish thread and marks the client closed.
func (c *CodexClient) Close() error {
	if c == nil {
		return nil
	}
	c.warmMu.Lock()
	c.closed = true
	c.warmGen++
	var thread *codexrpc.Thread
	if c.warm != nil {
		thread = c.warm.thread
		c.warm = nil
	}
	c.warmMu.Unlock()

	if thread != nil {
		_ = thread.Close()
	}
	return nil
}

func (c *CodexClient) checkoutWarmThread(key codexWarmKey) (*codexWarmEntry, uint64, string) {
	c.warmMu.Lock()
	gen := c.warmGen
	entry := c.warm
	if c.closed || entry == nil {
		reason := c.nextRotationReason
		c.nextRotationReason = ""
		if reason == "" {
			reason = "cold_start"
		}
		c.warmMu.Unlock()
		return nil, gen, reason
	}
	c.warm = nil
	now := c.clock()
	reason := ""
	switch {
	case entry.thread == nil || !entry.thread.Healthy():
		reason = "error_recovery"
	case entry.key != key:
		reason = "config_changed"
	case !entry.lastUsedAt.IsZero() && now.Sub(entry.lastUsedAt) >= c.ttl():
		reason = "idle_expired"
	case entry.turns >= c.maxTurnsLimit():
		reason = "turn_limit"
	case entry.lastInputTokens >= c.maxInputTokensLimit():
		reason = "token_limit"
	case entry.consecutiveSlowTurns >= c.slowConsecutiveLimit() && entry.lastInputTokens >= c.slowMinTokensLimit():
		reason = "slow_latency"
	}
	c.nextRotationReason = ""
	c.warmMu.Unlock()

	if reason != "" {
		if entry.thread != nil {
			_ = entry.thread.Close()
		}
		return nil, gen, reason
	}
	return entry, gen, ""
}

func (c *CodexClient) checkinWarmThread(entry *codexWarmEntry, gen uint64) {
	if c == nil || entry == nil || entry.thread == nil {
		return
	}
	if !entry.thread.Healthy() {
		_ = entry.thread.Close()
		c.warmMu.Lock()
		if !c.closed && c.warmGen == gen && c.warm == nil {
			c.nextRotationReason = "error_recovery"
		}
		c.warmMu.Unlock()
		return
	}

	var toClose *codexrpc.Thread
	c.warmMu.Lock()
	switch {
	case c.closed || c.warmGen != gen:
		toClose = entry.thread
	case c.warm != nil:
		if c.warm.key == entry.key && c.warm.turns >= entry.turns && c.warm.thread != nil && c.warm.thread.Healthy() {
			toClose = entry.thread
		} else {
			toClose = c.warm.thread
			c.warm = entry
		}
	default:
		c.warm = entry
	}
	c.warmMu.Unlock()

	if toClose != nil {
		_ = toClose.Close()
	}
}

// Polish cleans up transcribed text using the resolved scene and context.
func (c *CodexClient) Polish(ctx context.Context, cfg domain.LLMConfig, request domain.PolishRequest) (string, error) {
	return c.polish(ctx, cfg, request, nil)
}

// PolishStream cleans up transcribed text with true token-by-token streaming deltas.
func (c *CodexClient) PolishStream(ctx context.Context, cfg domain.LLMConfig, request domain.PolishRequest, onDelta func(string)) (string, error) {
	return c.polish(ctx, cfg, request, onDelta)
}

func (c *CodexClient) polish(ctx context.Context, cfg domain.LLMConfig, request domain.PolishRequest, onDelta func(string)) (string, error) {
	sysPrompt, userPrompt := scenes.BuildPolishPrompt(request)
	if strings.TrimSpace(request.ScreenContext) != "" {
		userPrompt += "\nScreen context:\n" + request.ScreenContext
	}
	if len(request.Images) > 0 {
		if dir, paths, err := writeVisualTempImages(request.Images); err == nil {
			defer os.RemoveAll(dir)
			userPrompt += "\nAttached screen captures:\n" + strings.Join(paths, "\n")
		}
	}
	if emit := onDelta; emit != nil && !strings.ContainsAny(request.Text, "【】") {
		onDelta = func(chunk string) {
			if clean := domain.StripPolishMarkers("", chunk); clean != "" {
				emit(clean)
			}
		}
	}
	text, err := c.runText(ctx, cfg, sysPrompt, userPrompt, onDelta, true)
	return domain.StripPolishMarkers(request.Text, text), err
}

func writeVisualTempImages(images []domain.ImageAttachment) (string, []string, error) {
	dir, err := os.MkdirTemp("", "mypeless-visual-*")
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
		return "", nil, os.ErrInvalid
	}
	return dir, paths, nil
}

// Translate translates text into request.TargetLanguage.
func (c *CodexClient) Translate(ctx context.Context, cfg domain.LLMConfig, request domain.TranslateRequest) (string, error) {
	return c.translate(ctx, cfg, request, nil)
}

// TranslateStream translates text with true token-by-token streaming deltas.
func (c *CodexClient) TranslateStream(ctx context.Context, cfg domain.LLMConfig, request domain.TranslateRequest, onDelta func(string)) (string, error) {
	return c.translate(ctx, cfg, request, onDelta)
}

func (c *CodexClient) translate(ctx context.Context, cfg domain.LLMConfig, request domain.TranslateRequest, onDelta func(string)) (string, error) {
	sysPrompt, userPrompt, err := buildTranslatePrompt(request)
	if err != nil {
		return "", err
	}
	return c.runText(ctx, cfg, sysPrompt, userPrompt, onDelta, false)
}

// Complete runs a general non-streaming text completion over an isolated thread.
func (c *CodexClient) Complete(ctx context.Context, cfg domain.LLMConfig, request domain.CompletionRequest) (string, error) {
	sysPrompt, userPrompt, err := buildCompletionPrompt(request)
	if err != nil {
		return "", err
	}
	return c.runText(ctx, cfg, sysPrompt, userPrompt, nil, false)
}

// TestConnection verifies binary presence, authentication, and strict isolation
// by opening an empty-tool isolated thread and running a minimal turn.
func (c *CodexClient) TestConnection(ctx context.Context, cfg domain.LLMConfig) error {
	_, err := c.runText(ctx, cfg, "Reply with OK.", "Reply with OK.", nil, false)
	return err
}

// ListModels probes the local Codex app-server and returns its filtered
// text-capable models (with the active/recommended model first) without
// triggering an inference turn.
func (c *CodexClient) ListModels(ctx context.Context, cfg domain.LLMConfig) ([]string, error) {
	cat, err := c.ProbeCatalog(ctx, cfg)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(cat.Models)+1)
	seen := make(map[string]bool, len(cat.Models)+1)
	if sel := strings.TrimSpace(cat.SelectedModel); sel != "" {
		out = append(out, sel)
		seen[strings.ToLower(sel)] = true
	}
	for _, m := range cat.Models {
		id := strings.TrimSpace(m.ID)
		if id == "" || seen[strings.ToLower(id)] {
			continue
		}
		seen[strings.ToLower(id)] = true
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// ProbeCatalog returns the filtered text-capable Codex model catalog evaluated
// against optional explicit Model/ReasoningEffort overrides in cfg.
func (c *CodexClient) ProbeCatalog(ctx context.Context, cfg domain.LLMConfig) (codexrpc.ModelCatalog, error) {
	if c == nil || c.pool == nil {
		return codexrpc.ModelCatalog{}, codexrpc.ErrCodexUnavailable
	}
	callCtx, cancel := withDefaultTimeout(ctx, defaultNonStreamTimeout)
	defer cancel()
	model, effort := codexOverrides(cfg)
	return c.pool.ProbeCatalogWith(callCtx, model, effort)
}

func codexOverrides(cfg domain.LLMConfig) (model, effort string) {
	model = strings.TrimSpace(cfg.Model)
	if strings.EqualFold(model, string(domain.LLMCodex)) {
		model = ""
	}
	effort = strings.TrimSpace(cfg.ReasoningEffort)
	if strings.EqualFold(effort, "auto") {
		effort = ""
	}
	return model, effort
}

func (c *CodexClient) runText(ctx context.Context, cfg domain.LLMConfig, baseInstructions, prompt string, onDelta func(string), allowWarm bool) (string, error) {
	if c == nil || c.pool == nil {
		return "", codexrpc.ErrCodexUnavailable
	}
	callCtx, cancel := withDefaultTimeout(ctx, defaultNonStreamTimeout)
	defer cancel()

	model, effort := codexOverrides(cfg)

	runTurn := func(t *codexrpc.Thread) (codexrpc.TextTurnResult, bool, error) {
		var text strings.Builder
		pending := 0
		var streamDelta func(string)
		if onDelta != nil {
			streamDelta = func(delta string) {
				if delta == "" {
					return
				}
				text.WriteString(delta)
				pending = emitVisible(text.String()[text.Len()-len(delta)-pending:], onDelta)
			}
		}
		res, err := t.RunTextTurn(callCtx, prompt, streamDelta)
		if onDelta != nil && err == nil && pending > 0 {
			onDelta(text.String()[text.Len()-pending:])
		}
		return res, text.Len() > 0, err
	}

	if !allowWarm {
		thread, err := c.pool.OpenThread(callCtx, codexrpc.ThreadInit{
			RotationReason:   "cold_start",
			BaseInstructions: baseInstructions,
			Tools:            []codexrpc.ToolSpec{}, // hard no-tools guarantee
			Model:            model,
			ReasoningEffort:  effort,
		})
		if err != nil {
			return "", err
		}
		defer func() { _ = thread.Close() }()
		res, _, err := runTurn(thread)
		return cleanThinking(res.Text), err
	}

	key := makeCodexWarmKey(baseInstructions, model, effort)
	entry, gen, rotReason := c.checkoutWarmThread(key)
	reused := entry != nil
	if entry == nil {
		thread, err := c.pool.OpenThread(callCtx, codexrpc.ThreadInit{
			RotationReason:   rotReason,
			BaseInstructions: baseInstructions,
			Tools:            []codexrpc.ToolSpec{}, // hard no-tools guarantee
			Model:            model,
			ReasoningEffort:  effort,
		})
		if err != nil {
			c.warmMu.Lock()
			if !c.closed && c.warmGen == gen && c.warm == nil {
				c.nextRotationReason = "error_recovery"
			}
			c.warmMu.Unlock()
			return "", err
		}
		entry = &codexWarmEntry{
			key:        key,
			thread:     thread,
			lastUsedAt: c.clock(),
		}
	}

	turnStarted := c.clock()
	res, emitted, err := runTurn(entry.thread)
	if reused && !emitted && (errors.Is(err, codexrpc.ErrCodexUnavailable) || errors.Is(err, codexrpc.ErrCodexThreadDirty)) && callCtx.Err() == nil {
		_ = entry.thread.Close()
		fresh, openErr := c.pool.OpenThread(callCtx, codexrpc.ThreadInit{
			RotationReason:   "error_recovery",
			BaseInstructions: baseInstructions,
			Tools:            []codexrpc.ToolSpec{}, // hard no-tools guarantee
			Model:            model,
			ReasoningEffort:  effort,
		})
		if openErr == nil {
			entry = &codexWarmEntry{
				key:        key,
				thread:     fresh,
				lastUsedAt: c.clock(),
			}
			turnStarted = c.clock()
			res, _, err = runTurn(entry.thread)
		}
	}

	if err != nil || ctx.Err() != nil || !entry.thread.Healthy() {
		_ = entry.thread.Close()
		c.warmMu.Lock()
		if !c.closed && c.warmGen == gen && c.warm == nil {
			c.nextRotationReason = "error_recovery"
		}
		c.warmMu.Unlock()
		return cleanThinking(res.Text), err
	}

	now := c.clock()
	entry.turns++
	entry.lastUsedAt = now
	ctxTokens := res.ContextTokens
	if ctxTokens <= 0 {
		ctxTokens = res.InputTokens
	}
	if ctxTokens > 0 {
		entry.lastInputTokens = ctxTokens
	}
	dur := time.Duration(res.DurationMS) * time.Millisecond
	if clockDur := now.Sub(turnStarted); clockDur > dur {
		dur = clockDur
	}
	entry.consecutiveSlowTurns = codexrpc.TrackSlowTurn(
		entry.consecutiveSlowTurns,
		entry.lastInputTokens,
		dur,
		c.slowMinTokensLimit(),
		c.slowThresholdLimit(),
	)
	c.checkinWarmThread(entry, gen)
	return cleanThinking(res.Text), nil
}

func buildCompletionPrompt(request domain.CompletionRequest) (sysPrompt, userPrompt string, err error) {
	sysParts := make([]string, 0, 1)
	if inst := strings.TrimSpace(request.Instructions); inst != "" {
		sysParts = append(sysParts, inst)
	}
	var filtered []domain.CompletionMessage
	for _, m := range request.Messages {
		if m.Role == domain.CompletionRoleAssistant && strings.TrimSpace(m.Text) == "" {
			continue
		}
		if m.Role == domain.CompletionRoleSystem {
			if txt := strings.TrimSpace(m.Text); txt != "" {
				sysParts = append(sysParts, txt)
			}
			continue
		}
		filtered = append(filtered, m)
	}
	sysPrompt = strings.Join(sysParts, "\n\n")
	if len(filtered) == 0 && sysPrompt == "" {
		return "", "", fmt.Errorf("%w: at least one message is required", domain.ErrInvalidConfig)
	}
	if len(filtered) == 1 && filtered[0].Role == domain.CompletionRoleUser {
		return sysPrompt, filtered[0].Text, nil
	}
	var b strings.Builder
	for i, m := range filtered {
		if i > 0 {
			b.WriteString("\n\n")
		}
		role := "User"
		if m.Role == domain.CompletionRoleAssistant {
			role = "Assistant"
		}
		b.WriteString("[")
		b.WriteString(role)
		b.WriteString("]\n")
		b.WriteString(m.Text)
	}
	return sysPrompt, b.String(), nil
}
