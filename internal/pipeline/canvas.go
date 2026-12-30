package pipeline

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/canvas"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/scenes"
)

const (
	defaultCanvasFinalFlushTimeout = canvas.DefaultFinalFlushBudget
	maxCanvasFinalFlushTimeout     = 10 * time.Second
	defaultCanvasTickInterval      = 100 * time.Millisecond
	zeroLatencyCommitMaxRunes      = 65
)

// CanvasDriverProvider resolves a canvas.DriverFactory for the active LLM provider.
type CanvasDriverProvider func(llmCfg domain.LLMConfig) canvas.DriverFactory

type canvasContextKey struct {
	rulesHash string
	llmKey    string
}

type canvasRuntime struct {
	mu           sync.Mutex
	doc          *canvas.SubtitleDocument
	orch         *canvas.Orchestrator
	lastKey      canvasContextKey
	seq          uint64
	factory      canvas.DriverFactory
	forceReset   bool
	pendingReset chan struct{}
}

// lockAfterPendingReset acquires rt.mu only once any in-flight async canvas
// reset has completed, preventing races when starting a new session or closing.
func (rt *canvasRuntime) lockAfterPendingReset() {
	for {
		rt.mu.Lock()
		done := rt.pendingReset
		if done == nil {
			return
		}
		rt.mu.Unlock()
		<-done
	}
}

type canvasSession struct {
	ctrl       *Controller
	rec        *recordingSession
	runtime    *canvasRuntime
	doc        *canvas.SubtitleDocument
	orch       *canvas.Orchestrator
	feedMu     sync.Mutex
	feed       *canvas.FeedPolicy
	tickStop   context.CancelFunc
	tickDone   chan struct{}
	epoch      uint64
	driverName string
	policy     domain.CodexContextPolicy
	seedSnap   *domain.SubtitleCanvas

	stateMu     sync.Mutex
	skipped     bool
	active      bool
	reset       bool
	tickStopped bool
	lastErr     error
	driver      string
	final       domain.SubtitleCanvas
}

func (c *Controller) canvasFlushBudget(snap domain.SubtitleCanvas) time.Duration {
	if base := c.deps.CanvasFinalFlushTimeout; base > 0 {
		if base > maxCanvasFinalFlushTimeout {
			return maxCanvasFinalFlushTimeout
		}
		return base
	}
	base := defaultCanvasFinalFlushTimeout
	segmentCount := 0
	totalRunes := 0
	for _, seg := range snap.Segments {
		if seg.State == domain.SegmentDeleted || seg.State == domain.SegmentCommitted {
			continue
		}
		rawLen := utf8.RuneCountInString(seg.RawText)
		dispLen := utf8.RuneCountInString(seg.DisplayText)
		if rawLen >= 45 || dispLen >= 45 {
			return maxCanvasFinalFlushTimeout
		}
		totalRunes += max(rawLen, dispLen)
		if seg.State == domain.SegmentDraft || seg.State == domain.SegmentEdited {
			segmentCount++
		}
	}
	if segmentCount >= 3 || totalRunes >= 45 {
		return maxCanvasFinalFlushTimeout
	}
	return base
}

func (c *Controller) canvasTickInterval() time.Duration {
	if c.deps.CanvasTickInterval > 0 {
		return c.deps.CanvasTickInterval
	}
	return defaultCanvasTickInterval
}

func (c *Controller) canvasDriverFactoryFor(settings domain.Settings) canvas.DriverFactory {
	return c.canvasDriverFactoryForLLM(c.activeLLMCandidate(settings.LLM))
}

func (c *Controller) canvasDriverFactoryForLLM(llmCfg domain.LLMConfig) canvas.DriverFactory {
	if c.deps.CanvasDriverProvider != nil {
		return c.deps.CanvasDriverProvider(llmCfg)
	}
	return c.deps.CanvasDriverFactory
}

func (c *Controller) toolPromptInput(target domain.ActiveAppContext, settings domain.Settings) (canvas.PromptInput, *canvas.VocabMatcher) {
	matcher := canvas.NewVocabMatcher(nil)
	if c.deps.Vocabulary != nil {
		matcher = canvas.NewVocabMatcher(c.deps.Vocabulary.Words())
	}
	resolved := c.resolvePolishStructured(context.Background(), target, settings)
	req := resolved.activeInstructions()
	guidance := scenes.ToolGuidance(req)
	corrNote, vocabWords := CanvasVocabPrompt(c.deps.Vocabulary)
	if corrNote != "" {
		guidance = joinInstructions(guidance, corrNote)
	}
	return canvas.PromptInput{
		SceneID:          req.Scene.ID,
		UserInstructions: req.GlobalInstructions,
		VocabWords:       vocabWords,
		ScenePrompt:      guidance,
		AppName:          target.AppName,
		BundleID:         target.BundleID,
	}, matcher
}

// startLiveCanvas prepares, attaches, and starts a live canvas session.
// Caller MUST NOT hold c.mu.
func (c *Controller) startLiveCanvas(ctx context.Context, rec *recordingSession) bool {
	cs := c.prepareLiveCanvas(ctx, rec)
	if cs == nil {
		return false
	}
	c.mu.Lock()
	c.attachLiveCanvasLocked(cs)
	c.mu.Unlock()
	cs.startTickLoop(ctx)
	return true
}

// prepareLiveCanvas performs all potentially blocking Live Canvas setup
// (prompt resolution, waiting on any in-flight async reset, document/orchestrator
// creation or reset, and closing any superseded orchestrator) strictly outside c.mu.
func (c *Controller) prepareLiveCanvas(ctx context.Context, rec *recordingSession) *canvasSession {
	if rec.mode != domain.HotkeyPTT || !rec.settings.AutoPolish || !rec.settings.LiveStreamingEnabled() {
		return nil
	}
	activeLLM := c.activeLLMCandidate(rec.settings.LLM)
	factory := c.canvasDriverFactoryForLLM(activeLLM)
	if factory == nil {
		return nil
	}

	promptIn, matcher := c.toolPromptInput(rec.target, rec.settings)
	effort := strings.ToLower(strings.TrimSpace(activeLLM.ReasoningEffort))
	if effort == "auto" {
		effort = ""
	}
	key := canvasContextKey{
		llmKey:    activeLLM.CanonicalKey() + "|" + effort,
		rulesHash: scenes.PromptCacheKey(strings.TrimSpace(promptIn.UserInstructions)),
	}

	policy := rec.settings.EffectiveCodexContextPolicy()

	c.canvasMu.Lock()
	rt := c.canvasRT
	if rt == nil {
		rt = &canvasRuntime{}
		c.canvasRT = rt
	}
	// Clear any stale activeCanvas before resetting the runtime document so
	// ResetDocument/doc.Reset cannot deliver synchronous snapshots for a prior session.
	c.activeCanvas = nil
	c.canvasMu.Unlock()

	rt.lockAfterPendingReset()
	rt.seq++
	sessionID := fmt.Sprintf("canvas-%d", rt.seq)
	needRecreate := rt.doc == nil ||
		rt.orch == nil ||
		rt.lastKey != key ||
		policy == domain.CodexContextPerDictation ||
		rt.forceReset
	var oldOrch *canvas.Orchestrator
	var doc *canvas.SubtitleDocument
	var orch *canvas.Orchestrator
	var epoch uint64
	reason := ""
	if needRecreate {
		if rt.forceReset {
			reason = "manual_reset"
		} else if rt.orch != nil && rt.lastKey != key {
			reason = "config_changed"
		}
		oldOrch = rt.orch
		prevEpoch := uint64(0)
		if rt.doc != nil {
			prevEpoch = rt.doc.Epoch()
		}
		doc = canvas.NewSubtitleDocument(sessionID, matcher,
			canvas.WithDocClock(c.now),
			canvas.WithDocChangeListener(func(snap domain.SubtitleCanvas) {
				c.onCanvasSnapshot(snap)
			}),
		)
		// Advance epoch monotonically past any previous runtime document.
		for doc.Epoch() <= prevEpoch {
			doc.Reset(sessionID)
		}
		epoch = doc.Epoch()
		withPaper := func(ctx context.Context, init canvas.SessionInit) (canvas.DriverSession, error) {
			driver, err := factory(ctx, init)
			if err != nil || driver == nil {
				return driver, err
			}
			return doc.WithPaperContext(driver), nil
		}
		orch = canvas.NewOrchestrator(doc, withPaper,
			canvas.WithOrchClock(c.now),
			canvas.WithSessionPrompt(promptIn),
			canvas.WithStatusCallback(func(ev canvas.StatusEvent) {
				if ev.Driver != "" {
					c.canvasMu.Lock()
					cur := c.activeCanvas
					c.canvasMu.Unlock()
					if cur != nil {
						cur.stateMu.Lock()
						cur.driver = ev.Driver
						cur.stateMu.Unlock()
					}
				}
				if ev.Error != nil && !errors.Is(ev.Error, context.Canceled) {
					log.Printf("live canvas agent turn failed error_type=%T", ev.Error)
				}
			}),
		)
		rt.doc = doc
		rt.orch = orch
		rt.lastKey = key
		rt.factory = factory
		rt.forceReset = false
	} else {
		doc = rt.doc
		orch = rt.orch
		doc.SetVocab(matcher)
		epoch = orch.ResetDocument(sessionID)
	}
	orch.SetPrompt(promptIn, reason)
	orch.SetTurnContext(c.observeUsage(ctx, rec, domain.UsageFeatureLivePolish))
	var seedSnap *domain.SubtitleCanvas
	if st := orch.AgentStatus(); st.TurnCount > 0 || st.Model != "" {
		snap := doc.Snapshot()
		seedSnap = cloneSubtitleCanvas(&snap)
	}
	rt.mu.Unlock()

	if oldOrch != nil {
		_ = oldOrch.Close()
	}

	driverName := string(domain.CanvasDriverAPI)
	if activeLLM.IsCodex() {
		driverName = string(domain.CanvasDriverCodex)
	}
	cs := &canvasSession{
		ctrl:       c,
		rec:        rec,
		runtime:    rt,
		doc:        doc,
		orch:       orch,
		epoch:      epoch,
		driverName: driverName,
		policy:     policy,
		seedSnap:   seedSnap,
		active:     true,
	}
	cs.feed = canvas.NewFeedPolicy(doc, c.deps.CanvasFeedConfig, func(seg domain.SubtitleSegment) {
		orch.Enqueue(seg.ID)
	})
	cs.feed.SetCanUpdateDraft(func(segID string) bool {
		return !orch.IsSegmentInFlight(segID)
	})
	return cs
}

// attachLiveCanvasLocked binds a prepared canvasSession to its recording and
// controller snapshot without performing any blocking work. Caller must hold c.mu.
func (c *Controller) attachLiveCanvasLocked(cs *canvasSession) {
	if cs == nil {
		return
	}
	// Track the currently active canvas session for document change callbacks.
	c.canvasMu.Lock()
	c.activeCanvas = cs
	c.canvasMu.Unlock()

	// Seed reused HUD metadata immediately so the capsule stays in sync once speech arrives.
	if cs.seedSnap != nil {
		c.snapshot.Capsule.Canvas = cloneSubtitleCanvas(cs.seedSnap)
	}
	if cs.rec != nil {
		cs.rec.canvas = cs
	}
}

func (cs *canvasSession) startTickLoop(ctx context.Context) {
	if cs == nil {
		return
	}
	cs.stateMu.Lock()
	if !cs.active || cs.reset || cs.tickStopped || cs.tickDone != nil {
		cs.stateMu.Unlock()
		return
	}
	tickCtx, tickStop := context.WithCancel(ctx)
	cs.tickStop = tickStop
	cs.tickDone = make(chan struct{})
	cs.ctrl.workersWg.Add(1)
	cs.stateMu.Unlock()
	go cs.runTickLoop(tickCtx)
}

func (c *Controller) onCanvasSnapshot(snap domain.SubtitleCanvas) {
	c.canvasMu.Lock()
	active := c.activeCanvas
	c.canvasMu.Unlock()
	if active == nil {
		return
	}
	if snap.Epoch != active.epoch {
		return
	}
	driver := snap.AgentStatus.Driver
	if driver != "" {
		active.stateMu.Lock()
		active.driver = driver
		active.stateMu.Unlock()
	}
	display := canvasDisplayText(snap)

	c.mu.Lock()
	defer c.mu.Unlock()
	rec := active.rec
	isRecording := c.rec == rec && !rec.cancelled
	isProcessing := c.procActive && c.canvasProcRec == rec
	if !isRecording && !isProcessing {
		return
	}
	if prev := c.snapshot.Capsule.Canvas; prev != nil && prev.Epoch == snap.Epoch && prev.DocVersion > snap.DocVersion {
		return
	}
	snapCopy := cloneSubtitleCanvas(&snap)
	c.snapshot.Capsule.Canvas = snapCopy
	c.snapshot.Capsule.PartialText = display
	c.publishLocked()
}

func (cs *canvasSession) runTickLoop(ctx context.Context) {
	defer cs.ctrl.workersWg.Done()
	defer close(cs.tickDone)
	ticker := time.NewTicker(cs.ctrl.canvasTickInterval())
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cs.feedMu.Lock()
			_, _ = cs.feed.Tick(cs.ctrl.now())
			cs.feedMu.Unlock()
		}
	}
}

func (cs *canvasSession) onPartial(fullText string, now time.Time) {
	if cs == nil {
		return
	}
	cs.stateMu.Lock()
	active := cs.active
	cs.stateMu.Unlock()
	if !active {
		return
	}
	cs.feedMu.Lock()
	fullText = cs.paperTail(fullText)
	_ = cs.feed.OnPartial(fullText, now)
	cs.feedMu.Unlock()
}

// Called under feedMu. FeedPolicy trims leading whitespace, so retain the
// first separator at the end of the locked text before feeding new speech.
func (cs *canvasSession) paperTail(full string) string {
	if cs.rec == nil || cs.rec.paper == nil {
		return full
	}
	edit := cs.rec.paper
	tail := edit.tail(full)
	if !edit.startedTail && strings.TrimSpace(tail) != "" {
		edit.startedTail = true
		sep := tail[:len(tail)-len(strings.TrimLeftFunc(tail, unicode.IsSpace))]
		if sep != "" && edit.text != "" {
			cs.doc.ApplyUserEdit(edit.text + sep)
		}
	}
	return tail
}

func (cs *canvasSession) stopTicker() {
	if cs == nil {
		return
	}
	cs.stateMu.Lock()
	cs.tickStopped = true
	tickStop := cs.tickStop
	tickDone := cs.tickDone
	cs.stateMu.Unlock()
	if tickStop != nil {
		tickStop()
	}
	if tickDone != nil {
		<-tickDone
	}
}

func (cs *canvasSession) interrupt() {
	if cs == nil {
		return
	}
	cs.stateMu.Lock()
	cs.skipped = true
	cs.stateMu.Unlock()
	if cs.orch != nil {
		_ = cs.orch.Interrupt()
	}
}

func (cs *canvasSession) currentDriver() string {
	if cs == nil {
		return ""
	}
	cs.stateMu.Lock()
	driver := cs.driver
	fallback := cs.driverName
	cs.stateMu.Unlock()
	if driver != "" {
		return driver
	}
	return fallback
}

func (cs *canvasSession) isSkipped() bool {
	if cs == nil {
		return false
	}
	cs.stateMu.Lock()
	defer cs.stateMu.Unlock()
	return cs.skipped
}

func (cs *canvasSession) shouldKeepWarm() bool {
	return cs != nil && cs.orch != nil && cs.policy == domain.CodexContextReuse
}

func (cs *canvasSession) resetOrchestrator() {
	if cs == nil || cs.orch == nil {
		return
	}
	if cs.runtime != nil {
		cs.runtime.lockAfterPendingReset()
		// Only reset the shared runtime if it still belongs to this session;
		// a newer recording may already have rotated or reset it.
		stillOwner := cs.runtime.orch == cs.orch && cs.doc != nil && cs.doc.Epoch() == cs.epoch
		if stillOwner {
			if cs.shouldKeepWarm() {
				cs.orch.ResetDocument("")
			} else {
				cs.orch.Reset("")
			}
		}
		cs.runtime.mu.Unlock()
		return
	}
	if cs.shouldKeepWarm() {
		cs.orch.ResetDocument("")
	} else {
		cs.orch.Reset("")
	}
}

func (cs *canvasSession) cancelAndReset() {
	if cs == nil {
		return
	}
	cs.stateMu.Lock()
	if cs.reset {
		cs.stateMu.Unlock()
		return
	}
	cs.active = false
	cs.reset = true
	cs.stateMu.Unlock()

	cs.stopTicker()
	cs.ctrl.clearActiveCanvas(cs)
	cs.resetOrchestrator()
	cs.feedMu.Lock()
	if cs.feed != nil {
		cs.feed.Reset()
	}
	cs.feedMu.Unlock()
}

func (cs *canvasSession) resetAsync() {
	if cs == nil {
		return
	}
	orch := cs.orch
	keepWarm := cs.shouldKeepWarm()
	rt := cs.runtime

	var prevDone chan struct{}
	done := make(chan struct{})
	if rt != nil {
		rt.mu.Lock()
		prevDone = rt.pendingReset
		rt.pendingReset = done
		rt.mu.Unlock()
	}

	run := func() {
		defer func() {
			if rt != nil {
				rt.mu.Lock()
				if rt.pendingReset == done {
					rt.pendingReset = nil
				}
				rt.mu.Unlock()
			}
			close(done)
		}()
		if prevDone != nil {
			<-prevDone
		}
		if orch != nil {
			if keepWarm {
				orch.ResetDocument("")
			} else {
				orch.Reset("")
			}
		}
		cs.feedMu.Lock()
		if cs.feed != nil {
			cs.feed.Reset()
		}
		cs.feedMu.Unlock()
	}

	if cs.ctrl != nil {
		cs.ctrl.workersWg.Add(1)
		go func() {
			defer cs.ctrl.workersWg.Done()
			run()
		}()
		return
	}
	go run()
}

var (
	spokenSelfEditStrongRe = regexp.MustCompile(`(?i)把前面|把刚才|把上一句|把上一段|把上面那|前面那个|前面那句|前面这段|前面一段|刚才说的|刚才那句|刚才那个|上一句不算|上一段不算|不算|撤回|撤销|重说|重新说|重新整理|整理成列表|改成列表|全删|全去掉|\b(?:scratch that|undo that|delete the previous|remove the previous|start over|never mind)\b`)
	spokenSelfEditRevRe    = regexp.MustCompile(`(?:不对|错了|算了|不是|口误|说错了).{0,8}(?:改成|改为|换成|删掉|删除|去掉|不用)`)
	spokenSelfEditTailRe   = regexp.MustCompile(`(?:把.{0,12}(?:删掉|去掉))|(?:(?:这句|这段|那个|那段|刚才|前面).{0,6}(?:删掉|删除|去掉|改成|改为|换成|不要))|(?:删掉吧|去掉吧|撤掉|不要了)`)
	multiPointCueRe        = regexp.MustCompile(`另外|还有就是|其次|第二|最后|顺便|除此之外|一方面|另一方面|(?:^|[^\d\.])[12][\.、](?:[^\d]|$)|\n`)
)

// hasSpokenSelfEditIntent detects spoken backtracking/self-edit commands
// (including trailing clauses not yet processed by a live Canvas turn) while
// avoiding false positives on normal engineering requirements like "把逻辑改成备选方案".
func hasSpokenSelfEditIntent(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	if spokenSelfEditStrongRe.MatchString(trimmed) || spokenSelfEditRevRe.MatchString(trimmed) {
		return true
	}
	runes := []rune(trimmed)
	tail := trimmed
	if len(runes) > 28 {
		tail = string(runes[len(runes)-28:])
	}
	return spokenSelfEditTailRe.MatchString(tail)
}

func normalizeCoverageText(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

// needsCanvasFinal reports whether release-key finalization should stay on the
// Canvas tool session (because a live self-edit occurred or the final utterance
// contains spoken self-edit / backtracking commands).
func (cs *canvasSession) needsCanvasFinal(finalRaw string) bool {
	if cs == nil || cs.doc == nil {
		return false
	}
	return cs.doc.HasSelfEdit() || hasSpokenSelfEditIntent(finalRaw)
}

func zeroLatencySegmentsReady(snap domain.SubtitleCanvas, rawNorm string) bool {
	if rawNorm == "" {
		return false
	}
	var rawConcat strings.Builder
	activeCount := 0
	for _, seg := range snap.Segments {
		if seg.State == domain.SegmentDeleted {
			continue
		}
		if seg.State != domain.SegmentEdited || strings.TrimSpace(seg.DisplayText) == "" || strings.ContainsRune(seg.DisplayText, '\uFFFD') {
			return false
		}
		activeCount++
		rawConcat.WriteString(seg.RawText)
	}
	if activeCount == 0 {
		return false
	}
	return normalizeCoverageText(rawConcat.String()) == rawNorm
}

// tryZeroLatencyCommit immediately commits a clean single-intent utterance
// (up to 65 runes) when live Canvas has already edited and covered 100% of
// finalRaw with no self-edits, multi-point cues, or structural reformatting scene.
func (cs *canvasSession) tryZeroLatencyCommit(finalRaw string, settings domain.Settings, target domain.ActiveAppContext, scene domain.Scene) (canvasCommitResult, bool) {
	if cs == nil || cs.doc == nil || cs.isSkipped() {
		return canvasCommitResult{}, false
	}
	if cs.rec != nil && cs.rec.visual != nil && cs.rec.visual.Count() > 0 {
		return canvasCommitResult{}, false
	}
	if settings.DisablePolishFastPath {
		return canvasCommitResult{}, false
	}
	if strings.TrimSpace(target.SelectedText) != "" {
		return canvasCommitResult{}, false
	}
	switch scene.Kind {
	case domain.SceneEmail, domain.SceneMeetingNotes, domain.SceneTranslation:
		return canvasCommitResult{}, false
	}
	switch scene.ID {
	case string(domain.SceneEmail), string(domain.SceneMeetingNotes), string(domain.SceneTranslation):
		return canvasCommitResult{}, false
	}
	trimmed := strings.TrimSpace(finalRaw)
	runes := utf8.RuneCountInString(trimmed)
	if trimmed == "" || runes > zeroLatencyCommitMaxRunes || strings.ContainsRune(trimmed, '\uFFFD') {
		return canvasCommitResult{}, false
	}
	if cs.doc.HasSelfEdit() || hasSpokenSelfEditIntent(trimmed) || revision.MatchString(trimmed) || multiPointCueRe.MatchString(trimmed) {
		return canvasCommitResult{}, false
	}

	rawNorm := normalizeCoverageText(trimmed)
	if !zeroLatencySegmentsReady(cs.doc.Snapshot(), rawNorm) {
		return canvasCommitResult{}, false
	}

	cs.stopTicker()
	// Re-verify after stopping the ticker in case a new Draft segment arrived concurrently.
	if !zeroLatencySegmentsReady(cs.doc.Snapshot(), rawNorm) {
		return canvasCommitResult{}, false
	}
	text := strings.TrimSpace(cs.doc.CommitText())
	if text == "" {
		return canvasCommitResult{}, false
	}
	finalSnap := cs.doc.Snapshot()
	cs.stateMu.Lock()
	alreadyReset := cs.reset
	driver := cs.driver
	if driver == "" {
		driver = finalSnap.AgentStatus.Driver
	}
	cs.active = false
	cs.reset = true
	cs.stateMu.Unlock()

	cs.ctrl.clearActiveCanvas(cs)
	if !alreadyReset {
		cs.resetAsync()
	}

	log.Printf("live canvas final_route=zero_latency_commit runes=%d", runes)
	return canvasCommitResult{
		text:         text,
		finalSnap:    finalSnap,
		edited:       true,
		finalApplied: true,
		driver:       driver,
	}, true
}

// abortForDirectPolish cleanly stops live Canvas and schedules asynchronous
// interrupt/reset so release-key finalization immediately starts slim pure-text
// polishDictation without blocking on live turn settle.
func (cs *canvasSession) abortForDirectPolish(finalRaw string) (skipped bool, fallbackText string) {
	if cs == nil {
		return false, finalRaw
	}
	cs.stopTicker()
	skipped = cs.isSkipped()
	fallbackText = finalRaw
	if skipped && cs.doc != nil {
		if committed := strings.TrimSpace(cs.doc.CommitText()); committed != "" {
			fallbackText = committed
		}
	}

	cs.stateMu.Lock()
	alreadyReset := cs.reset
	cs.active = false
	cs.reset = true
	cs.stateMu.Unlock()

	cs.ctrl.clearActiveCanvas(cs)
	if !alreadyReset {
		cs.resetAsync()
	}
	log.Printf("live canvas final_route=direct_polish skipped=%t runes=%d", skipped, utf8.RuneCountInString(strings.TrimSpace(finalRaw)))
	return skipped, fallbackText
}

type canvasCommitResult struct {
	text           string
	finalSnap      domain.SubtitleCanvas
	skipped        bool
	edited         bool
	finalApplied   bool
	requestFullASR bool
	hasSelfEdit    bool
	driver         string
	flushErr       error
}

func (cs *canvasSession) flushAndCommit(ctx context.Context, finalRaw string) canvasCommitResult {
	return cs.flushFinal(ctx, finalRaw, false)
}

func (cs *canvasSession) flushAndCommitWithReplay(ctx context.Context, finalRaw string, allowFullASRReplay bool) canvasCommitResult {
	return cs.flushFinal(ctx, finalRaw, allowFullASRReplay)
}

func (cs *canvasSession) replaceDraftForReplay(fullText string) {
	if cs == nil || cs.doc == nil {
		return
	}
	cs.feedMu.Lock()
	if cs.feed != nil {
		cs.feed.Reset()
	}
	cs.feedMu.Unlock()
	cs.doc.ReplaceWithDraft(fullText)
}

func (cs *canvasSession) flushAfterReplay(ctx context.Context, reTransText string) canvasCommitResult {
	if cs == nil {
		return canvasCommitResult{text: reTransText}
	}
	if strings.TrimSpace(reTransText) != "" {
		cs.replaceDraftForReplay(reTransText)
	}
	return cs.flushFinal(ctx, "", false)
}

func (cs *canvasSession) flushFinal(ctx context.Context, finalRaw string, allowFullASRReplay bool) canvasCommitResult {
	if cs == nil {
		return canvasCommitResult{text: finalRaw}
	}
	cs.stopTicker()

	started := time.Now()
	if cs.rec != nil && cs.rec.visual != nil && cs.rec.visual.Count() > 0 {
		imgs := cs.rec.visual.Images()
		cs.rec.ocrMu.Lock()
		ocrText := cs.rec.ocrText
		cs.rec.ocrMu.Unlock()
		cs.orch.SetFinalVisualContext(imgs, CombineScreenContext(VisualMarkers(imgs), ocrText))
	} else {
		cs.orch.SetFinalVisualContext(nil, "")
	}
	cs.orch.BeginFinalWithOptions(allowFullASRReplay)
	// Feed final STT transcript safely so trailing words are included without duplicating frozen text.
	if strings.TrimSpace(finalRaw) != "" {
		cs.feedMu.Lock()
		finalRaw = cs.paperTail(finalRaw)
		_ = cs.feed.OnFinal(finalRaw, cs.ctrl.now())
		cs.feedMu.Unlock()
	}
	cs.feedMu.Lock()
	_, _ = cs.feed.Flush()
	cs.feedMu.Unlock()

	var flushErr error
	if cs.isSkipped() {
		_ = cs.orch.Interrupt()
	} else {
		budget := cs.ctrl.canvasFlushBudget(cs.doc.Snapshot())
		flushErr = cs.orch.Flush(ctx, budget)
		if flushErr != nil {
			_ = cs.orch.Interrupt()
		}
	}

	skipped := cs.isSkipped()
	if !skipped && flushErr == nil && allowFullASRReplay && cs.orch.RequestFullASR() {
		cs.stateMu.Lock()
		driver := cs.driver
		if driver == "" {
			driver = cs.doc.Snapshot().AgentStatus.Driver
		}
		cs.stateMu.Unlock()
		log.Printf("live canvas final_route=request_full_asr elapsed_ms=%d", time.Since(started).Milliseconds())
		return canvasCommitResult{
			requestFullASR: true,
			driver:         driver,
		}
	}

	text := cs.doc.CommitText()
	finalSnap := cs.doc.Snapshot()
	hasSelfEdit := cs.doc.HasSelfEdit()
	edited := false
	for _, seg := range finalSnap.Segments {
		if seg.State == domain.SegmentDeleted || seg.State == domain.SegmentEdited || (seg.State == domain.SegmentCommitted && seg.DisplayText != seg.RawText) {
			edited = true
			break
		}
	}
	rawTrimmed := strings.TrimSpace(finalRaw)
	rawRunes := utf8.RuneCountInString(rawTrimmed)
	textRunes := utf8.RuneCountInString(strings.TrimSpace(text))
	selfEditIntent := hasSpokenSelfEditIntent(rawTrimmed)
	if !edited && !hasSelfEdit && strings.TrimSpace(text) == "" {
		text = finalRaw
		textRunes = rawRunes
	} else if !skipped && rawRunes > 0 && textRunes == 0 && !hasSelfEdit && !selfEditIntent {
		log.Printf("live canvas fallback: empty_final_output raw_runes=%d edited=%t", rawRunes, edited)
		text = finalRaw
		textRunes = rawRunes
	}
	if !skipped && rawRunes >= 40 && 3*textRunes < rawRunes {
		replaceAllSeen := false
		for _, diff := range finalSnap.RecentDiffs {
			if diff.Op == "replace_all" {
				replaceAllSeen = true
				break
			}
		}
		log.Printf("live canvas warning: final_output_shrunk raw_runes=%d out_runes=%d ratio=%.2f edited=%t self_edit=%t self_edit_intent=%t replace_all=%t",
			rawRunes, textRunes, float64(textRunes)/float64(rawRunes), edited, hasSelfEdit, selfEditIntent, replaceAllSeen)
	}
	finalApplied := !skipped && flushErr == nil && cs.orch.FinalApplied()
	log.Printf("live canvas final_applied=%t final_timeout=%t elapsed_ms=%d skipped=%t edited=%t self_edit=%t",
		finalApplied, errors.Is(flushErr, context.DeadlineExceeded), time.Since(started).Milliseconds(), skipped, edited, hasSelfEdit)
	cs.stateMu.Lock()
	driver := cs.driver
	if driver == "" {
		driver = finalSnap.AgentStatus.Driver
	}
	cs.active = false
	cs.reset = true
	cs.lastErr = flushErr
	cs.stateMu.Unlock()

	cs.ctrl.clearActiveCanvas(cs)
	cs.resetOrchestrator()
	cs.feedMu.Lock()
	if cs.feed != nil {
		cs.feed.Reset()
	}
	cs.feedMu.Unlock()
	return canvasCommitResult{
		text:         text,
		finalSnap:    finalSnap,
		skipped:      skipped,
		edited:       edited,
		finalApplied: finalApplied,
		hasSelfEdit:  hasSelfEdit,
		driver:       driver,
		flushErr:     flushErr,
	}
}

// ResetCanvasSession closes the warm live-canvas driver thread and clears its
// HUD metrics so the next turn starts a fresh conversation context. While a
// recording is active, in-flight subtitle text on screen is preserved.
func (c *Controller) ResetCanvasSession(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.canvasMu.Lock()
	active := c.activeCanvas
	rt := c.canvasRT
	c.canvasMu.Unlock()

	if active != nil && active.orch != nil {
		active.orch.ResetSession()
		return nil
	}
	if rt != nil {
		rt.lockAfterPendingReset()
		rt.forceReset = true
		orch := rt.orch
		rt.mu.Unlock()
		if orch != nil {
			orch.Reset("")
		}
	}
	c.mu.Lock()
	if c.snapshot.Capsule.Canvas != nil {
		cp := cloneSubtitleCanvas(c.snapshot.Capsule.Canvas)
		cp.AgentStatus.TurnCount = 0
		cp.AgentStatus.ContextTokens = 0
		cp.AgentStatus.CacheHitPct = -1
		cp.AgentStatus.PreviousUsage = false
		c.snapshot.Capsule.Canvas = cp
		c.publishLocked()
	}
	c.mu.Unlock()
	return nil
}

func (c *Controller) clearActiveCanvas(cs *canvasSession) {
	c.canvasMu.Lock()
	if c.activeCanvas == cs {
		c.activeCanvas = nil
	}
	c.canvasMu.Unlock()
}

func (c *Controller) closeCanvasRuntime() {
	c.canvasMu.Lock()
	rt := c.canvasRT
	c.canvasRT = nil
	c.activeCanvas = nil
	c.canvasMu.Unlock()
	if rt != nil {
		rt.lockAfterPendingReset()
		orch := rt.orch
		rt.orch = nil
		rt.doc = nil
		rt.mu.Unlock()
		if orch != nil {
			_ = orch.Close()
		}
	}
}

func (c *Controller) learnCanvasVocabularyAsync(snap domain.SubtitleCanvas) {
	learner, ok := c.deps.Vocabulary.(interface {
		LearnExtracted([]string, map[string]string) error
	})
	if !ok || len(snap.Segments) == 0 {
		return
	}
	terms, corrections := canvas.ExtractLearnable(snap.Segments)
	if len(terms) == 0 && len(corrections) == 0 {
		return
	}
	c.workersWg.Add(1)
	go func() {
		defer c.workersWg.Done()
		if err := learner.LearnExtracted(terms, corrections); err != nil {
			log.Printf("learn live canvas vocabulary: %v", err)
		}
	}()
}

func canvasDisplayText(snap domain.SubtitleCanvas) string {
	var b strings.Builder
	for _, seg := range snap.Segments {
		if seg.State == domain.SegmentDeleted {
			continue
		}
		if seg.DisplayText != "" {
			b.WriteString(seg.DisplayText)
		} else {
			b.WriteString(seg.RawText)
		}
	}
	return b.String()
}

func cloneSubtitleCanvas(src *domain.SubtitleCanvas) *domain.SubtitleCanvas {
	if src == nil {
		return nil
	}
	cp := *src
	if len(src.Segments) > 0 {
		cp.Segments = make([]domain.SubtitleSegment, len(src.Segments))
		for i, seg := range src.Segments {
			sc := seg
			if len(seg.Terms) > 0 {
				sc.Terms = make([]domain.CanvasTermAnnotation, len(seg.Terms))
				copy(sc.Terms, seg.Terms)
			}
			if len(seg.Spans) > 0 {
				sc.Spans = make([]domain.CanvasSpan, len(seg.Spans))
				copy(sc.Spans, seg.Spans)
			}
			cp.Segments[i] = sc
		}
	}
	if len(src.RecentDiffs) > 0 {
		cp.RecentDiffs = make([]domain.CanvasDiffEvent, len(src.RecentDiffs))
		copy(cp.RecentDiffs, src.RecentDiffs)
	}
	return &cp
}

var _ domain.HarnessHistoryReader = (*Controller)(nil)

func (c *Controller) ListHarnessSessions(ctx context.Context, limit, offset int) ([]domain.HarnessSession, error) {
	reader, ok := c.deps.Store.(domain.HarnessHistoryReader)
	if !ok {
		return nil, domain.ErrInvalidConfig
	}
	return reader.ListHarnessSessions(ctx, limit, offset)
}

func (c *Controller) GetHarnessSessionTurns(ctx context.Context, sessionID string) ([]domain.HarnessTurn, error) {
	reader, ok := c.deps.Store.(domain.HarnessHistoryReader)
	if !ok {
		return nil, domain.ErrInvalidConfig
	}
	return reader.GetHarnessSessionTurns(ctx, sessionID)
}

func linkHarnessTurns(store domain.HarnessHistoryStore, turns []string, id int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, turn := range turns {
		if err := store.LinkHarnessTurn(ctx, turn, id); err != nil {
			log.Printf("link harness turn: %T", err)
		}
	}
}
