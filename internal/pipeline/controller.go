// Package pipeline implements the application state machine and domain.Controller.
package pipeline

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/buffer"
	"github.com/ybbapp/mypeless/internal/canvas"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/pricing"
	"github.com/ybbapp/mypeless/internal/profile"
)

const (
	defaultSuccessResetDelay      = 1500 * time.Millisecond
	defaultErrorResetDelay        = 3000 * time.Millisecond
	defaultCancelResetDelay       = 1200 * time.Millisecond
	defaultSilenceAutoStopDelay   = 1600 * time.Millisecond
	defaultSilenceKeyGuardDelay   = 350 * time.Millisecond
	defaultFocusDriftPollInterval  = 400 * time.Millisecond
	defaultFocusRebindWaitTimeout  = 300 * time.Millisecond
	defaultFocusRebindPollInterval = 50 * time.Millisecond
	defaultRemoteCapsuleTTL        = 65 * time.Second
	maxWaveformLevels              = 40
	levelPublishInterval           = 50 * time.Millisecond
)

var (
	_ domain.Controller               = (*Controller)(nil)
	_ domain.FocusReturnController    = (*Controller)(nil)
	_ domain.RecoveryController       = (*Controller)(nil)
	_ domain.RecoveryInsertController = (*Controller)(nil)
)

// Deps injects external ports and optional runtime hooks into Controller.
type Deps struct {
	Usage                UsageStore
	Pricing              *pricing.Catalog
	Profile              *profile.Store
	Vocabulary           domain.Vocabulary
	TailDrainDelay       time.Duration
	Store                domain.Store
	Secrets              domain.SecretStore
	Audio                domain.AudioRecorder
	Hotkeys              domain.HotkeyManager
	Native               domain.NativeBridge
	STT                  domain.STTRegistry
	LLM                     domain.LLMClient
	CodexAvailable          func() bool
	CanvasDriverFactory     canvas.DriverFactory
	CanvasDriverProvider    CanvasDriverProvider
	CanvasFinalFlushTimeout time.Duration
	CanvasTickInterval      time.Duration
	CanvasFeedConfig        canvas.FeedConfig
	BufferMerger            buffer.Merger
	BufferMergerProvider    BufferMergerProvider
	BufferMergeTimeout      time.Duration
	BufferFocusWaitTimeout  time.Duration
	BufferFocusPollInterval time.Duration
	BufferFocusSettleDelay  time.Duration
	BufferSelfPID           int
	LoadHistoryAudio        func(context.Context, string) (domain.AudioBuffer, error)
	SaveHistoryAudio        func(ctx context.Context, audio domain.AudioBuffer) (string, error)
	ScreenOCR               func(ctx context.Context, focusedRole string) (string, error)
	OnRecordingActive       func(active bool)
	OnVisualCaptureResult   func(images []domain.ImageAttachment)
	OnOpenAtLoginChanged    func(bool) error
	Clock                  func() time.Time
	SuccessResetDelay      time.Duration
	ErrorResetDelay        time.Duration
	CancelResetDelay       time.Duration
	SilenceAutoStopDelay   time.Duration
	SilenceKeyGuardDelay   time.Duration
	FocusDriftPollInterval  time.Duration
	FocusRebindWaitTimeout  time.Duration
	FocusRebindPollInterval time.Duration
	RemoteCapsuleTTL        time.Duration
}

type subscriber struct {
	ch chan domain.AppSnapshot
}

type historyPruner interface {
	PruneHistory(ctx context.Context, retention domain.HistoryRetention) (int64, error)
}

// Controller owns application state and coordinates audio, STT, LLM, storage,
// and native platform adapters.
type Controller struct {
	exitVisualSelect func()

	syncEngine           SyncEngine
	deps                 Deps
	now                  func() time.Time
	successResetDelay    time.Duration
	errorResetDelay      time.Duration
	cancelResetDelay     time.Duration
	silenceAutoStopDelay   time.Duration
	silenceKeyGuardDelay   time.Duration
	focusDriftPollInterval  time.Duration
	focusRebindWaitTimeout  time.Duration
	focusRebindPollInterval time.Duration
	remoteCapsuleTTL        time.Duration
	livePolishMinRecording time.Duration
	livePolishMinRunes     int
	livePolishMinInterval  time.Duration
	vocabBatchSize         int
	vocabBatchMaxAge       time.Duration
	vocabBatchFlushOnStop  int
	vocabBatch             vocabBatcher

	mu         sync.Mutex
	snapshot   domain.AppSnapshot
	resetGen   uint64
	recoveryID uint64
	stopped    bool
	settingsMu sync.Mutex
	models     modelCache
	capsuleLLM domain.LLMConfig

	trial                *trialSession
	trialID              uint64
	rec                  *recordingSession
	lastVisual           []domain.ImageAttachment
	trialPage            bool
	recStarting          *recordingStart
	procActive           bool
	procGen              uint64
	procCancel           context.CancelFunc
	procTarget           domain.ActiveAppContext
	capsuleTarget        domain.ActiveAppContext
	recoveryTarget       domain.ActiveAppContext
	recoveryWatchCancel  context.CancelFunc
	recoveryInsertActive bool
	polish             *polishAttempt
	lastDictation        recentDictation
	resultActionActive   bool
	remoteCapsuleActive  bool
	remoteCapsuleProc    bool
	remoteCapsuleSession string
	remoteCapsuleDevice  string
	remoteCapsuleGen     uint64
	remoteCapsuleTimer   *time.Timer
	canvasMu             sync.Mutex
	canvasRT           *canvasRuntime
	activeCanvas       *canvasSession
	canvasProcRec      *recordingSession
	canvasSkip         *canvasSession
	bufMu              sync.Mutex
	buf                *buffer.Session
	bufMerger          buffer.Merger
	bufMergerLLMKey    string
	bufMergeCancel     context.CancelFunc
	bufMergeCancelGen  uint64
	bufPinnedOnce      bool

	subMu     sync.Mutex
	nextSubID uint64
	subs      map[uint64]*subscriber

	lifeMu        sync.Mutex
	running       bool
	syncRunning   bool
	stopping      bool
	lifeCtx       context.Context
	lifeStop      context.CancelFunc
	hotkeyMu      sync.Mutex
	verifyPending bool
	hotkeyEvents  <-chan domain.HotkeyEvent
	hotkeyCancel  context.CancelFunc
	hotkeyWg      sync.WaitGroup
	workersWg     sync.WaitGroup
}

// NewController creates a Controller initialized from Store and NativeBridge.
func NewController(deps Deps, options ...Option) *Controller {
	clock := deps.Clock
	if clock == nil {
		clock = time.Now
	}
	resetDelay := deps.SuccessResetDelay
	if resetDelay <= 0 {
		resetDelay = defaultSuccessResetDelay
	}
	errorDelay := deps.ErrorResetDelay
	if errorDelay <= 0 {
		errorDelay = defaultErrorResetDelay
	}
	cancelDelay := deps.CancelResetDelay
	if cancelDelay <= 0 {
		cancelDelay = defaultCancelResetDelay
	}
	silenceDelay := deps.SilenceAutoStopDelay
	if silenceDelay <= 0 {
		silenceDelay = defaultSilenceAutoStopDelay
	}
	keyGuardDelay := deps.SilenceKeyGuardDelay
	if keyGuardDelay < 0 {
		keyGuardDelay = 0
	} else if keyGuardDelay == 0 && deps.SilenceAutoStopDelay <= 0 {
		keyGuardDelay = defaultSilenceKeyGuardDelay
	}
	focusDriftInterval := deps.FocusDriftPollInterval
	if focusDriftInterval <= 0 {
		focusDriftInterval = defaultFocusDriftPollInterval
	}
	focusRebindWait := deps.FocusRebindWaitTimeout
	if focusRebindWait <= 0 {
		focusRebindWait = defaultFocusRebindWaitTimeout
	}
	focusRebindPoll := deps.FocusRebindPollInterval
	if focusRebindPoll <= 0 {
		focusRebindPoll = defaultFocusRebindPollInterval
	}
	remoteCapsuleTTL := deps.RemoteCapsuleTTL
	if remoteCapsuleTTL <= 0 {
		remoteCapsuleTTL = defaultRemoteCapsuleTTL
	}

	settings := domain.DefaultSettings()
	if deps.Store != nil {
		if loaded, err := deps.Store.LoadSettings(context.Background()); err == nil {
			settings = loaded
		}
	}

	var perms domain.PermissionStatus
	if deps.Native != nil {
		if p, err := deps.Native.Permissions(context.Background()); err == nil {
			perms = p
		}
	}

	lifeCtx, lifeStop := context.WithCancel(context.Background())
	bufSession := buffer.NewSession(buffer.WithSessionClock(clock))
	controller := &Controller{
		lifeCtx:              lifeCtx,
		lifeStop:             lifeStop,
		deps:                 deps,
		now:                  clock,
		buf:                  bufSession,
		successResetDelay:    resetDelay,
		errorResetDelay:      errorDelay,
		cancelResetDelay:     cancelDelay,
		silenceAutoStopDelay:   silenceDelay,
		silenceKeyGuardDelay:   keyGuardDelay,
		focusDriftPollInterval:  focusDriftInterval,
		focusRebindWaitTimeout:  focusRebindWait,
		focusRebindPollInterval: focusRebindPoll,
		remoteCapsuleTTL:        remoteCapsuleTTL,
		livePolishMinRecording: defaultLivePolishMinRecording,
		livePolishMinRunes:     defaultLivePolishMinRunes,
		livePolishMinInterval:  defaultLivePolishMinInterval,
		vocabBatchSize:         defaultVocabBatchSize,
		vocabBatchMaxAge:       defaultVocabBatchMaxAge,
		vocabBatchFlushOnStop:  defaultVocabFlushOnStop,
		snapshot: domain.AppSnapshot{
			Revision: 1,
			Settings: cloneSettings(settings),
			Capsule: domain.CapsuleState{
				Phase:   domain.CapsuleIdle,
				Message: domain.Message{Key: "capsule.idle"},
			},
			Buffer:      bufSession.Snapshot(),
			Permissions: perms,
		},
		subs: make(map[uint64]*subscriber),
	}
	for _, option := range options {
		option(controller)
	}
	return controller
}

func (c *Controller) Vocabulary() domain.VocabularyEditor { return c.deps.Vocabulary }

// Start begins listening for global hotkey events until Stop is called. The context covers registration.
func (c *Controller) Start(ctx context.Context) error {
	c.lifeMu.Lock()
	if c.stopping {
		c.lifeMu.Unlock()
		return domain.ErrBusy
	}
	if c.lifeCtx.Err() != nil {
		c.lifeCtx, c.lifeStop = context.WithCancel(context.Background())
	}
	if c.syncEngine != nil && !c.syncRunning {
		c.syncRunning = true
		lifeCtx := c.lifeCtx
		c.workersWg.Add(1)
		go func() { defer c.workersWg.Done(); c.syncEngine.Run(lifeCtx) }()
	}

	c.mu.Lock()
	c.stopped = false
	c.mu.Unlock()
	c.reopenVocabBatcher()
	if _, ok := c.deps.Hotkeys.(domain.HotkeyListener); ok && !c.running {
		c.workersWg.Add(1)
		go c.watchHotkeys(c.lifeCtx)
	}
	c.running = true
	c.lifeMu.Unlock()
	return c.ensureHotkeys(ctx, false, false)
}

// Check only existing sessions. A failed recovery drops the event channel,
// so subsequent ticks cannot retry a denied or broken tap.
func (c *Controller) watchHotkeys(ctx context.Context) {
	defer c.workersWg.Done()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if c.deps.Hotkeys.Events() == nil {
				continue
			}
			_ = c.ensureHotkeys(ctx, false, false)
		}
	}
}

// EnsureHotkeys explicitly retries registration. Pass true to verify a shortcut
// or false to skip verification and enable normal delivery.
func (c *Controller) EnsureHotkeys(ctx context.Context, verify bool) error {
	return c.ensureHotkeys(ctx, verify, true)
}

func (c *Controller) ensureHotkeys(ctx context.Context, verify, retry bool) error {
	h := c.deps.Hotkeys
	if h == nil {
		return nil
	}
	c.hotkeyMu.Lock()
	defer c.hotkeyMu.Unlock()
	c.lifeMu.Lock()
	running, parent := c.running, c.lifeCtx
	c.lifeMu.Unlock()
	if !running {
		return context.Canceled
	}
	snapshot := c.Snapshot()
	settings := snapshot.Settings
	if listener, ok := h.(domain.HotkeyListener); ok {
		if verify || retry {
			c.verifyPending = verify
		}
		if settings.GlobalDictation != domain.IntentEnabled || len(settings.Hotkeys.Bindings) == 0 {
			c.verifyPending = false
			return c.stopHotkeys(ctx)
		}
		perms := snapshot.Permissions
		if c.deps.Native != nil {
			var err error
			perms, err = c.CheckPermissions(ctx)
			if err != nil {
				return err
			}
		}
		output := settings.OutputMethod
		if settings.UseSelectedText {
			output = domain.OutputAuto
		} else if !settings.AutoInject {
			output = domain.OutputClipboardOnly
		}
		req := domain.Requirements(domain.ActionGlobalDictation, settings.STT.Provider, output,
			settings.GlobalDictation, domain.PermissionObservation{PermissionStatus: perms}, listener.Health())
		if req.BlockedBy == domain.PermissionAccessibility {
			_ = c.stopHotkeys(ctx)
			return domain.ErrPermissionRequired
		}
		err := listener.Ensure(ctx, settings.Hotkeys, domain.ListenerOptions{
			Accessibility: perms.Accessibility, InputMonitoring: perms.InputMonitoring,
			Verify: c.verifyPending, Retry: retry,
		})
		if err != nil {
			if h.Events() == nil {
				c.stopHotkeyLoop()
			}
			if c.deps.Native != nil {
				_, _ = c.CheckPermissions(ctx)
			}
			return err
		}
		c.verifyPending = false
	} else if c.hotkeyCancel == nil {
		if err := h.Start(ctx, settings.Hotkeys); err != nil {
			return err
		}
	}
	events := h.Events()
	if c.hotkeyCancel != nil && events == c.hotkeyEvents {
		return nil
	}
	c.stopHotkeyLoop()
	loop, cancel := context.WithCancel(parent)
	c.hotkeyCancel, c.hotkeyEvents = cancel, events
	c.hotkeyWg.Add(1)
	go func() { defer c.hotkeyWg.Done(); c.runHotkeyLoop(loop, events) }()
	return nil
}

func (c *Controller) stopHotkeyLoop() {
	if c.hotkeyCancel != nil {
		c.hotkeyCancel()
		c.hotkeyWg.Wait()
		c.hotkeyCancel, c.hotkeyEvents = nil, nil
	}
}

func (c *Controller) stopHotkeys(ctx context.Context) error {
	c.stopHotkeyLoop()
	return c.deps.Hotkeys.Stop(ctx)
}

func (c *Controller) HotkeyHealth() domain.ListenerHealth {
	if listener, ok := c.deps.Hotkeys.(domain.HotkeyListener); ok {
		return listener.Health()
	}
	c.hotkeyMu.Lock()
	defer c.hotkeyMu.Unlock()
	return domain.ListenerHealth{Active: c.hotkeyCancel != nil}
}

func (c *Controller) HotkeysActive() bool { return c.HotkeyHealth().Active }

// Stop shuts down the hotkey loop and cancels active background interactions.
func (c *Controller) Stop(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	c.lifeMu.Lock()
	if c.stopping {
		c.lifeMu.Unlock()
		return domain.ErrBusy
	}
	wasRunning := c.running
	c.running = false
	c.syncRunning = false
	c.stopping = true
	c.lifeStop()
	pendingVocab := c.closeVocabBatcher()
	c.mu.Lock()
	c.stopped = true
	c.cancelTrialLocked()
	c.clearRemoteCapsuleLocked()
	c.stopRecoveryWatchLocked()
	c.mu.Unlock()
	c.lifeMu.Unlock()

	var hotkeyErr error
	done := make(chan struct{})
	go func() {
		_ = c.CancelRecording(ctx)
		if wasRunning && c.deps.Hotkeys != nil {
			c.hotkeyMu.Lock()
			// Legacy managers only own a session after Start succeeds.
			if _, listener := c.deps.Hotkeys.(domain.HotkeyListener); listener || c.hotkeyCancel != nil {
				hotkeyErr = c.stopHotkeys(ctx)
			}
			c.hotkeyMu.Unlock()
		}
		c.hotkeyWg.Wait()
		c.workersWg.Wait()
		c.closeBufferMerger()
		c.closeCanvasRuntime()
		c.flushVocabOnStop(ctx, pendingVocab)
		c.lifeMu.Lock()
		c.stopping = false
		c.lifeMu.Unlock()
		close(done)
	}()

	select {
	case <-done:
		return hotkeyErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Controller) runHotkeyLoop(ctx context.Context, events <-chan domain.HotkeyEvent) {
	if events == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-events:
			if !ok || ctx.Err() != nil {
				return
			}
			c.handleHotkeyEvent(ctx, ev)
		}
	}
}

func (c *Controller) handleHotkeyEvent(ctx context.Context, ev domain.HotkeyEvent) {
	c.mu.Lock()
	trial := c.trialPage && c.rec == nil && c.recStarting == nil && !c.procActive && c.polish == nil
	if c.trial != nil {
		select {
		case <-c.trial.done:
		default:
			trial = true
		}
	}
	c.mu.Unlock()
	if trial {
		c.resetHotkeyActive()
		return
	}
	switch ev.Type {
	case domain.HotkeyPress:
		switch ev.Mode {
		case domain.HotkeyPTT, domain.HotkeyTranslate:
			c.mu.Lock()
			recording := c.recStarting != nil || (c.rec != nil && !c.rec.stopping)
			c.mu.Unlock()
			if recording {
				_ = c.StopRecording(ctx)
				return
			}
			_ = c.StartRecording(ctx, ev.Mode)
		}
	case domain.HotkeyRelease:
		switch ev.Mode {
		case domain.HotkeyPTT, domain.HotkeyTranslate:
			_ = c.StopRecording(ctx)
		}
	case domain.HotkeySkipPolish:
		_ = c.SkipPolish(ctx)
	}
}

// Snapshot returns an immutable copy of the current application state.
func (c *Controller) Snapshot() domain.AppSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return cloneSnapshot(c.snapshot)
}

// Subscribe emits the current snapshot first, coalesces intermediate snapshots
// for slow readers, and closes the returned channel when ctx is cancelled.
func (c *Controller) Subscribe(ctx context.Context) <-chan domain.AppSnapshot {
	ch := make(chan domain.AppSnapshot, 1)

	c.mu.Lock()
	initial := cloneSnapshot(c.snapshot)
	c.subMu.Lock()
	c.nextSubID++
	id := c.nextSubID
	sub := &subscriber{ch: ch}
	c.subs[id] = sub
	ch <- initial
	c.subMu.Unlock()
	c.mu.Unlock()

	go func() {
		<-ctx.Done()
		c.subMu.Lock()
		if _, ok := c.subs[id]; ok {
			delete(c.subs, id)
			close(sub.ch)
		}
		c.subMu.Unlock()
	}()

	return ch
}

// publishLocked increments Revision, clones the snapshot, and broadcasts it
// without blocking slow subscribers. Caller must hold c.mu.
func (c *Controller) publishLocked() {
	c.snapshot.Revision++
	snap := cloneSnapshot(c.snapshot)

	c.subMu.Lock()
	for _, sub := range c.subs {
		select {
		case sub.ch <- snap:
		default:
			select {
			case <-sub.ch:
			default:
			}
			select {
			case sub.ch <- snap:
			default:
			}
		}
	}
	c.subMu.Unlock()
}

func (c *Controller) bumpLibraryRevision() {
	c.wakeSync()
	c.mu.Lock()
	c.snapshot.LibraryRevision++
	c.publishLocked()
	c.mu.Unlock()
}

// UpdateSettings persists new settings, updates hotkey registrations and login
// hook, and publishes the updated snapshot.
func (c *Controller) UpdateSettings(ctx context.Context, settings domain.Settings) error {
	c.settingsMu.Lock()
	defer c.settingsMu.Unlock()
	return c.updateSettingsLocked(ctx, settings)
}

// EditSettings applies a small change to the latest saved settings under the
// same lock used by desktop edits and sync. The callback must not call back
// into the controller. Failed and no-op edits do not publish a revision.
func (c *Controller) EditSettings(ctx context.Context, edit func(*domain.Settings) error) error {
	c.settingsMu.Lock()
	defer c.settingsMu.Unlock()
	if c.deps.Store == nil {
		return domain.ErrInvalidConfig
	}
	current, err := c.deps.Store.LoadSettings(ctx)
	if err != nil {
		return err
	}
	next := cloneSettings(current)
	if err := edit(&next); err != nil || reflect.DeepEqual(current, next) {
		return err
	}
	return c.updateSettingsLocked(ctx, next)
}

func (c *Controller) UpdateSettingsDraft(ctx context.Context, base, next domain.Settings) error {
	c.settingsMu.Lock()
	defer c.settingsMu.Unlock()
	if c.deps.Store == nil {
		return domain.ErrInvalidConfig
	}
	current, err := c.deps.Store.LoadSettings(ctx)
	if err != nil {
		return err
	}
	before, draft, merged := reflect.ValueOf(base), reflect.ValueOf(next), reflect.ValueOf(&current).Elem()
	for index := range draft.NumField() {
		if !reflect.DeepEqual(before.Field(index).Interface(), draft.Field(index).Interface()) {
			merged.Field(index).Set(draft.Field(index))
		}
	}
	return c.updateSettingsLocked(ctx, current)
}

func (c *Controller) updateSettingsLocked(ctx context.Context, settings domain.Settings) error {
	if err := settings.ResolveProviders(); err != nil {
		return err
	}
	if c.deps.Store == nil {
		return fmt.Errorf("%w: store unavailable", domain.ErrInvalidConfig)
	}

	c.mu.Lock()
	prev := cloneSettings(c.snapshot.Settings)
	c.mu.Unlock()
	endpointChanged := modelEndpoint(prev.LLM) != modelEndpoint(settings.LLM)
	if !endpointChanged {
		settings.LLM.CachedModel = prev.LLM.CachedModel
	} else if settings.LLM.CachedModel == prev.LLM.CachedModel {
		settings.LLM.CachedModel = ""
	}

	hotkeyChanged := c.deps.Hotkeys != nil && !reflect.DeepEqual(prev.Hotkeys, settings.Hotkeys)
	if hotkeyChanged {
		if err := c.deps.Hotkeys.UpdateConfig(ctx, settings.Hotkeys); err != nil {
			return err
		}
	}
	rollback := func(err error) error {
		if hotkeyChanged {
			return errors.Join(err, c.deps.Hotkeys.UpdateConfig(context.WithoutCancel(ctx), prev.Hotkeys))
		}
		return err
	}
	loginChanged := c.deps.OnOpenAtLoginChanged != nil && prev.OpenAtLogin != settings.OpenAtLogin
	if loginChanged {
		if err := c.deps.OnOpenAtLoginChanged(settings.OpenAtLogin); err != nil {
			return rollback(err)
		}
	}
	if err := c.deps.Store.SaveSettings(ctx, settings); err != nil {
		if loginChanged {
			err = errors.Join(err, c.deps.OnOpenAtLoginChanged(prev.OpenAtLogin))
		}
		return rollback(err)
	}
	if settings.Sync.Enabled != prev.Sync.Enabled {
		c.resetSyncCycle()
	}
	pending := errors.Is(c.checkEndpoints(ctx, settings), domain.ErrEndpointApprovalRequired)

	c.mu.Lock()
	if endpointChanged {
		c.models = modelCache{generation: c.models.generation + 1}
	}
	c.snapshot.Settings = cloneSettings(settings)
	if c.syncEngine != nil {
		c.snapshot.Sync.EndpointPending = pending
		c.snapshot.Sync.Enabled = settings.Sync.Enabled
		if !settings.Sync.Enabled {
			c.snapshot.Sync.State = domain.SyncDisabled
		}
	}
	c.wakeSync()
	c.publishLocked()
	c.mu.Unlock()
	intentChanged := settings.GlobalDictation != prev.GlobalDictation
	outputChanged := settings.OutputMethod != prev.OutputMethod || settings.AutoInject != prev.AutoInject || settings.UseSelectedText != prev.UseSelectedText
	if _, ok := c.deps.Hotkeys.(domain.HotkeyListener); ok && (intentChanged || outputChanged || hotkeyChanged) {
		_ = c.ensureHotkeys(ctx, intentChanged && settings.GlobalDictation == domain.IntentEnabled, false)
	}
	return nil
}

// SkipPolish cancels the AI request without cancelling dictation.
func (c *Controller) SkipPolish(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.procActive && c.polish != nil && c.snapshot.Capsule.CanSkipPolish {
		c.polish.skipped = true
		c.polish.cancel()
		if cs := c.canvasSkip; cs != nil {
			go cs.interrupt()
		}
	}
	return nil
}

func (c *Controller) CopyCapsuleResult(ctx context.Context) error {
	return c.useCapsuleResult("capsule.copied", func(req domain.InjectionRequest) error {
		return c.deps.Native.ClipboardWrite(ctx, req.Text)
	})
}

// CopyRecoveryResult writes the retained bottom-left recovery dock text to the
// system clipboard without touching the main Capsule state. The caller is
// responsible for calling DismissRecovery (for example after brief feedback).
func (c *Controller) CopyRecoveryResult(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return context.Canceled
	}
	rec := c.snapshot.Recovery
	if !rec.Visible || strings.TrimSpace(rec.Text) == "" {
		c.mu.Unlock()
		return domain.ErrNotFound
	}
	if c.deps.Native == nil {
		c.mu.Unlock()
		return domain.ErrInvalidConfig
	}
	c.mu.Unlock()

	return c.deps.Native.ClipboardWrite(ctx, rec.Text)
}

// DismissRecovery hides and clears the independent bottom-left recovery dock
// without modifying the system clipboard.
func (c *Controller) DismissRecovery(_ context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return context.Canceled
	}
	if !c.snapshot.Recovery.Visible && c.snapshot.Recovery.Text == "" && c.recoveryTarget == (domain.ActiveAppContext{}) {
		return nil
	}
	c.clearRecoveryTargetLocked()
	c.snapshot.Recovery = domain.RecoveryState{}
	c.publishLocked()
	return nil
}

// InsertRecoveryIntoOrigin verifies that the foreground app matches the
// retained original target app, refreshes its AX focus token, and safely
// injects the recovered text at the cursor. On success the recovery dock is
// cleared; on mismatch or failure the card is preserved with a clear message.
func (c *Controller) InsertRecoveryIntoOrigin(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return context.Canceled
	}
	rec := c.snapshot.Recovery
	if !rec.Visible || strings.TrimSpace(rec.Text) == "" {
		c.mu.Unlock()
		return domain.ErrNotFound
	}
	if c.recoveryInsertActive {
		c.mu.Unlock()
		return domain.ErrBusy
	}
	target := c.recoveryTarget
	recID := rec.ID
	text := rec.Text
	settings := cloneSettings(c.snapshot.Settings)
	selfPID := c.bufferSelfPID()
	if !hasRecoveryTarget(target, selfPID) {
		c.snapshot.Recovery.CanInsertBack = false
		c.snapshot.Recovery.OriginFocused = false
		c.snapshot.Recovery.Message = domain.Message{Key: "recovery.insertNoTarget"}
		c.publishLocked()
		c.mu.Unlock()
		return domain.ErrNotFound
	}
	if c.deps.Native == nil {
		c.mu.Unlock()
		return domain.ErrInvalidConfig
	}
	c.recoveryInsertActive = true
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		c.recoveryInsertActive = false
		c.mu.Unlock()
	}()

	originName := targetAppDisplayName(target)
	if originName == "" {
		originName = rec.OriginApp
	}
	setRecoveryErr := func(focused bool, msg domain.Message) {
		c.mu.Lock()
		if !c.stopped && c.snapshot.Recovery.Visible && c.snapshot.Recovery.ID == recID {
			c.snapshot.Recovery.OriginFocused = focused
			c.snapshot.Recovery.Message = msg
			c.publishLocked()
		}
		c.mu.Unlock()
	}
	notOriginMsg := func() domain.Message {
		return domain.Message{Key: "recovery.insertNotOrigin", Args: []any{originName}}
	}

	if peeker, ok := c.deps.Native.(domain.ActiveAppPeeker); ok {
		peeked, err := peeker.PeekActiveApp(ctx)
		if err != nil || !matchesRecoveryOrigin(target, peeked, selfPID) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			setRecoveryErr(false, notOriginMsg())
			return domain.ErrTargetChanged
		}
	}

	fresh, err := c.deps.Native.ActiveApp(ctx)
	if err != nil || !matchesRecoveryOrigin(target, fresh, selfPID) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		setRecoveryErr(false, notOriginMsg())
		return domain.ErrTargetChanged
	}

	_, injectErr := c.injectCapsuleText(ctx, domain.InjectionRequest{
		Target:           fresh,
		Text:             text,
		Mode:             domain.InjectAtCursor,
		Method:           settings.OutputMethod,
		ProtectClipboard: settings.ProtectClipboard,
	})
	if injectErr != nil {
		if errors.Is(injectErr, domain.ErrTargetChanged) {
			setRecoveryErr(false, notOriginMsg())
		} else {
			setRecoveryErr(true, domain.Message{Key: mapOutputErrorKey(injectErr)})
		}
		return injectErr
	}

	c.mu.Lock()
	if !c.stopped && c.snapshot.Recovery.ID == recID {
		c.clearRecoveryTargetLocked()
		c.snapshot.Recovery = domain.RecoveryState{}
		c.publishLocked()
	}
	c.mu.Unlock()
	return nil
}

// setRecoveryAndIdleCapsuleLocked moves unsent dictation output into the
// independent bottom-left recovery dock and resets the center capsule to idle.
// Caller must hold c.mu.
func (c *Controller) setRecoveryAndIdleCapsuleLocked(reason domain.RecoveryReason, text string, target domain.ActiveAppContext, visualCount int) {
	c.stopRecoveryWatchLocked()
	c.recoveryID++
	recID := c.recoveryID
	canInsert := hasRecoveryTarget(target, c.bufferSelfPID())
	originApp := targetAppDisplayName(target)
	originBundle := strings.TrimSpace(target.BundleID)
	if canInsert {
		c.recoveryTarget = target
	} else {
		c.recoveryTarget = domain.ActiveAppContext{}
	}
	c.snapshot.Recovery = domain.RecoveryState{
		ID:             recID,
		Visible:        true,
		Reason:         reason,
		Text:           text,
		OriginApp:      originApp,
		OriginBundleID: originBundle,
		CanInsertBack:  canInsert,
		OriginFocused:  false,
		VisualCount:    visualCount,
		CreatedAt:      c.now(),
	}
	c.resetGen++
	c.capsuleTarget = domain.ActiveAppContext{}
	c.snapshot.Capsule = domain.CapsuleState{
		Phase:   domain.CapsuleIdle,
		Message: domain.Message{Key: "capsule.idle"},
	}
	c.publishLocked()
	if canInsert {
		c.startRecoveryFocusWatchLocked(recID, target)
	}
}

func (c *Controller) stopRecoveryWatchLocked() {
	if c.recoveryWatchCancel != nil {
		c.recoveryWatchCancel()
		c.recoveryWatchCancel = nil
	}
}

func (c *Controller) clearRecoveryTargetLocked() {
	c.stopRecoveryWatchLocked()
	c.recoveryTarget = domain.ActiveAppContext{}
	c.snapshot.Recovery.CanInsertBack = false
	c.snapshot.Recovery.OriginFocused = false
}

func (c *Controller) startRecoveryFocusWatchLocked(recID uint64, target domain.ActiveAppContext) {
	if c.stopped || c.deps.Native == nil {
		return
	}
	peeker, ok := c.deps.Native.(domain.ActiveAppPeeker)
	if !ok {
		return
	}
	baseCtx := context.Background()
	c.lifeMu.Lock()
	if c.lifeCtx != nil {
		baseCtx = c.lifeCtx
	}
	c.lifeMu.Unlock()
	watchCtx, cancel := context.WithCancel(baseCtx)
	c.recoveryWatchCancel = cancel
	pollInterval := c.focusDriftPollInterval
	selfPID := c.bufferSelfPID()
	c.workersWg.Add(1)
	go func() {
		defer c.workersWg.Done()
		defer cancel()
		check := func() bool {
			actual, err := peeker.PeekActiveApp(watchCtx)
			if watchCtx.Err() != nil {
				return false
			}
			focused := err == nil && matchesRecoveryOrigin(target, actual, selfPID)
			c.mu.Lock()
			if c.stopped || !c.snapshot.Recovery.Visible || c.snapshot.Recovery.ID != recID {
				c.mu.Unlock()
				return false
			}
			changed := false
			if c.snapshot.Recovery.OriginFocused != focused {
				c.snapshot.Recovery.OriginFocused = focused
				if focused && c.snapshot.Recovery.Message.Key == "recovery.insertNotOrigin" {
					c.snapshot.Recovery.Message = domain.Message{}
				}
				changed = true
			}
			if changed {
				c.publishLocked()
			}
			c.mu.Unlock()
			return true
		}
		if !check() {
			return
		}
		ticker := time.NewTicker(pollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-watchCtx.Done():
				return
			case <-ticker.C:
				if !check() {
					return
				}
			}
		}
	}()
}

func sameExactProcessAndBundle(a, b domain.ActiveAppContext) bool {
	if a.ProcessID <= 0 || b.ProcessID <= 0 || a.ProcessID != b.ProcessID {
		return false
	}
	ba := strings.TrimSpace(a.BundleID)
	bb := strings.TrimSpace(b.BundleID)
	return ba != "" && bb != "" && ba == bb
}

func sameWindowForRebind(origin, current domain.ActiveAppContext) bool {
	if !sameExactProcessAndBundle(origin, current) {
		return false
	}
	return strings.TrimSpace(origin.WindowTitle) == strings.TrimSpace(current.WindowTitle)
}

func hasRecoveryTarget(target domain.ActiveAppContext, selfPID int) bool {
	return isValidExternalApp(target, selfPID)
}

func matchesRecoveryOrigin(origin, current domain.ActiveAppContext, selfPID int) bool {
	if !hasRecoveryTarget(origin, selfPID) || isSelfApp(current, selfPID) {
		return false
	}
	if origin.ProcessID > 0 && strings.TrimSpace(origin.BundleID) != "" {
		return sameExactProcessAndBundle(origin, current)
	}
	return sameAppContext(origin, current)
}

// tryRebindSameAppInject handles transient focus loss / AX node recreation
// when an injection returns ErrTargetChanged. It polls briefly for the exact
// original app and window title to return (never for InjectReplaceSelection or
// OutputPartial), refreshes the AX token via ActiveApp, and retries injection
// through the strict native validator.
func (c *Controller) tryRebindSameAppInject(
	ctx context.Context,
	req domain.InjectionRequest,
	lastResult domain.InjectionResult,
	injectFn func(context.Context, domain.InjectionRequest) (domain.InjectionResult, error),
) (reboundTarget domain.ActiveAppContext, result domain.InjectionResult, err error, attempted bool, observed domain.ActiveAppContext, hasObserved bool) {
	if req.Mode == domain.InjectReplaceSelection || lastResult.Status == domain.OutputPartial {
		return req.Target, lastResult, nil, false, domain.ActiveAppContext{}, false
	}
	selfPID := c.bufferSelfPID()
	if !sameExactProcessAndBundle(req.Target, req.Target) || isSelfApp(req.Target, selfPID) {
		return req.Target, lastResult, nil, false, domain.ActiveAppContext{}, false
	}
	peeker, ok := c.deps.Native.(domain.ActiveAppPeeker)
	if !ok {
		return req.Target, lastResult, nil, false, domain.ActiveAppContext{}, false
	}
	waitTimeout := c.focusRebindWaitTimeout
	if waitTimeout <= 0 {
		waitTimeout = defaultFocusRebindWaitTimeout
	}
	pollInterval := c.focusRebindPollInterval
	if pollInterval <= 0 {
		pollInterval = defaultFocusRebindPollInterval
	}
	deadline := time.Now().Add(waitTimeout)
	for {
		if ctx.Err() != nil {
			return req.Target, lastResult, nil, false, observed, hasObserved
		}
		peeked, peekErr := peeker.PeekActiveApp(ctx)
		if peekErr == nil {
			observed = peeked
			hasObserved = true
			if !isSelfApp(peeked, selfPID) && sameWindowForRebind(req.Target, peeked) {
				fresh, activeErr := c.deps.Native.ActiveApp(ctx)
				if activeErr == nil {
					observed = fresh
					hasObserved = true
					if !isSelfApp(fresh, selfPID) && sameWindowForRebind(req.Target, fresh) {
						retryReq := req
						retryReq.Target = fresh
						retryRes, retryErr := injectFn(ctx, retryReq)
						return fresh, retryRes, retryErr, true, observed, hasObserved
					}
				}
			}
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return req.Target, lastResult, nil, false, observed, hasObserved
		}
		sleepDur := pollInterval
		if sleepDur > remaining {
			sleepDur = remaining
		}
		timer := time.NewTimer(sleepDur)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return req.Target, lastResult, nil, false, observed, hasObserved
		}
	}
}

func (c *Controller) InsertCapsuleResultHere(ctx context.Context) error {
	return c.useCapsuleResult("capsule.success", func(req domain.InjectionRequest) error {
		_, err := c.injectCapsuleText(ctx, req)
		return err
	})
}

// ReturnToTargetApp brings the original dictation target app back to the
// foreground without interrupting an active recording or processing turn.
func (c *Controller) ReturnToTargetApp(ctx context.Context) error {
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return context.Canceled
	}
	var target domain.ActiveAppContext
	switch {
	case c.rec != nil:
		target = c.rec.target
	case c.procActive:
		target = c.procTarget
	case c.snapshot.Capsule.NeedsManualCopy:
		target = c.capsuleTarget
	default:
		c.mu.Unlock()
		return domain.ErrNotFound
	}
	if target.ProcessID <= 0 && target.BundleID == "" {
		c.mu.Unlock()
		return domain.ErrNotFound
	}
	if c.deps.Native == nil {
		c.mu.Unlock()
		return domain.ErrInvalidConfig
	}
	c.mu.Unlock()

	if err := c.activateTarget(ctx, target); err != nil {
		return err
	}

	c.mu.Lock()
	if !c.stopped && c.snapshot.Capsule.FocusDrifted && (c.rec != nil || c.procActive) {
		c.snapshot.Capsule.FocusDrifted = false
		c.publishLocked()
	}
	c.mu.Unlock()
	return nil
}

// InsertCapsuleResultIntoOriginal activates the original dictation target app,
// waits briefly for focus to settle, and injects the recovered capsule text.
func (c *Controller) InsertCapsuleResultIntoOriginal(ctx context.Context) error {
	c.mu.Lock()
	target := c.capsuleTarget
	c.mu.Unlock()
	if target.ProcessID <= 0 && target.BundleID == "" {
		return domain.ErrNotFound
	}
	return c.useCapsuleResult("capsule.success", func(req domain.InjectionRequest) error {
		if err := c.activateTarget(ctx, target); err != nil {
			return err
		}
		if !c.waitForFrontmost(ctx, target) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return domain.ErrTargetChanged
		}
		if delay := c.bufferFocusSettleDelay(); delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			}
		}
		injectTarget := domain.ActiveAppContext{
			ProcessID: target.ProcessID,
			BundleID:  target.BundleID,
			AppName:   target.AppName,
		}
		if actual, err := c.deps.Native.ActiveApp(ctx); err == nil && sameAppContext(actual, target) {
			injectTarget = actual
		}
		req.Target = injectTarget
		_, err := c.injectCapsuleText(ctx, req)
		return err
	})
}

func (c *Controller) activateTarget(ctx context.Context, target domain.ActiveAppContext) error {
	if c.deps.Native == nil {
		return domain.ErrInvalidConfig
	}
	if target.ProcessID > 0 {
		if pa, ok := c.deps.Native.(domain.ProcessActivator); ok {
			err := pa.ActivateProcess(ctx, target.ProcessID)
			if !errors.Is(err, errors.ErrUnsupported) {
				return err
			}
		}
	}
	if aa, ok := c.deps.Native.(domain.AppActivator); ok {
		return aa.ActivateApp(ctx, target.ProcessID, target.BundleID)
	}
	return errors.ErrUnsupported
}

func (c *Controller) useCapsuleResult(successKey string, action func(domain.InjectionRequest) error) error {
	c.mu.Lock()
	if c.snapshot.Capsule.ResultText == "" {
		c.mu.Unlock()
		return domain.ErrNotFound
	}
	if c.stopped {
		c.mu.Unlock()
		return context.Canceled
	}
	if c.resultActionActive {
		c.mu.Unlock()
		return domain.ErrBusy
	}
	if c.deps.Native == nil {
		c.mu.Unlock()
		return domain.ErrInvalidConfig
	}
	req := domain.InjectionRequest{
		Text:             c.snapshot.Capsule.ResultText,
		Mode:             domain.InjectAtCursor,
		Method:           c.snapshot.Settings.OutputMethod,
		ProtectClipboard: c.snapshot.Settings.ProtectClipboard,
	}
	gen := c.resetGen
	c.resultActionActive = true
	c.workersWg.Add(1)
	defer c.workersWg.Done()
	c.mu.Unlock()

	err := action(req)
	c.mu.Lock()
	c.resultActionActive = false
	if err != nil || c.resetGen != gen || c.stopped {
		c.mu.Unlock()
		return err
	}
	c.resetGen++
	gen = c.resetGen
	c.capsuleTarget = domain.ActiveAppContext{}
	c.snapshot.Capsule.ResultText = ""
	c.snapshot.Capsule.NeedsManualCopy = false
	c.snapshot.Capsule.CopiedToClipboard = false
	c.snapshot.Capsule.FocusDrifted = false
	c.snapshot.Capsule.ReturnAppName = ""
	c.snapshot.Capsule.Phase = domain.CapsuleSuccess
	c.snapshot.Capsule.Message = domain.Message{Key: successKey}
	c.publishLocked()
	c.mu.Unlock()
	c.scheduleIdleReset(gen, domain.CapsuleSuccess, c.successResetDelay)
	return nil
}

func (c *Controller) CycleSTTLanguage(ctx context.Context) error {
	c.settingsMu.Lock()
	defer c.settingsMu.Unlock()

	c.mu.Lock()
	next := cloneSettings(c.snapshot.Settings)
	c.mu.Unlock()

	languages := next.STT.Languages
	if len(languages) == 0 {
		return nil
	}
	if c.deps.Store == nil {
		return fmt.Errorf("%w: store unavailable", domain.ErrInvalidConfig)
	}
	next.STT.Language = languages[(slices.Index(languages, next.STT.Language)+1)%len(languages)]
	if err := c.deps.Store.SaveSettings(ctx, next); err != nil {
		return err
	}
	c.mu.Lock()
	c.snapshot.Settings = next
	c.wakeSync()
	c.publishLocked()
	c.mu.Unlock()
	return nil
}

// SetLanguage updates and persists the UI language.
func (c *Controller) SetLanguage(ctx context.Context, language domain.Language) error {
	c.mu.Lock()
	next := cloneSettings(c.snapshot.Settings)
	c.mu.Unlock()
	next.Language = language
	return c.UpdateSettings(ctx, next)
}

// SetTheme updates and persists the UI theme.
func (c *Controller) SetTheme(ctx context.Context, theme domain.Theme) error {
	c.mu.Lock()
	next := cloneSettings(c.snapshot.Settings)
	c.mu.Unlock()
	next.Theme = theme
	return c.UpdateSettings(ctx, next)
}

// ListAudioDevices returns available audio input devices.
func (c *Controller) ListAudioDevices(ctx context.Context) ([]domain.AudioDevice, error) {
	if c.deps.Audio == nil {
		return nil, fmt.Errorf("%w: audio recorder unavailable", domain.ErrInvalidConfig)
	}
	return c.deps.Audio.ListDevices(ctx)
}

// HasCredential reports whether a credential exists in SecretStore.
func (c *Controller) HasCredential(ctx context.Context, key string) (bool, error) {
	if c.deps.Secrets == nil {
		return false, fmt.Errorf("%w: secret store unavailable", domain.ErrInvalidConfig)
	}
	_, err := c.deps.Secrets.Get(ctx, key)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	return false, err
}

// SetCredential stores a credential in SecretStore.
func (c *Controller) SetCredential(ctx context.Context, key string, value []byte) error {
	if c.deps.Secrets == nil {
		return fmt.Errorf("%w: secret store unavailable", domain.ErrInvalidConfig)
	}
	return c.changeCredential(ctx, key, func() error { return c.deps.Secrets.Set(ctx, key, value) })
}

// DeleteCredential removes a credential from SecretStore.
func (c *Controller) DeleteCredential(ctx context.Context, key string) error {
	if c.deps.Secrets == nil {
		return fmt.Errorf("%w: secret store unavailable", domain.ErrInvalidConfig)
	}
	return c.changeCredential(ctx, key, func() error { return c.deps.Secrets.Delete(ctx, key) })
}

// TestSTTConnection tests connectivity for the selected STT provider config.
func (c *Controller) TestSTTConnection(ctx context.Context, config domain.STTConfig) error {
	config, err := c.Snapshot().Settings.ResolveSTT(config)
	if err != nil {
		return err
	}
	if err := c.checkEndpoints(ctx, domain.Settings{STT: config}); err != nil {
		return err
	}
	if c.deps.STT == nil {
		return fmt.Errorf("%w: stt registry unavailable", domain.ErrInvalidConfig)
	}
	engine, err := c.deps.STT.Engine(config.Provider)
	if err != nil {
		return err
	}
	return engine.TestConnection(ctx, config)
}

// TestLLMConnection tests connectivity for the given LLM config.
func (c *Controller) TestLLMConnection(ctx context.Context, config domain.LLMConfig) error {
	config, err := c.Snapshot().Settings.ResolveLLM(config)
	if err != nil {
		return err
	}
	if err := c.checkEndpoints(ctx, domain.Settings{LLM: config}); err != nil {
		return err
	}
	if c.deps.LLM == nil {
		return fmt.Errorf("%w: llm client unavailable", domain.ErrInvalidConfig)
	}
	rec := &recordingSession{settings: domain.Settings{LLM: config, AgentCLI: c.Snapshot().Settings.AgentCLI}}
	defer c.finishUsage(rec, 0)
	return c.deps.LLM.TestConnection(c.observeUsage(ctx, rec, domain.UsageFeatureConnection), config)
}

// ListLLMModels lists available models for the given LLM config.
func (c *Controller) ListLLMModels(ctx context.Context, config domain.LLMConfig) ([]string, error) {
	config, err := c.Snapshot().Settings.ResolveLLM(config)
	if err != nil {
		return nil, err
	}
	if err := c.checkEndpoints(ctx, domain.Settings{LLM: config}); err != nil {
		return nil, err
	}
	if c.deps.LLM == nil {
		return nil, fmt.Errorf("%w: llm client unavailable", domain.ErrInvalidConfig)
	}
	c.mu.Lock()
	generation := c.models.generation
	c.mu.Unlock()
	models, err := c.deps.LLM.ListModels(ctx, config)
	if err == nil {
		c.cacheFirstModel(ctx, config, generation, nil, models)
	}
	return models, err
}

type llmCooldownProvider interface {
	ModelCooldowns() []domain.LLMModelCooldown
	ClearModelCooldown(key string)
	ClearAllModelCooldowns()
}

// ModelCooldowns returns active temporary cooldowns reported by the LLM router.
func (c *Controller) ModelCooldowns() []domain.LLMModelCooldown {
	if p, ok := c.deps.LLM.(llmCooldownProvider); ok {
		return p.ModelCooldowns()
	}
	return nil
}

// ClearModelCooldown immediately clears an active cooldown for the given model key.
func (c *Controller) ClearModelCooldown(key string) {
	if p, ok := c.deps.LLM.(llmCooldownProvider); ok {
		p.ClearModelCooldown(key)
	}
}

// ClearAllModelCooldowns clears all active LLM model cooldowns.
func (c *Controller) ClearAllModelCooldowns() {
	if p, ok := c.deps.LLM.(llmCooldownProvider); ok {
		p.ClearAllModelCooldowns()
	}
}

// CheckPermissions queries current OS permissions and publishes updates.
func (c *Controller) CheckPermissions(ctx context.Context) (domain.PermissionStatus, error) {
	if c.deps.Native == nil {
		return domain.PermissionStatus{}, fmt.Errorf("%w: native bridge unavailable", domain.ErrInvalidConfig)
	}
	status, err := c.deps.Native.Permissions(ctx)
	if err != nil {
		return domain.PermissionStatus{}, err
	}
	c.mu.Lock()
	if c.snapshot.Permissions != status {
		c.snapshot.Permissions = status
		c.publishLocked()
	}
	c.mu.Unlock()
	return status, nil
}

// RequestPermission requests an OS permission and updates the published snapshot.
func (c *Controller) RequestPermission(ctx context.Context, permission domain.Permission) (domain.PermissionState, error) {
	if c.deps.Native == nil {
		return domain.PermissionUnknown, fmt.Errorf("%w: native bridge unavailable", domain.ErrInvalidConfig)
	}
	state, err := c.deps.Native.RequestPermission(ctx, permission)
	if status, pErr := c.deps.Native.Permissions(ctx); pErr == nil {
		c.mu.Lock()
		c.snapshot.Permissions = status
		c.publishLocked()
		c.mu.Unlock()
	} else {
		c.mu.Lock()
		setPermissionField(&c.snapshot.Permissions, permission, state)
		c.publishLocked()
		c.mu.Unlock()
	}
	return state, err
}

// OpenPermissionSettings opens System Settings for the requested permission.
func (c *Controller) OpenPermissionSettings(ctx context.Context, permission domain.Permission) error {
	if c.deps.Native == nil {
		return fmt.Errorf("%w: native bridge unavailable", domain.ErrInvalidConfig)
	}
	return c.deps.Native.OpenPermissionSettings(ctx, permission)
}

func setPermissionField(status *domain.PermissionStatus, perm domain.Permission, state domain.PermissionState) {
	switch perm {
	case domain.PermissionMicrophone:
		status.Microphone = state
	case domain.PermissionAccessibility:
		status.Accessibility = state
	case domain.PermissionInputMonitoring:
		status.InputMonitoring = state
	case domain.PermissionSpeechRecognition:
		status.SpeechRecognition = state
	case domain.PermissionScreenRecording:
		status.ScreenRecording = state
	}
}

// --- HistoryStore delegation ---

func (c *Controller) CreateHistory(ctx context.Context, entry domain.HistoryEntry) (domain.HistoryEntry, error) {
	if c.deps.Store == nil {
		return domain.HistoryEntry{}, domain.ErrInvalidConfig
	}
	out, err := c.deps.Store.CreateHistory(ctx, entry)
	if err == nil {
		c.bumpLibraryRevision()
	}
	return out, err
}

func (c *Controller) GetHistory(ctx context.Context, id int64) (domain.HistoryEntry, error) {
	if c.deps.Store == nil {
		return domain.HistoryEntry{}, domain.ErrInvalidConfig
	}
	return c.deps.Store.GetHistory(ctx, id)
}

func (c *Controller) UpdateHistory(ctx context.Context, entry domain.HistoryEntry) (domain.HistoryEntry, error) {
	if c.deps.Store == nil {
		return domain.HistoryEntry{}, domain.ErrInvalidConfig
	}
	out, err := c.deps.Store.UpdateHistory(ctx, entry)
	if err == nil {
		c.bumpLibraryRevision()
	}
	return out, err
}

func (c *Controller) DeleteHistory(ctx context.Context, id int64) error {
	if c.deps.Store == nil {
		return domain.ErrInvalidConfig
	}
	err := c.deps.Store.DeleteHistory(ctx, id)
	if err == nil {
		c.bumpLibraryRevision()
	}
	return err
}

func (c *Controller) ClearHistory(ctx context.Context) error {
	if c.deps.Store == nil {
		return domain.ErrInvalidConfig
	}
	err := c.deps.Store.ClearHistory(ctx)
	if err == nil {
		c.bumpLibraryRevision()
	}
	return err
}

func (c *Controller) SearchHistory(ctx context.Context, query domain.HistoryQuery) (domain.HistoryPage, error) {
	if c.deps.Store == nil {
		return domain.HistoryPage{}, domain.ErrInvalidConfig
	}
	return c.deps.Store.SearchHistory(ctx, query)
}

func (c *Controller) HistoryStats(ctx context.Context, query domain.HistoryQuery) (domain.HistoryStats, error) {
	if c.deps.Store == nil {
		return domain.HistoryStats{}, domain.ErrInvalidConfig
	}
	return c.deps.Store.HistoryStats(ctx, query)
}

// --- SceneStore & AppStyleStore delegation ---

func (c *Controller) ListScenes(ctx context.Context) ([]domain.Scene, error) {
	if c.deps.Store == nil {
		return nil, domain.ErrInvalidConfig
	}
	return c.deps.Store.ListScenes(ctx)
}

func (c *Controller) GetScene(ctx context.Context, id string) (domain.Scene, error) {
	if c.deps.Store == nil {
		return domain.Scene{}, domain.ErrInvalidConfig
	}
	return c.deps.Store.GetScene(ctx, id)
}

func (c *Controller) SaveScene(ctx context.Context, scene domain.Scene) (domain.Scene, error) {
	if c.deps.Store == nil {
		return domain.Scene{}, domain.ErrInvalidConfig
	}
	out, err := c.deps.Store.SaveScene(ctx, scene)
	if err == nil {
		c.bumpLibraryRevision()
	}
	return out, err
}

func (c *Controller) DeleteScene(ctx context.Context, id string) error {
	if c.deps.Store == nil {
		return domain.ErrInvalidConfig
	}
	err := c.deps.Store.DeleteScene(ctx, id)
	if err == nil {
		c.bumpLibraryRevision()
	}
	return err
}

func (c *Controller) ResetScene(ctx context.Context, id string) error {
	scene, err := c.GetScene(ctx, id)
	if err != nil {
		return err
	}
	if !scene.Builtin {
		return domain.ErrInvalidConfig
	}
	return c.DeleteScene(ctx, id)
}

func (c *Controller) ListAppStyleRules(ctx context.Context) ([]domain.AppStyleRule, error) {
	if c.deps.Store == nil {
		return nil, domain.ErrInvalidConfig
	}
	return c.deps.Store.ListAppStyleRules(ctx)
}

func (c *Controller) GetAppStyleRule(ctx context.Context, id int64) (domain.AppStyleRule, error) {
	if c.deps.Store == nil {
		return domain.AppStyleRule{}, domain.ErrInvalidConfig
	}
	return c.deps.Store.GetAppStyleRule(ctx, id)
}

func (c *Controller) SaveAppStyleRule(ctx context.Context, rule domain.AppStyleRule) (domain.AppStyleRule, error) {
	if c.deps.Store == nil {
		return domain.AppStyleRule{}, domain.ErrInvalidConfig
	}
	out, err := c.deps.Store.SaveAppStyleRule(ctx, rule)
	if err == nil {
		c.bumpLibraryRevision()
	}
	return out, err
}

func (c *Controller) DeleteAppStyleRule(ctx context.Context, id int64) error {
	if c.deps.Store == nil {
		return domain.ErrInvalidConfig
	}
	err := c.deps.Store.DeleteAppStyleRule(ctx, id)
	if err == nil {
		c.bumpLibraryRevision()
	}
	return err
}

// --- Snapshot deep-copy helpers ---

func cloneSnapshot(s domain.AppSnapshot) domain.AppSnapshot {
	s.Sync.LastErrorArgs = slices.Clone(s.Sync.LastErrorArgs)
	s.Settings = cloneSettings(s.Settings)
	s.Capsule = cloneCapsuleState(s.Capsule)
	s.Buffer = s.Buffer.Clone()
	return s
}

func cloneSettings(s domain.Settings) domain.Settings {
	s.AgentCLI.PriorityOrder = slices.Clone(s.AgentCLI.PriorityOrder)
	if enabled := s.AgentCLI.FallbackEnabled; enabled != nil {
		s.AgentCLI.FallbackEnabled = new(*enabled)
	}
	s.Providers = domain.CloneProviders(s.Providers)
	s.STT.CustomHeaders = maps.Clone(s.STT.CustomHeaders)
	s.STT.Languages = slices.Clone(s.STT.Languages)
	s.LLM = s.LLM.Clone()
	if s.Hotkeys.Bindings != nil {
		bindings := make([]domain.HotkeyBinding, len(s.Hotkeys.Bindings))
		for i, b := range s.Hotkeys.Bindings {
			if b.Modifiers != nil {
				mods := make([]domain.HotkeyModifier, len(b.Modifiers))
				copy(mods, b.Modifiers)
				b.Modifiers = mods
			}
			bindings[i] = b
		}
		s.Hotkeys.Bindings = bindings
	}
	if s.TranslationTargets != nil {
		targets := make([]string, len(s.TranslationTargets))
		copy(targets, s.TranslationTargets)
		s.TranslationTargets = targets
	}
	return s
}

func cloneCapsuleState(cs domain.CapsuleState) domain.CapsuleState {
	if cs.VisualSelect != nil {
		banner := *cs.VisualSelect
		cs.VisualSelect = &banner
	}
	if cs.LiveRevision != nil {
		revision := *cs.LiveRevision
		cs.LiveRevision = &revision
	}
	if cs.Canvas != nil {
		cs.Canvas = cloneSubtitleCanvas(cs.Canvas)
	}
	if cs.Levels != nil {
		levels := make([]float32, len(cs.Levels))
		copy(levels, cs.Levels)
		cs.Levels = levels
	}
	cs.Message = cloneMessage(cs.Message)
	return cs
}

func cloneMessage(m domain.Message) domain.Message {
	if m.Args != nil {
		args := make([]any, len(m.Args))
		copy(args, m.Args)
		m.Args = args
	}
	return m
}

// RunSetup serializes native confirmation with settings edits and sync. Keep
// the previous snapshot visible until the tested settings are committed.
func (c *Controller) RunSetup(confirm func() (domain.Settings, bool)) {
	c.settingsMu.Lock()
	defer c.settingsMu.Unlock()
	next, committed := confirm()
	if !committed {
		return
	}
	pending := errors.Is(c.checkEndpoints(context.Background(), next), domain.ErrEndpointApprovalRequired)
	c.mu.Lock()
	if modelEndpoint(c.snapshot.Settings.LLM) != modelEndpoint(next.LLM) {
		c.models = modelCache{generation: c.models.generation + 1}
	}
	c.snapshot.Settings = cloneSettings(next)
	c.snapshot.Sync.EndpointPending = pending
	c.publishLocked()
	c.mu.Unlock()
	c.wakeSync()
}
