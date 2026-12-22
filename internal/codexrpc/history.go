package codexrpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

type historyKey struct{}
type historyObserver struct {
	store   domain.HarnessHistoryStore
	linked  func(string)
	app     string
	feature domain.UsageFeature
}

// WithHistory scopes persistence to the current recording and its local store.
func WithHistory(ctx context.Context, store domain.HarnessHistoryStore, app string, feature domain.UsageFeature, linked func(string)) context.Context {
	return context.WithValue(ctx, historyKey{}, historyObserver{store: store, linked: linked, app: app, feature: feature})
}

type historyCall struct {
	Tool                string
	Arguments, Response json.RawMessage
	OK                  bool
}

type turnHistory struct {
	thread   *Thread
	observer historyObserver
	turn     domain.HarnessTurn
	calls    []historyCall
}

func (t *Thread) beginHistoryLocked(ctx context.Context) *turnHistory {
	t.turnNumber++
	reason := "reuse"
	if t.turnNumber == 1 {
		switch t.rotationReason {
		case "token_limit", "turn_limit", "idle_expired", "config_changed", "error_recovery", "manual_reset", "slow_latency":
			reason = t.rotationReason
		default:
			reason = "cold_start"
		}
	}
	obs, _ := ctx.Value(historyKey{}).(historyObserver)
	if obs.store != nil {
		t.historyStore = obs.store
		t.historyWrites.Add(1)
	}
	return &turnHistory{thread: t, observer: obs, turn: domain.HarnessTurn{
		ID: fmt.Sprintf("%s:%d", t.threadID, t.turnNumber), SessionID: t.threadID, TurnIndex: t.turnNumber,
		CreatedAt: time.Now(), RotationReason: reason, AppName: obs.app,
	}}
}

func (h *turnHistory) tool(name string, args, resp json.RawMessage, ok bool) {
	if h.observer.store != nil {
		h.calls = append(h.calls, historyCall{name, args, resp, ok})
	}
}

func (h *turnHistory) finish(u turnUsage, prompt, output string, early bool, err error) {
	h.logUsage(u, early)
	if h.observer.store == nil {
		return
	}
	t := &h.turn
	t.PromptDelta = prompt
	t.OutputText = output
	t.EarlyExit = early
	t.DurationMS = time.Since(t.CreatedAt).Milliseconds()
	t.InputTokens = u.delta.InputTokens
	if t.InputTokens == 0 && u.estimatedInput > 0 {
		t.InputTokens = u.estimatedInput
	}
	t.CachedTokens = u.delta.CachedInputTokens
	t.OutputTokens = u.delta.OutputTokens
	if err != nil {
		// RPC errors can contain process stderr. Keep only the failure category.
		switch {
		case errors.Is(err, context.Canceled):
			t.ErrorMessage = "canceled"
		case errors.Is(err, context.DeadlineExceeded):
			t.ErrorMessage = "timeout"
		default:
			t.ErrorMessage = "codex_error"
		}
	}
	go h.save(time.Now())
}

func taggedText(prompt, tag string) string {
	_, tail, ok := strings.Cut(prompt, "<"+tag+">")
	if !ok {
		return ""
	}
	value, _, _ := strings.Cut(tail, "</"+tag+">")
	return html.UnescapeString(strings.TrimSpace(value))
}

func (h *turnHistory) save(now time.Time) {
	defer h.thread.historyWrites.Done()
	t := &h.turn
	if t.Kind == "" {
		t.Kind = string(h.observer.feature)
		switch h.observer.feature {
		case domain.UsageFeaturePolish:
			t.Kind = "direct_polish"
			t.RawInput = taggedText(t.PromptDelta, "transcript")
		case domain.UsageFeatureLivePolish:
			t.RawInput = taggedText(t.PromptDelta, "live_draft")
		}
		t.ContextSummary = taggedText(t.PromptDelta, "context")
		if t.RawInput == "" {
			t.RawInput = t.PromptDelta
		}
	}
	if _, tail, ok := strings.Cut(t.ContextSummary, "Active scene: "); ok && t.SceneID == "" {
		t.SceneID, _, _ = strings.Cut(tail, "\n")
	}
	t.ToolCallsJSON = "[]"
	if len(h.calls) > 0 {
		data, err := json.Marshal(h.calls)
		if err != nil {
			log.Printf("encode harness calls: %T", err)
		} else {
			t.ToolCallsJSON = string(data)
		}
	}
	session := domain.HarnessSession{
		ID: t.SessionID, ThreadID: h.thread.threadID,
		Harness: "codex", Provider: string(domain.LLMCodex),
		Model: h.thread.model, ReasoningEffort: h.thread.effort,
		StartedAt: t.CreatedAt, UpdatedAt: now,
		Preview: truncatePreview(t.RawInput, 100),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.observer.store.AppendHarnessTurn(ctx, session, *t); err != nil {
		log.Printf("append harness turn: %T", err)
		return
	}
	if h.observer.linked != nil {
		h.observer.linked(t.ID)
	}
}

func (t *Thread) endHistory(store domain.HarnessHistoryStore, end time.Time) {
	t.historyWrites.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := store.EndHarnessSession(ctx, t.threadID, end); err != nil {
		log.Printf("end harness session: %T", err)
	}
}
