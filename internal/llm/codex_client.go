package llm

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/scenes"
)

var _ domain.StreamingLLMClient = (*CodexClient)(nil)

const (
	defaultCodexWarmTTL         = 5 * time.Minute
	defaultCodexWarmOpenTimeout = 5 * time.Second
)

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
	key       codexWarmKey
	thread    *codexrpc.Thread
	createdAt time.Time
}

// CodexClient implements domain.StreamingLLMClient over a shared codexrpc.CodexPool.
// Every turn runs on a fresh 0-turn isolated thread with dynamicTools=[] and
// strict isolation verification before sending user text, closing the thread
// immediately after the turn so conversation state never leaks across utterances.
// A single-slot pre-warmed unused 0-turn thread is cached per
// (sha256(baseInstructions), model, effort) to eliminate thread/start RPC latency.
type CodexClient struct {
	pool    *codexrpc.CodexPool
	now     func() time.Time
	warmTTL time.Duration

	warmMu       sync.Mutex
	warm         *codexWarmEntry
	warmInFlight bool
	warmKey      codexWarmKey
	warmGen      uint64
	closeCtx     context.Context
	closeCancel  context.CancelFunc
	closed       bool
	warmWg       sync.WaitGroup
}

// NewCodexClient constructs a CodexClient backed by the shared CodexPool.
func NewCodexClient(pool *codexrpc.CodexPool) *CodexClient {
	return &CodexClient{pool: pool}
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
	return defaultCodexWarmTTL
}

// Close cancels any in-flight pre-warm, closes any cached unused 0-turn thread,
// and waits for background pre-warm goroutines to exit cleanly.
func (c *CodexClient) Close() error {
	if c == nil {
		return nil
	}
	c.warmMu.Lock()
	c.closed = true
	c.warmGen++
	c.warmInFlight = false
	cancel := c.closeCancel
	c.closeCancel = nil
	var thread *codexrpc.Thread
	if c.warm != nil {
		thread = c.warm.thread
		c.warm = nil
	}
	c.warmMu.Unlock()

	if cancel != nil {
		cancel()
	}
	if thread != nil {
		_ = thread.Close()
	}
	c.warmWg.Wait()
	return nil
}

func (c *CodexClient) popWarmThread(key codexWarmKey) *codexrpc.Thread {
	c.warmMu.Lock()
	if c.warmInFlight && c.warmKey != key {
		c.warmGen++
		c.warmInFlight = false
	}
	entry := c.warm
	if entry == nil {
		c.warmMu.Unlock()
		return nil
	}
	c.warm = nil
	expired := c.clock().Sub(entry.createdAt) >= c.ttl()
	matched := entry.key == key
	c.warmMu.Unlock()

	if !matched || expired || entry.thread == nil || !entry.thread.Healthy() {
		if entry.thread != nil {
			_ = entry.thread.Close()
		}
		return nil
	}
	return entry.thread
}

func (c *CodexClient) scheduleWarmThread(key codexWarmKey, baseInstructions, model, effort string) {
	if c == nil || c.pool == nil {
		return
	}
	var staleThread *codexrpc.Thread
	c.warmMu.Lock()
	if c.closed {
		c.warmMu.Unlock()
		return
	}
	if c.warm != nil {
		if c.warm.key == key && c.clock().Sub(c.warm.createdAt) < c.ttl() && c.warm.thread != nil && c.warm.thread.Healthy() {
			c.warmMu.Unlock()
			return
		}
		staleThread = c.warm.thread
		c.warm = nil
	}
	if c.warmInFlight && c.warmKey == key {
		c.warmMu.Unlock()
		if staleThread != nil {
			_ = staleThread.Close()
		}
		return
	}
	if c.closeCtx == nil {
		c.closeCtx, c.closeCancel = context.WithCancel(context.Background())
	}
	parentCtx := c.closeCtx
	c.warmGen++
	gen := c.warmGen
	c.warmInFlight = true
	c.warmKey = key
	c.warmWg.Add(1)
	c.warmMu.Unlock()

	if staleThread != nil {
		_ = staleThread.Close()
	}

	go func() {
		defer c.warmWg.Done()
		warmCtx, cancel := context.WithTimeout(parentCtx, defaultCodexWarmOpenTimeout)
		defer cancel()

		if !c.pool.HasProcess() {
			c.warmMu.Lock()
			if c.warmGen == gen {
				c.warmInFlight = false
			}
			c.warmMu.Unlock()
			return
		}

		thread, err := c.pool.OpenThread(warmCtx, codexrpc.ThreadInit{
			BaseInstructions: baseInstructions,
			Tools:            []codexrpc.ToolSpec{}, // hard no-tools guarantee
			Model:            model,
			ReasoningEffort:  effort,
		})

		var toClose *codexrpc.Thread
		c.warmMu.Lock()
		if c.warmGen == gen {
			c.warmInFlight = false
		}
		if err == nil && thread != nil {
			if c.closed || c.warmGen != gen || !thread.Healthy() {
				toClose = thread
			} else {
				if c.warm != nil {
					toClose = c.warm.thread
				}
				c.warm = &codexWarmEntry{
					key:       key,
					thread:    thread,
					createdAt: c.clock(),
				}
			}
		}
		c.warmMu.Unlock()

		if toClose != nil {
			_ = toClose.Close()
		}
	}()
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
	var key codexWarmKey
	var thread *codexrpc.Thread
	fromWarm := false
	if allowWarm {
		key = makeCodexWarmKey(baseInstructions, model, effort)
		if warm := c.popWarmThread(key); warm != nil {
			thread = warm
			fromWarm = true
		}
	}
	if thread == nil {
		var err error
		thread, err = c.pool.OpenThread(callCtx, codexrpc.ThreadInit{
			BaseInstructions: baseInstructions,
			Tools:            []codexrpc.ToolSpec{}, // hard no-tools guarantee
			Model:            model,
			ReasoningEffort:  effort,
		})
		if err != nil {
			return "", err
		}
	}

	runOnThread := func(t *codexrpc.Thread) (codexrpc.TextTurnResult, bool, error) {
		defer func() { _ = t.Close() }()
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

	res, emitted, err := runOnThread(thread)
	if fromWarm && !emitted && errors.Is(err, codexrpc.ErrCodexUnavailable) && callCtx.Err() == nil {
		fresh, openErr := c.pool.OpenThread(callCtx, codexrpc.ThreadInit{
			BaseInstructions: baseInstructions,
			Tools:            []codexrpc.ToolSpec{}, // hard no-tools guarantee
			Model:            model,
			ReasoningEffort:  effort,
		})
		if openErr == nil {
			res, _, err = runOnThread(fresh)
		}
	}
	if err == nil && allowWarm && ctx.Err() == nil {
		c.scheduleWarmThread(key, baseInstructions, model, effort)
	}
	return cleanThinking(res.Text), err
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
