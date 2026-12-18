package canvas

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

// SessionInit supplies immutable session-scoped prompts and tools to a driver.
type SessionInit struct {
	SessionID             string
	BaseInstructions      string
	DeveloperInstructions string
	Tools                 []ToolSpec
	VocabTerms            []string
}

// DeltaTurn represents one coalesced batch of sealed segments dispatched to a driver.
type DeltaTurn struct {
	Epoch      uint64
	DocVersion uint64
	Final      bool
	Segments   []domain.SubtitleSegment
}

// ToolCallHandler executes a tool callback from a driver against the local document.
type ToolCallHandler func(ctx context.Context, tool string, args json.RawMessage) (resp json.RawMessage, ok bool)

// TurnMeta summarizes driver execution metadata for observability and fallback.
type TurnMeta struct {
	Driver           string
	EarlyExit        bool
	InputTokens      int64
	CachedTokens     int64
	CacheWriteTokens int64
	OutputTokens     int64
	ReasoningTokens  int64
	DurationMS       int64
	PatchedSegIDs    []string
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

const (
	defaultTurnTimeout      = 12 * time.Second
	maxSessionTurns         = 16
	maxSessionInputTokens   = 8000
	defaultFinalFlushBudget = 2200 * time.Millisecond
)

// Orchestrator enforces strict single-flight coalesced dispatch (max_in_flight = 1)
// from sealed SubtitleDocument segments to the active DriverSession.
type Orchestrator struct {
	doc         *SubtitleDocument
	factory     DriverFactory
	promptInput PromptInput
	turnTimeout time.Duration
	onStatus    func(StatusEvent)

	mu            sync.Mutex
	session       DriverSession
	pending       []string
	pendingSet    map[string]bool
	inFlight      bool
	finalMode     bool
	turnsRun      int
	sessionTokens int64
	lastErr       error
	turnCancel    context.CancelFunc
	closed        bool

	wake chan struct{}
	done chan struct{}
	idle *sync.Cond
}

// NewOrchestrator starts a single-flight coalescing orchestrator loop for doc.
func NewOrchestrator(doc *SubtitleDocument, factory DriverFactory, opts ...OrchestratorOption) *Orchestrator {
	o := &Orchestrator{
		doc:         doc,
		factory:     factory,
		turnTimeout: defaultTurnTimeout,
		pendingSet:  make(map[string]bool),
		wake:        make(chan struct{}, 1),
		done:        make(chan struct{}),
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

// Flush marks the current queued batch as final and waits up to timeout for
// all pending and in-flight work to settle. On timeout it interrupts the active
// turn and returns gracefully without losing any text.
func (o *Orchestrator) Flush(ctx context.Context, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = defaultFinalFlushBudget
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return nil
	}
	o.finalMode = true
	o.mu.Unlock()
	o.signal()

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
		_ = o.Interrupt()
		o.mu.Lock()
		o.finalMode = false
		o.mu.Unlock()
		return waitCtx.Err()
	}
}

// Interrupt cancels the in-flight turn (if any) and clears pending segments.
func (o *Orchestrator) Interrupt() error {
	o.mu.Lock()
	cancel := o.turnCancel
	sess := o.session
	o.pending = nil
	clear(o.pendingSet)
	o.finalMode = false
	o.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	var err error
	if sess != nil {
		err = sess.Interrupt()
	}
	o.doc.SetAgentStatus(domain.AgentCanvasStatus{Busy: false})
	o.emitStatus(StatusEvent{Busy: false})
	return err
}

// Reset interrupts active work, closes the current driver session so the next
// turn starts a fresh isolated thread, clears pending queues, and increments epoch.
func (o *Orchestrator) Reset(sessionID string) uint64 {
	_ = o.Interrupt()

	o.mu.Lock()
	sess := o.session
	o.session = nil
	o.turnsRun = 0
	o.sessionTokens = 0
	o.lastErr = nil
	o.mu.Unlock()

	if sess != nil {
		_ = sess.Close()
	}
	return o.doc.Reset(sessionID)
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
	if len(o.pending) == 0 {
		o.idle.Broadcast()
		return nil, false, false
	}
	batch := make([]string, len(o.pending))
	copy(batch, o.pending)
	o.pending = o.pending[:0]
	clear(o.pendingSet)
	isFinal := o.finalMode
	o.inFlight = true
	return batch, isFinal, true
}

func (o *Orchestrator) executeTurn(batchIDs []string, isFinal bool) {
	defer func() {
		o.mu.Lock()
		o.inFlight = false
		o.turnCancel = nil
		if len(o.pending) == 0 {
			o.idle.Broadcast()
		}
		o.mu.Unlock()
	}()

	epoch := o.doc.Epoch()
	docVer := o.doc.DocVersion()
	segs := make([]domain.SubtitleSegment, 0, len(batchIDs))
	for _, id := range batchIDs {
		seg, exists := o.doc.Segment(id)
		if !exists || seg.State == domain.SegmentListening || seg.State == domain.SegmentCommitted || seg.State == domain.SegmentDeleted {
			continue
		}
		segs = append(segs, seg)
	}
	if len(segs) == 0 {
		return
	}

	turnCtx, cancel := context.WithTimeout(context.Background(), o.turnTimeout)
	defer cancel()

	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return
	}
	o.turnCancel = cancel
	sess := o.session
	rotate := sess != nil && (o.turnsRun >= maxSessionTurns || o.sessionTokens >= maxSessionInputTokens)
	if rotate {
		o.session = nil
		o.turnsRun = 0
		o.sessionTokens = 0
	}
	o.mu.Unlock()

	if rotate && sess != nil {
		_ = sess.Close()
		sess = nil
	}

	if sess == nil {
		if o.factory == nil {
			return
		}
		init := o.buildSessionInit(segs)
		created, err := o.factory(turnCtx, init)
		if err != nil {
			o.mu.Lock()
			o.lastErr = err
			o.mu.Unlock()
			o.emitStatus(StatusEvent{Busy: false, Error: err})
			return
		}
		o.mu.Lock()
		if o.closed {
			o.mu.Unlock()
			_ = created.Close()
			return
		}
		o.session = created
		sess = created
		o.mu.Unlock()
	}

	driver := sess.DriverName()
	targetSeg := segs[len(segs)-1].ID
	o.doc.SetAgentStatus(domain.AgentCanvasStatus{
		Busy:      true,
		Driver:    driver,
		TargetSeg: targetSeg,
		LabelKey:  "capsule.canvasCalibrating",
	})
	o.emitStatus(StatusEvent{
		Busy:      true,
		Driver:    driver,
		TargetSeg: targetSeg,
		BatchSize: len(segs),
	})

	exec := NewToolExecutor(o.doc, driver)
	exec.WithBatch(epoch, batchIDs)

	turn := DeltaTurn{
		Epoch:      epoch,
		DocVersion: docVer,
		Final:      isFinal,
		Segments:   segs,
	}

	meta, err := sess.RunTurn(turnCtx, turn, exec.Execute)

	o.mu.Lock()
	o.turnsRun++
	o.sessionTokens += meta.InputTokens
	if err != nil && !errors.Is(err, context.Canceled) {
		o.lastErr = err
	} else if err == nil {
		o.lastErr = nil
	}
	o.mu.Unlock()

	o.doc.SetAgentStatus(domain.AgentCanvasStatus{
		Busy:   false,
		Driver: driver,
	})
	o.emitStatus(StatusEvent{
		Busy:      false,
		Driver:    driver,
		TargetSeg: targetSeg,
		BatchSize: len(segs),
		Error:     err,
	})
}

func (o *Orchestrator) buildSessionInit(_ []domain.SubtitleSegment) SessionInit {
	snap := o.doc.Snapshot()
	return SessionInit{
		SessionID:             snap.SessionID,
		BaseInstructions:      BaseInstructions(),
		DeveloperInstructions: DeveloperInstructions(o.promptInput),
		Tools:                 DefaultTools(),
		VocabTerms:            o.promptInput.VocabWords,
	}
}
