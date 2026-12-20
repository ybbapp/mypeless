package pipeline

import (
	"context"
	"errors"
	"log"
	"os"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/buffer"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	defaultBufferMergeTimeout      = 15 * time.Second
	defaultBufferFocusWaitTimeout  = 500 * time.Millisecond
	defaultBufferFocusPollInterval = 25 * time.Millisecond
	defaultBufferFocusSettleDelay  = 50 * time.Millisecond
)

var _ domain.BufferController = (*Controller)(nil)

// BufferMergerProvider resolves a buffer.Merger for the active LLM config.
type BufferMergerProvider func(llmCfg domain.LLMConfig) buffer.Merger

// BufferSnapshot returns an immutable snapshot of the persistent voice buffer.
func (c *Controller) BufferSnapshot() domain.BufferSnapshot {
	if c.buf == nil {
		return domain.BufferSnapshot{Phase: domain.BufferClosed, CacheHitPct: -1}
	}
	return c.buf.Snapshot()
}

func (c *Controller) publishBuffer() {
	c.mu.Lock()
	c.publishBufferLocked()
	c.mu.Unlock()
}

func (c *Controller) publishBufferLocked() {
	if c.buf == nil {
		return
	}
	c.snapshot.Buffer = c.buf.Snapshot()
	c.publishLocked()
}

func (c *Controller) bufferSelfPID() int {
	if c.deps.BufferSelfPID > 0 {
		return c.deps.BufferSelfPID
	}
	return os.Getpid()
}

func (c *Controller) bufferMergeTimeout() time.Duration {
	if c.deps.BufferMergeTimeout > 0 {
		return c.deps.BufferMergeTimeout
	}
	return defaultBufferMergeTimeout
}

func (c *Controller) bufferFocusWaitTimeout() time.Duration {
	if c.deps.BufferFocusWaitTimeout > 0 {
		return c.deps.BufferFocusWaitTimeout
	}
	return defaultBufferFocusWaitTimeout
}

func (c *Controller) bufferFocusPollInterval() time.Duration {
	if c.deps.BufferFocusPollInterval > 0 {
		return c.deps.BufferFocusPollInterval
	}
	return defaultBufferFocusPollInterval
}

func (c *Controller) bufferFocusSettleDelay() time.Duration {
	if c.deps.BufferFocusSettleDelay > 0 {
		return c.deps.BufferFocusSettleDelay
	}
	return defaultBufferFocusSettleDelay
}

func (c *Controller) bufferMergerFor(settings domain.Settings) buffer.Merger {
	if c.deps.BufferMerger != nil {
		return c.deps.BufferMerger
	}
	if c.deps.BufferMergerProvider == nil {
		return nil
	}
	ep := modelEndpoint(settings.LLM)
	key := ep[0] + "|" + ep[1] + "|" + effectiveLLMModel(settings.LLM) + "|" + strings.TrimSpace(settings.LLM.ReasoningEffort)

	c.bufMu.Lock()
	if c.bufMerger != nil && c.bufMergerLLMKey == key {
		m := c.bufMerger
		c.bufMu.Unlock()
		return m
	}
	old := c.bufMerger
	c.bufMerger = nil
	c.bufMergerLLMKey = ""
	c.bufMu.Unlock()

	if old != nil {
		_ = old.Close()
	}

	next := c.deps.BufferMergerProvider(settings.LLM)
	if next == nil {
		return nil
	}
	c.bufMu.Lock()
	if c.bufMerger != nil {
		c.bufMu.Unlock()
		_ = next.Close()
		return c.bufMerger
	}
	c.bufMerger = next
	c.bufMergerLLMKey = key
	c.bufMu.Unlock()
	return next
}

func (c *Controller) cancelActiveBufferMerge() {
	c.bufMu.Lock()
	cancel := c.bufMergeCancel
	c.bufMergeCancel = nil
	c.bufMergeCancelGen++
	c.bufMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (c *Controller) closeBufferMerger() {
	c.cancelActiveBufferMerge()
	if c.deps.BufferMerger != nil {
		return
	}
	c.bufMu.Lock()
	m := c.bufMerger
	c.bufMerger = nil
	c.bufMergerLLMKey = ""
	c.bufMu.Unlock()
	if m != nil {
		_ = m.Close()
	}
}

// StartBufferRecording starts a PTT recording explicitly routed into the
// persistent editable voice buffer, even when VoiceBufferMode is disabled.
func (c *Controller) StartBufferRecording(ctx context.Context) error {
	if c.buf.Snapshot().Phase == domain.BufferMerging {
		return domain.ErrBusy
	}
	return c.startRecording(ctx, domain.HotkeyPTT, true)
}

// ApplyBufferEdit updates the buffer draft from user typing without advancing
// MergeGen so any in-flight AI merge detects the conflict instead of overwriting.
func (c *Controller) ApplyBufferEdit(_ context.Context, text string) error {
	if c.buf.ApplyUserEdit(text) {
		c.publishBuffer()
	}
	return nil
}

// UndoBufferRevision restores the previous boundary revision (AI merge or clear).
func (c *Controller) UndoBufferRevision(_ context.Context) error {
	c.cancelActiveBufferMerge()
	if c.buf.UndoRevision() {
		c.publishBuffer()
	}
	return nil
}

// ResolveBufferConflict applies or discards a conflicting AI merge proposal.
func (c *Controller) ResolveBufferConflict(_ context.Context, apply bool) error {
	if c.buf.ResolveConflict(apply) {
		c.publishBuffer()
	}
	return nil
}

// ClearBuffer clears the draft while keeping a RevClear snapshot for undo.
func (c *Controller) ClearBuffer(_ context.Context) error {
	c.cancelActiveBufferMerge()
	c.buf.Clear()
	c.publishBuffer()
	return nil
}

// CloseBuffer hides the buffer window while preserving any non-empty draft.
func (c *Controller) CloseBuffer(_ context.Context) error {
	c.buf.Close()
	c.publishBuffer()
	return nil
}

// SetBufferTargetPinned locks or unlocks send target to the initial captured app.
func (c *Controller) SetBufferTargetPinned(_ context.Context, pinned bool) error {
	c.buf.SetTargetPinned(pinned)
	c.publishBuffer()
	return nil
}

// SkipBufferMerge aborts an in-flight AI merge and appends the raw speech verbatim.
func (c *Controller) SkipBufferMerge(_ context.Context) error {
	if c.buf.SkipMerge() {
		c.cancelActiveBufferMerge()
		c.publishBuffer()
	}
	return nil
}

// RetryBufferMerge re-runs AI merge for the most recent fallback speech without
// double-appending it to the draft.
func (c *Controller) RetryBufferMerge(_ context.Context) error {
	req, gen, ok := c.buf.PrepareRetryMerge()
	if !ok {
		return domain.ErrNotFound
	}
	c.mu.Lock()
	settings := cloneSettings(c.snapshot.Settings)
	c.snapshot.Buffer = c.buf.Snapshot()
	c.publishLocked()
	c.mu.Unlock()

	target := c.buf.Snapshot().ActiveTarget
	c.enrichAndRunBufferMerge(req, gen, target, settings)
	return nil
}

// PinDictationToBuffer diverts the active fast-mode dictation into the buffer,
// or promotes the most recent capsule result / stashed draft into the buffer.
func (c *Controller) PinDictationToBuffer(ctx context.Context) error {
	c.mu.Lock()
	if c.recStarting != nil || c.rec != nil || c.procActive {
		c.bufPinnedOnce = true
		c.mu.Unlock()
		return nil
	}
	candidate := strings.TrimSpace(c.snapshot.Capsule.ResultText)
	if candidate == "" {
		candidate = strings.TrimSpace(c.snapshot.Capsule.PartialText)
	}
	last := c.lastDictation
	c.mu.Unlock()

	if candidate != "" {
		var target domain.ActiveAppContext
		if app, err := c.peekActiveApp(ctx); err == nil {
			target = app
		} else if last.bundleID != "" || last.appName != "" {
			target = domain.ActiveAppContext{
				BundleID:    last.bundleID,
				AppName:     last.appName,
				WindowTitle: last.windowTitle,
			}
		}
		c.buf.PinText(candidate, target)
		c.mu.Lock()
		c.resetGen++
		c.snapshot.Capsule = domain.CapsuleState{
			Phase:   domain.CapsuleIdle,
			Message: domain.Message{Key: "capsule.idle"},
		}
		c.snapshot.Buffer = c.buf.Snapshot()
		c.publishLocked()
		c.mu.Unlock()
		return nil
	}

	if c.buf.HasDraft() {
		c.buf.SetVisible(true)
		c.publishBuffer()
		return nil
	}
	return domain.ErrNotFound
}

// RefreshBufferActiveTarget polls the frontmost app read-only (via
// ActiveAppPeeker) so the buffer tracks app switches without clobbering the
// saved focus token.
func (c *Controller) RefreshBufferActiveTarget(ctx context.Context) error {
	snap := c.buf.Snapshot()
	if !snap.Visible || snap.Phase == domain.BufferClosed || snap.Phase == domain.BufferRecording || snap.Phase == domain.BufferSending {
		return nil
	}
	peeker, ok := c.deps.Native.(domain.ActiveAppPeeker)
	if !ok {
		return nil
	}
	app, err := peeker.PeekActiveApp(ctx)
	if err != nil {
		return err
	}
	if c.buf.UpdateActiveTarget(app, c.bufferSelfPID()) {
		c.publishBuffer()
	}
	return nil
}

// CommitBufferSend hides the buffer, restores focus to the target application
// when needed, waits for focus to settle, and injects finalText via the normal
// AX-verified injection path. Any failure preserves the complete draft.
func (c *Controller) CommitBufferSend(ctx context.Context, finalText string) error {
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return context.Canceled
	}
	settings := cloneSettings(c.snapshot.Settings)
	c.mu.Unlock()

	if c.buf.Snapshot().Phase == domain.BufferSending {
		return domain.ErrBusy
	}

	c.cancelActiveBufferMerge()
	target, text, ok := c.buf.BeginSend(finalText)
	if !ok {
		return domain.ErrInvalidConfig
	}
	c.publishBuffer()

	fail := func(err error) error {
		c.buf.FailSend(domain.Message{Key: mapBufferOutputErrorKey(err)})
		c.publishBuffer()
		return err
	}

	if c.deps.Native == nil {
		return fail(domain.ErrInvalidConfig)
	}

	// Return focus if the frontmost app differs from target.
	frontmost, hasFrontmost := c.tryPeekActiveApp(ctx)
	needActivate := hasFrontmost && !sameAppContext(frontmost, target)
	if !hasFrontmost && (target.ProcessID > 0 || strings.TrimSpace(target.BundleID) != "") {
		// Without PeekActiveApp, only invoke ActivateApp if we have a concrete target.
		needActivate = false
	}
	if needActivate {
		activator, ok := c.deps.Native.(domain.AppActivator)
		if ok {
			if err := activator.ActivateApp(ctx, target.ProcessID, target.BundleID); err != nil {
				return fail(err)
			}
			if !c.waitForFrontmost(ctx, target) {
				if ctx.Err() != nil {
					return fail(ctx.Err())
				}
				return fail(domain.ErrTargetChanged)
			}
		}
	}

	// Short settle window so the target app's responder/caret is active.
	if delay := c.bufferFocusSettleDelay(); delay > 0 {
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return fail(ctx.Err())
		}
	}

	result, err := c.injectCapsuleText(ctx, domain.InjectionRequest{
		Target:           target,
		Text:             text,
		Mode:             domain.InjectAtCursor,
		Method:           settings.OutputMethod,
		ProtectClipboard: settings.ProtectClipboard,
	})
	if err != nil {
		return fail(err)
	}

	// Persist history entry on confirmed send.
	savedHistory := false
	if c.deps.Store != nil {
		historyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		entry := domain.HistoryEntry{
			CreatedAt:     c.now(),
			RawText:       text,
			ProcessedText: text,
			Language:      effectiveSTTLanguage(settings.STT),
			Mode:          domain.HotkeyPTT,
			Provider:      settings.STT.Provider,
			BundleID:      target.BundleID,
			AppName:       target.AppName,
			OutputStatus:  result.Status,
			OutputMessage: result.Message,
		}
		if _, saveErr := c.deps.Store.CreateHistory(historyCtx, entry); saveErr == nil {
			savedHistory = true
			c.wakeSync()
			if pruner, ok := c.deps.Store.(historyPruner); ok && settings.History.Enabled {
				_, _ = pruner.PruneHistory(historyCtx, settings.History)
			}
		} else {
			log.Printf("buffer send history save failed: %v", saveErr)
		}
	}

	c.closeBufferMerger()
	c.buf.CompleteSend(settings.BufferKeepOpenAfterSend)

	c.mu.Lock()
	if savedHistory {
		c.snapshot.LibraryRevision++
	}
	c.snapshot.Buffer = c.buf.Snapshot()
	c.publishLocked()
	c.mu.Unlock()
	return nil
}

func (c *Controller) peekActiveApp(ctx context.Context) (domain.ActiveAppContext, error) {
	if peeker, ok := c.deps.Native.(domain.ActiveAppPeeker); ok {
		return peeker.PeekActiveApp(ctx)
	}
	return domain.ActiveAppContext{}, domain.ErrNotFound
}

func (c *Controller) tryPeekActiveApp(ctx context.Context) (domain.ActiveAppContext, bool) {
	peeker, ok := c.deps.Native.(domain.ActiveAppPeeker)
	if !ok {
		return domain.ActiveAppContext{}, false
	}
	app, err := peeker.PeekActiveApp(ctx)
	if err != nil {
		return domain.ActiveAppContext{}, false
	}
	return app, true
}

func (c *Controller) waitForFrontmost(ctx context.Context, target domain.ActiveAppContext) bool {
	peeker, ok := c.deps.Native.(domain.ActiveAppPeeker)
	if !ok {
		return true
	}
	deadline := time.Now().Add(c.bufferFocusWaitTimeout())
	interval := c.bufferFocusPollInterval()
	for {
		if app, err := peeker.PeekActiveApp(ctx); err == nil && sameAppContext(app, target) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		timer := time.NewTimer(interval)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return false
		}
	}
}

func sameAppContext(a, b domain.ActiveAppContext) bool {
	if a.ProcessID > 0 && b.ProcessID > 0 {
		return a.ProcessID == b.ProcessID
	}
	ba := strings.TrimSpace(a.BundleID)
	bb := strings.TrimSpace(b.BundleID)
	return ba != "" && bb != "" && ba == bb
}

func mapBufferOutputErrorKey(err error) string {
	if errors.Is(err, domain.ErrNotFound) {
		return "errors.target_changed"
	}
	return mapOutputErrorKey(err)
}

func (c *Controller) completeBufferRound(
	target domain.ActiveAppContext,
	processedText string,
	settings domain.Settings,
	wasBufferRound bool,
) {
	text := strings.TrimSpace(processedText)
	if text == "" {
		if wasBufferRound {
			c.buf.CancelRecording()
			c.publishBuffer()
		}
		return
	}

	if !c.buf.HasDraft() {
		if wasBufferRound {
			c.buf.CompleteRound1(text)
		} else {
			c.buf.PinText(text, target)
		}
		c.publishBuffer()
		return
	}

	req, gen := c.buf.BeginMerge(text)
	c.publishBuffer()
	c.enrichAndRunBufferMerge(req, gen, target, settings)
}

func (c *Controller) enrichAndRunBufferMerge(
	req buffer.MergeRequest,
	gen uint64,
	target domain.ActiveAppContext,
	settings domain.Settings,
) {
	matcher, _ := c.canvasVocabMatcher()
	resolved := c.resolvePolishStructured(context.Background(), target, settings)
	req.VocabWords = matcher.Words()
	req.ScenePrompt = resolved.instructions
	req.Instructions = resolved.globalInstructions
	if req.AppName == "" {
		req.AppName = target.AppName
	}
	if req.BundleID == "" {
		req.BundleID = target.BundleID
	}

	merger := c.bufferMergerFor(settings)
	if merger == nil {
		if c.buf.FallbackMerge(req.SessionID, gen, domain.Message{Key: "buffer.mergeFailed"}) {
			c.publishBuffer()
		}
		return
	}

	c.lifeMu.Lock()
	lifeCtx := c.lifeCtx
	c.lifeMu.Unlock()
	if lifeCtx == nil {
		lifeCtx = context.Background()
	}
	mergeCtx, cancel := context.WithTimeout(lifeCtx, c.bufferMergeTimeout())
	c.bufMu.Lock()
	prevCancel := c.bufMergeCancel
	c.bufMergeCancelGen++
	cancelGen := c.bufMergeCancelGen
	c.bufMergeCancel = cancel
	c.bufMu.Unlock()
	if prevCancel != nil {
		prevCancel()
	}

	c.workersWg.Add(1)
	go func() {
		defer c.workersWg.Done()
		defer func() {
			cancel()
			c.bufMu.Lock()
			if c.bufMergeCancelGen == cancelGen {
				c.bufMergeCancel = nil
			}
			c.bufMu.Unlock()
		}()

		usageRec := &recordingSession{settings: settings}
		defer c.finishUsage(usageRec, 0)
		res, err := merger.Merge(c.observeUsage(mergeCtx, usageRec, domain.UsageFeaturePolish), req)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			log.Printf("buffer AI merge fallback (session=%s): %v", req.SessionID, err)
			if c.buf.FallbackMerge(req.SessionID, gen, domain.Message{Key: "buffer.mergeFailed"}) {
				c.publishBuffer()
			}
			return
		}
		applied, conflicted := c.buf.ApplyMergeResult(req.SessionID, gen, req.BaseRev, res)
		if applied || conflicted {
			c.publishBuffer()
		}
	}()
}
