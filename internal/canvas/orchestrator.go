package canvas

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
)

// SessionInit supplies immutable session-scoped prompts and tools to a driver.
type SessionInit struct {
	RotationReason        string
	SessionID             string
	BaseInstructions      string
	DeveloperInstructions string
	Tools                 []ToolSpec
	VocabTerms            []string
}

// DeltaTurn represents one coalesced batch of sealed segments dispatched to a driver.
type DeltaTurn struct {
	SceneID            string
	outputText         func() string
	Context            string
	ScreenContext      string
	Images             []domain.ImageAttachment
	RecentSegments     []domain.SubtitleSegment
	Epoch              uint64
	DocVersion         uint64
	Final              bool
	AllowFullASRReplay bool
	Segments           []domain.SubtitleSegment
}

// ToolCallHandler executes a tool callback from a driver against the local document.
type ToolCallHandler func(ctx context.Context, tool string, args json.RawMessage) (resp json.RawMessage, ok bool)

// TurnMeta summarizes driver execution metadata for observability and fallback.
type TurnMeta struct {
	ContextTokens    int64
	CacheUnknown     bool
	EstimatedTokens  bool
	Driver           string
	Model            string
	EarlyExit        bool
	InputTokens      int64
	CachedTokens     int64
	CacheWriteTokens int64
	OutputTokens     int64
	ReasoningTokens  int64
	DurationMS       int64
	PatchedSegIDs    []string
	RequestFullASR   bool
}

// DriverSession represents a single stateful session with either Codex or API.
type DriverSession interface {
	RunTurn(ctx context.Context, turn DeltaTurn, onTool ToolCallHandler) (TurnMeta, error)
	Interrupt() error
	Close() error
	DriverName() string
}

// DriverFactory creates a fresh DriverSession for a canvas session.
type DriverFactory func(ctx context.Context, init SessionInit) (DriverSession, error)

// StatusEvent reports orchestrator lifecycle updates (e.g., turns, errors, resets).
type StatusEvent struct {
	Busy      bool
	Driver    string
	TargetSeg string
	BatchSize int
	Error     error
}

// OrchestratorOption configures an Orchestrator.
type OrchestratorOption func(*Orchestrator)

// WithStatusCallback registers a callback fired on orchestrator status changes.
func WithStatusCallback(fn func(StatusEvent)) OrchestratorOption {
	return func(o *Orchestrator) {
		o.onStatus = fn
	}
}

// WithSessionPrompt customizes the initial prompt builder for a session.
func WithSessionPrompt(in PromptInput) OrchestratorOption {
	return func(o *Orchestrator) {
		o.promptInput = in
	}
}

// WithTurnTimeout sets the maximum wall-clock duration for a single agent turn.
func WithTurnTimeout(d time.Duration) OrchestratorOption {
	return func(o *Orchestrator) {
		if d > 0 {
			o.turnTimeout = d
		}
	}
}

// WithOrchClock overrides the wall clock used for idle TTL checks.
func WithOrchClock(now func() time.Time) OrchestratorOption {
	return func(o *Orchestrator) {
		if now != nil {
			o.now = now
		}
	}
}

const (
	defaultTurnTimeout      = 12 * time.Second
	turnCancelGrace         = 300 * time.Millisecond
	maxRolloverSeedSegments = 3
	DefaultFinalFlushBudget = 4500 * time.Millisecond
)

func sessionDirty(sess DriverSession) bool {
	if sess == nil {
		return false
	}
	if d, ok := sess.(interface{ Dirty() bool }); ok && d.Dirty() {
		return true
	}
	if h, ok := sess.(interface{ Healthy() bool }); ok && !h.Healthy() {
		return true
	}
	return false
}

// Orchestrator enforces strict single-flight coalesced dispatch (max_in_flight = 1)
// from sealed SubtitleDocument segments to the active DriverSession.
type Orchestrator struct {
	doc         *SubtitleDocument
	factory     DriverFactory
	promptInput PromptInput
	turnTimeout time.Duration
	onStatus    func(StatusEvent)
	now         func() time.Time

	mu                    sync.Mutex
	session               DriverSession
	nextRotationReason    string
	turnParent            context.Context
	sessionDriver         string
	sessionModel          string
	pending               []string
	pendingSet            map[string]bool
	inFlightIDs           map[string]bool
	inFlight              bool
	liveDone              chan struct{}
	finalApplied          bool
	allowFullASRReplay    bool
	requestFullASR        bool
	finalImages           []domain.ImageAttachment
	finalScreenContext    string
	finalMode             bool
	collectingFinal       bool
	turnsRun              int
	cumulativeInputTokens int64
	sessionInitTokens     int64
	lastInputTokens       int
	consecutiveSlowTurns  int
	lastCacheHitPct       int
	previousUsage         bool
	lastTurnAt            time.Time
	lastErr               error
	turnCancel            context.CancelFunc
	closed                bool

	wake chan struct{}
	done chan struct{}
	idle *sync.Cond
}

// NewOrchestrator starts a single-flight coalescing orchestrator loop for doc.
func NewOrchestrator(doc *SubtitleDocument, factory DriverFactory, opts ...OrchestratorOption) *Orchestrator {
	o := &Orchestrator{
		doc:             doc,
		turnParent:      context.Background(),
		factory:         factory,
		turnTimeout:     defaultTurnTimeout,
		now:             time.Now,
		lastCacheHitPct: -1,
		pendingSet:      make(map[string]bool),
		inFlightIDs:     make(map[string]bool),
		wake:            make(chan struct{}, 1),
		done:            make(chan struct{}),
	}
	o.idle = sync.NewCond(&o.mu)
	for _, opt := range opts {
		if opt != nil {
			opt(o)
		}
	}
	go o.loop()
	return o
}

// IsSegmentInFlight reports whether segID is currently being processed by an active turn.
func (o *Orchestrator) IsSegmentInFlight(segID string) bool {
	if segID == "" {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.inFlightIDs[segID]
}

// Enqueue schedules a sealed segment ID for the next coalesced turn.
// Non-blocking and safe to call while a turn is already in flight.
func (o *Orchestrator) Enqueue(segID string) {
	if segID == "" {
		return
	}
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return
	}
	if !o.pendingSet[segID] {
		o.pendingSet[segID] = true
		o.pending = append(o.pending, segID)
	}
	o.mu.Unlock()
	o.signal()
}

// SetFinalVisualContext registers screenshots and optional OCR/screen context
// attached to the upcoming Final turn only (live turns omit images to save tokens).
func (o *Orchestrator) SetFinalVisualContext(images []domain.ImageAttachment, screenCtx string) {
	o.mu.Lock()
	if len(images) > 0 {
		cp := make([]domain.ImageAttachment, len(images))
		for i, img := range images {
			cp[i] = img
			cp[i].Data = append([]byte(nil), img.Data...)
		}
		o.finalImages = cp
	} else {
		o.finalImages = nil
	}
	o.finalScreenContext = screenCtx
	o.mu.Unlock()
}

// BeginFinal holds dispatch while the feed seals the last words. Flush then
// schedules the complete draft, even if all live batches have already drained.
func (o *Orchestrator) BeginFinal() {
	o.BeginFinalWithOptions(false)
}

// BeginFinalWithOptions behaves like BeginFinal and additionally controls
// whether the active session agent may request one full-audio ASR replay on
// the upcoming final turn.
func (o *Orchestrator) BeginFinalWithOptions(allowFullASRReplay bool) {
	o.mu.Lock()
	o.collectingFinal = true
	o.finalApplied = false
	o.requestFullASR = false
	o.allowFullASRReplay = allowFullASRReplay
	if o.liveDone != nil && o.turnCancel != nil {
		o.turnCancel()
	}
	o.mu.Unlock()
	o.doc.setFinalizing(true)
}

// FinalApplied reports whether the final turn successfully patched every segment.
func (o *Orchestrator) FinalApplied() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.finalApplied
}

// RequestFullASR reports whether the active session agent requested a full-audio
// ASR replay during the most recent final turn.
func (o *Orchestrator) RequestFullASR() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.requestFullASR
}

// Flush marks the current queued batch as final and waits up to timeout for
// all pending and in-flight work to settle. On timeout it interrupts the active
// turn and returns gracefully without losing any text.
func (o *Orchestrator) Flush(ctx context.Context, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = DefaultFinalFlushBudget
	}
	o.mu.Lock()
	var preempted <-chan struct{}
	if o.closed {
		o.mu.Unlock()
		return nil
	}
	if o.collectingFinal {
		o.lastErr = nil
		preempted = o.liveDone
		o.pending = nil
		clear(o.pendingSet)
		for _, seg := range o.doc.Snapshot().Segments {
			if seg.State == domain.SegmentDraft || seg.State == domain.SegmentEdited {
				o.pending = append(o.pending, seg.ID)
				o.pendingSet[seg.ID] = true
			}
		}
		o.collectingFinal = false
	}
	o.finalMode = true
	o.mu.Unlock()
	defer o.doc.setFinalizing(false)
	o.signal()

	// Keep the bounded cancellation grace outside the final pass budget.
	if preempted != nil {
		select {
		case <-preempted:
		case <-time.After(turnCancelGrace + 50*time.Millisecond):
		case <-ctx.Done():
			_ = o.interruptAndDrop("error_recovery")
			return ctx.Err()
		}
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	finished := make(chan struct{})
	go func() {
		o.mu.Lock()
		for !o.closed && (o.inFlight || len(o.pending) > 0) {
			o.idle.Wait()
		}
		o.mu.Unlock()
		close(finished)
	}()

	select {
	case <-finished:
		o.mu.Lock()
		o.finalMode = false
		err := o.lastErr
		o.mu.Unlock()
		return err
	case <-waitCtx.Done():
		_ = o.interruptAndDrop("error_recovery")
		return waitCtx.Err()
	}
}

// Interrupt cancels the in-flight turn (if any) and clears pending segments.
// If the underlying session is left dirty/unsettled after interrupting, it is
// dropped and closed so the next turn starts on a fresh clean thread.
func (o *Orchestrator) Interrupt() error {
	o.mu.Lock()
	cancel := o.turnCancel
	sess := o.session
	o.pending = nil
	clear(o.pendingSet)
	o.collectingFinal = false
	o.allowFullASRReplay = false
	o.requestFullASR = false
	o.idle.Broadcast()
	o.finalMode = false
	status := o.statusSnapshotLocked(false, "", "")
	o.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	var err error
	if sess != nil {
		err = sess.Interrupt()
	}

	dropDirty := sess != nil && (err != nil || sessionDirty(sess))
	if dropDirty {
		reason := "error_recovery"
		o.mu.Lock()
		if o.session == sess {
			prevDriver := o.sessionDriver
			o.resetSessionStateLocked()
			o.sessionDriver = prevDriver
			o.nextRotationReason = reason
			status = o.statusSnapshotLocked(false, "", "")
		}
		o.mu.Unlock()
		_ = sess.Close()
	}

	o.doc.setFinalizing(false)
	o.doc.SetAgentStatus(status)
	o.emitStatus(StatusEvent{Busy: false, Driver: status.Driver})
	return err
}

// interruptAndDrop cancels any active turn and unconditionally detaches and
// closes the current session so subsequent turns open a fresh clean thread.
func (o *Orchestrator) interruptAndDrop(reason string) error {
	o.mu.Lock()
	cancel := o.turnCancel
	sess := o.session
	prevDriver := o.sessionDriver
	o.pending = nil
	clear(o.pendingSet)
	o.collectingFinal = false
	o.allowFullASRReplay = false
	o.requestFullASR = false
	o.finalMode = false
	if sess != nil {
		o.resetSessionStateLocked()
		o.sessionDriver = prevDriver
		o.nextRotationReason = reason
	}
	o.idle.Broadcast()
	status := o.statusSnapshotLocked(false, "", "")
	o.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	var err error
	if sess != nil {
		err = sess.Interrupt()
		_ = sess.Close()
	}
	o.doc.setFinalizing(false)
	o.doc.SetAgentStatus(status)
	o.emitStatus(StatusEvent{Busy: false, Driver: status.Driver})
	return err
}

// Reset interrupts active work, closes the current driver session so the next
// turn starts a fresh isolated thread, clears pending queues, and increments epoch.
func (o *Orchestrator) Reset(sessionID string) uint64 {
	_ = o.Interrupt()

	o.mu.Lock()
	sess := o.session
	o.resetSessionStateLocked()
	o.lastErr = nil
	o.mu.Unlock()

	if sess != nil {
		_ = sess.Close()
	}
	return o.doc.Reset(sessionID)
}

// ResetDocument clears the subtitle document and increments epoch while keeping
// the underlying driver session and cumulative HUD metrics warm for reuse.
func (o *Orchestrator) ResetDocument(sessionID string) uint64 {
	_ = o.Interrupt()

	ep := o.doc.Reset(sessionID)
	o.mu.Lock()
	o.previousUsage = o.lastInputTokens > 0
	o.turnParent = context.Background()
	status := o.statusSnapshotLocked(false, "", "")
	o.mu.Unlock()
	if status.Driver != "" || status.Model != "" || status.TurnCount > 0 {
		o.doc.SetAgentStatus(status)
	}
	return ep
}

// ResetSession closes the active driver session and zeroes HUD metrics without
// wiping in-flight subtitle text on screen.
func (o *Orchestrator) ResetSession() {
	o.mu.Lock()
	cancel := o.turnCancel
	sess := o.session
	o.pending = nil
	clear(o.pendingSet)
	o.collectingFinal = false
	o.allowFullASRReplay = false
	o.requestFullASR = false
	o.idle.Broadcast()
	o.finalMode = false
	prevDriver := o.sessionDriver
	prevModel := o.sessionModel
	o.resetSessionStateLocked()
	o.sessionDriver = prevDriver
	o.sessionModel = prevModel
	o.nextRotationReason = "manual_reset"
	o.lastErr = nil
	status := domain.AgentCanvasStatus{
		Busy:        false,
		Driver:      prevDriver,
		Model:       prevModel,
		CacheHitPct: -1,
	}
	o.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if sess != nil {
		_ = sess.Interrupt()
		_ = sess.Close()
	}
	o.doc.SetAgentStatus(status)
	o.emitStatus(StatusEvent{Busy: false, Driver: prevDriver})
}

func (o *Orchestrator) resetSessionStateLocked() {
	o.session = nil
	o.sessionDriver = ""
	o.sessionModel = ""
	o.turnsRun = 0
	o.cumulativeInputTokens = 0
	o.sessionInitTokens = 0
	o.lastInputTokens = 0
	o.consecutiveSlowTurns = 0
	o.previousUsage = false
	o.lastCacheHitPct = -1
	o.lastTurnAt = time.Time{}
}

// SetTurnContext binds usage observation to this recording, even on a warm thread.
func (o *Orchestrator) SetTurnContext(ctx context.Context) {
	o.mu.Lock()
	o.turnParent = context.WithoutCancel(ctx)
	o.mu.Unlock()
}

func (o *Orchestrator) SetPrompt(in PromptInput, reason string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.promptInput = in
	if reason != "" {
		o.nextRotationReason = reason
	}
}

func (o *Orchestrator) rotationReasonLocked(now time.Time) string {
	if o.session == nil {
		return ""
	}
	if !o.lastTurnAt.IsZero() && now.Sub(o.lastTurnAt) >= codexrpc.MaxSessionIdleTTL {
		return "idle_expired"
	}
	if sessionDirty(o.session) {
		return "error_recovery"
	}
	if o.turnsRun >= codexrpc.MaxSessionTurns {
		return "turn_limit"
	}
	if o.lastInputTokens >= codexrpc.MaxSessionInputTokens {
		return "token_limit"
	}
	if o.consecutiveSlowTurns >= codexrpc.SlowLatencyConsecutiveTurns && int64(o.lastInputTokens) >= codexrpc.SlowLatencyInputTokens {
		return "slow_latency"
	}
	return ""
}

// ShouldRotate reports whether the warm driver session has exceeded turn,
// token, or idle limits and should be replaced with a fresh thread.
func (o *Orchestrator) ShouldRotate(now time.Time) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return !o.inFlight && o.rotationReasonLocked(now) != ""
}

func (o *Orchestrator) statusSnapshotLocked(busy bool, targetSeg, labelKey string) domain.AgentCanvasStatus {
	return domain.AgentCanvasStatus{
		Busy:          busy,
		Driver:        o.sessionDriver,
		TargetSeg:     targetSeg,
		LabelKey:      labelKey,
		Model:         o.sessionModel,
		TurnCount:     o.turnsRun,
		ContextTokens: o.lastInputTokens,
		CacheHitPct:   o.lastCacheHitPct,
		PreviousUsage: o.previousUsage || (busy && o.lastInputTokens > 0),
	}
}

// AgentStatus returns the latest session status and live token/cache metrics.
func (o *Orchestrator) AgentStatus() domain.AgentCanvasStatus {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.statusSnapshotLocked(o.inFlight, "", "")
}

// Close shuts down the orchestrator loop and closes any active driver session.
func (o *Orchestrator) Close() error {
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return nil
	}
	o.closed = true
	cancel := o.turnCancel
	sess := o.session
	o.session = nil
	o.pending = nil
	clear(o.pendingSet)
	o.idle.Broadcast()
	o.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	o.signal()
	<-o.done
	if sess != nil {
		return sess.Close()
	}
	return nil
}

// Snapshot returns a copy of the underlying SubtitleDocument snapshot.
func (o *Orchestrator) Snapshot() domain.SubtitleCanvas {
	return o.doc.Snapshot()
}

// TurnCount returns the number of dispatched turns in the current session.
func (o *Orchestrator) TurnCount() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.turnsRun
}

// LastError returns the most recent driver error (if any).
func (o *Orchestrator) LastError() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.lastErr
}

func (o *Orchestrator) signal() {
	select {
	case o.wake <- struct{}{}:
	default:
	}
}

func (o *Orchestrator) emitStatus(ev StatusEvent) {
	if o.onStatus != nil {
		o.onStatus(ev)
	}
}

func (o *Orchestrator) loop() {
	defer close(o.done)
	for {
		batch, isFinal, ok := o.drainBatch()
		if !ok {
			select {
			case <-o.wake:
				continue
			}
		}
		if batch == nil {
			// Closed.
			return
		}
		o.executeTurn(batch, isFinal)
	}
}

func (o *Orchestrator) drainBatch() ([]string, bool, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return nil, false, true
	}
	if o.collectingFinal || len(o.pending) == 0 {
		o.idle.Broadcast()
		return nil, false, false
	}
	batch := make([]string, len(o.pending))
	copy(batch, o.pending)
	o.pending = o.pending[:0]
	clear(o.pendingSet)
	isFinal := o.finalMode
	o.inFlight = true
	if !isFinal {
		o.liveDone = make(chan struct{})
	}
	return batch, isFinal, true
}

func (o *Orchestrator) executeTurn(batchIDs []string, isFinal bool) {
	defer func() {
		o.mu.Lock()
		o.inFlight = false
		if o.liveDone != nil {
			close(o.liveDone)
			o.liveDone = nil
		}
		clear(o.inFlightIDs)
		o.turnCancel = nil
		if len(o.pending) == 0 {
			o.idle.Broadcast()
		}
		o.mu.Unlock()
	}()

	epoch := o.doc.Epoch()
	docVer := o.doc.DocVersion()
	segs := make([]domain.SubtitleSegment, 0, len(batchIDs))
	activeBatchIDs := make([]string, 0, len(batchIDs))
	for _, id := range batchIDs {
		seg, exists := o.doc.Segment(id)
		if !exists || seg.State == domain.SegmentListening || seg.State == domain.SegmentCommitted || seg.State == domain.SegmentDeleted {
			continue
		}
		segs = append(segs, seg)
		activeBatchIDs = append(activeBatchIDs, id)
	}
	if len(segs) == 0 {
		return
	}

	o.mu.Lock()
	turnCtx, cancel := context.WithTimeout(o.turnParent, o.turnTimeout)
	defer cancel()
	// BeginFinal can win the lock between drainBatch and context registration.
	if o.closed || (!isFinal && (o.collectingFinal || o.finalMode)) {
		o.mu.Unlock()
		return
	}
	o.turnCancel = cancel
	clear(o.inFlightIDs)
	for _, id := range activeBatchIDs {
		o.inFlightIDs[id] = true
	}
	sess := o.session
	reason := o.rotationReasonLocked(o.now())
	rotate := reason != ""
	if rotate {
		o.resetSessionStateLocked()
	}
	if sess == nil && reason == "" {
		reason = o.nextRotationReason
		if reason == "" {
			reason = "cold_start"
		}
	}
	o.nextRotationReason = ""
	o.lastTurnAt = o.now()
	prompt := o.promptInput
	allowReplay := isFinal && o.allowFullASRReplay
	var turnImages []domain.ImageAttachment
	turnScreenCtx := ""
	if isFinal {
		turnImages = o.finalImages
		turnScreenCtx = o.finalScreenContext
	}
	o.mu.Unlock()

	if rotate && sess != nil {
		_ = sess.Close()
		sess = nil
	}

	var seed []domain.SubtitleSegment
	if sess == nil {
		if o.factory == nil {
			return
		}
		snap := o.doc.Snapshot()
		init := buildSessionInit(snap.SessionID, prompt)
		init.RotationReason = reason
		o.mu.Lock()
		seed = recentEditedSeed(snap.Segments, o.inFlightIDs, maxRolloverSeedSegments)
		o.mu.Unlock()
		created, err := o.factory(turnCtx, init)
		if err != nil {
			o.mu.Lock()
			o.nextRotationReason = "error_recovery"
			o.lastErr = err
			o.mu.Unlock()
			o.emitStatus(StatusEvent{Busy: false, Error: err})
			return
		}
		initModel := ""
		if md, ok := created.(interface{ ModelDisplayName() string }); ok {
			initModel = md.ModelDisplayName()
		}
		o.mu.Lock()
		if o.closed {
			o.mu.Unlock()
			_ = created.Close()
			return
		}
		o.session = created
		o.sessionDriver = created.DriverName()
		o.sessionInitTokens = codexrpc.EstimateInitTokens(init.BaseInstructions, init.DeveloperInstructions, init.Tools)
		if initModel != "" {
			o.sessionModel = initModel
		}
		sess = created
		o.mu.Unlock()
	}

	driver := sess.DriverName()
	targetSeg := segs[len(segs)-1].ID
	o.mu.Lock()
	o.sessionDriver = driver
	label := "capsule.canvasCalibrating"
	if isFinal {
		label = "capsule.canvasFinalizing"
	}
	busyStatus := o.statusSnapshotLocked(true, targetSeg, label)
	o.mu.Unlock()
	o.doc.SetAgentStatus(busyStatus)
	o.emitStatus(StatusEvent{
		Busy:      true,
		Driver:    driver,
		TargetSeg: targetSeg,
		BatchSize: len(segs),
	})

	allBatchAlreadyEdited := len(segs) > 0
	for _, seg := range segs {
		if seg.State != domain.SegmentEdited {
			allBatchAlreadyEdited = false
			break
		}
	}

	exec := NewToolExecutor(o.doc, driver)
	exec.WithBatch(epoch, activeBatchIDs)
	exec.WithReplayAllowed(allowReplay)
	exec.WithFinal(isFinal)
	var patchMu sync.Mutex
	execApplied := make(map[string]bool, len(activeBatchIDs))
	execCleanPatch := false
	execRequestFullASR := false
	var execToolEstTokens int64
	guardedExec := func(c context.Context, tool string, args json.RawMessage) (json.RawMessage, bool) {
		if turnCtx.Err() != nil || c.Err() != nil {
			return json.RawMessage(`{"ok":false,"error":"turn_expired"}`), false
		}
		resp, ok := exec.Execute(c, tool, args)
		patchMu.Lock()
		execToolEstTokens += codexrpc.EstimateToolCallTokens(tool, args, resp)
		if tool == "subtitle_patch" {
			parsed, appliedCount, valid := recordAppliedSegs(resp, execApplied)
			if valid && parsed.OK && parsed.RequestFullASR {
				execRequestFullASR = true
			} else if valid && parsed.OK && !hasRetryablePatchError(resp) && (appliedCount > 0 || (isFinal && allBatchAlreadyEdited && len(parsed.Results) == 0)) {
				execCleanPatch = true
			}
		}
		patchMu.Unlock()
		return resp, ok
	}

	outputText := func() string {
		if o.doc.Epoch() != epoch {
			return ""
		}
		var text strings.Builder
		for _, id := range activeBatchIDs {
			seg, ok := o.doc.Segment(id)
			if !ok || seg.State == domain.SegmentDeleted {
				continue
			}
			if seg.DisplayText != "" {
				text.WriteString(seg.DisplayText)
			} else {
				text.WriteString(seg.RawText)
			}
		}
		return text.String()
	}
	turn := DeltaTurn{
		Context:            turnContext(prompt),
		ScreenContext:      turnScreenCtx,
		Images:             turnImages,
		SceneID:            prompt.SceneID,
		outputText:         outputText,
		RecentSegments:     seed,
		Epoch:              epoch,
		DocVersion:         docVer,
		Final:              isFinal,
		AllowFullASRReplay: allowReplay,
		Segments:           segs,
	}

	turnStarted := o.now()
	type turnOutcome struct {
		meta TurnMeta
		err  error
	}
	resCh := make(chan turnOutcome, 1)
	go func() {
		m, e := sess.RunTurn(turnCtx, turn, guardedExec)
		resCh <- turnOutcome{meta: m, err: e}
	}()

	var meta TurnMeta
	var err error
	var abandoned bool
	select {
	case out := <-resCh:
		meta, err = out.meta, out.err
	case <-turnCtx.Done():
		_ = sess.Interrupt()
		grace := time.NewTimer(turnCancelGrace)
		select {
		case out := <-resCh:
			grace.Stop()
			meta, err = out.meta, out.err
		case <-grace.C:
			abandoned = true
			err = turnCtx.Err()
			go func(s DriverSession) {
				_ = s.Close()
			}(sess)
		}
	}

	isDeadline := errors.Is(err, context.DeadlineExceeded) || (abandoned && errors.Is(turnCtx.Err(), context.DeadlineExceeded))
	isDirty := sessionDirty(sess) || errors.Is(err, ErrCodexThreadDirty) || errors.Is(err, ErrCodexUnavailable)
	shouldDropSession := isDeadline || abandoned || isDirty

	o.mu.Lock()
	stillCurrent := o.session == sess
	if stillCurrent {
		o.lastTurnAt = o.now()
		if meta.Model != "" {
			o.sessionModel = meta.Model
		}
		if meta.Driver != "" {
			o.sessionDriver = meta.Driver
		}
	}
	lastDriver := o.sessionDriver
	if stillCurrent && !errors.Is(err, context.Canceled) {
		if !shouldDropSession {
			o.turnsRun++
			ctxTokens := meta.ContextTokens
			if ctxTokens <= 0 {
				ctxTokens = meta.InputTokens
			}
			estimated := meta.EstimatedTokens
			if ctxTokens <= 0 && meta.EarlyExit {
				patchMu.Lock()
				toolTok := execToolEstTokens
				patchMu.Unlock()
				base := int64(o.lastInputTokens)
				if base <= 0 {
					base = o.sessionInitTokens
				}
				ctxTokens = base + codexrpc.EstimateTurnTokens(FormatDeltaEnvelope(turn), toolTok)
				estimated = true
			}
			o.previousUsage = ctxTokens <= 0 && o.lastInputTokens > 0
			if ctxTokens > 0 {
				if meta.InputTokens > 0 && !estimated {
					o.cumulativeInputTokens += meta.InputTokens
				}
				o.lastInputTokens = int(ctxTokens)
				if !estimated && !meta.CacheUnknown && meta.InputTokens > 0 {
					pct := int((meta.CachedTokens*100 + meta.InputTokens/2) / meta.InputTokens)
					o.lastCacheHitPct = min(100, max(0, pct))
				} else {
					o.lastCacheHitPct = -1
				}
			}
			turnDur := time.Duration(meta.DurationMS) * time.Millisecond
			if turnDur <= 0 {
				turnDur = o.now().Sub(turnStarted)
			}
			o.consecutiveSlowTurns = codexrpc.TrackSlowTurn(
				o.consecutiveSlowTurns,
				int64(o.lastInputTokens),
				turnDur,
				codexrpc.SlowLatencyInputTokens,
				codexrpc.SlowLatencyTurnThreshold,
			)
		}
	}
	if shouldDropSession && stillCurrent {
		o.resetSessionStateLocked()
		o.sessionDriver = lastDriver
		o.nextRotationReason = "error_recovery"
	}
	if isFinal {
		o.allowFullASRReplay = false
		patchMu.Lock()
		applied := make(map[string]bool, len(meta.PatchedSegIDs)+len(execApplied))
		for id := range execApplied {
			applied[id] = true
		}
		cleanPatch := execCleanPatch
		reqReplay := execRequestFullASR
		patchMu.Unlock()
		for _, id := range meta.PatchedSegIDs {
			applied[id] = true
		}
		wantReplay := err == nil && allowReplay && (reqReplay || meta.RequestFullASR)
		o.requestFullASR = wantReplay
		o.finalApplied = !wantReplay && err == nil && (allBatchSegsApplied(o.inFlightIDs, applied) || (cleanPatch && (len(applied) > 0 || allBatchAlreadyEdited)))
	}
	if isFinal || !errors.Is(err, context.Canceled) {
		o.lastErr = err
	}
	doneStatus := o.statusSnapshotLocked(false, "", "")
	o.mu.Unlock()

	if shouldDropSession && !abandoned {
		_ = sess.Close()
	}

	o.doc.SetAgentStatus(doneStatus)
	o.emitStatus(StatusEvent{
		Busy:      false,
		Driver:    doneStatus.Driver,
		TargetSeg: targetSeg,
		BatchSize: len(segs),
		Error:     err,
	})
}

func buildSessionInit(sessionID string, in PromptInput) SessionInit {
	return SessionInit{
		SessionID:             sessionID,
		BaseInstructions:      BaseInstructions(),
		DeveloperInstructions: DeveloperInstructions(PromptInput{UserInstructions: in.UserInstructions}),
		Tools:                 DefaultTools(),
		VocabTerms:            in.VocabWords,
	}
}

func recentEditedSeed(segs []domain.SubtitleSegment, exclude map[string]bool, limit int) []domain.SubtitleSegment {
	if limit <= 0 || len(segs) == 0 {
		return nil
	}
	var out []domain.SubtitleSegment
	for i := len(segs) - 1; i >= 0 && len(out) < limit; i-- {
		s := segs[i]
		if exclude[s.ID] {
			continue
		}
		if s.State != domain.SegmentEdited {
			continue
		}
		if s.DisplayText == "" && s.RawText == "" {
			continue
		}
		out = append(out, s)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}
