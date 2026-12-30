package pipeline

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/canvas"
	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/llm"
	"github.com/ybbapp/mypeless/internal/scenes"
	"github.com/ybbapp/mypeless/internal/stt"
)

const (
	sttWaitingThreshold = 2500 * time.Millisecond
	sttWaitingIdleReset = 2000 * time.Millisecond
)

// Each startup owns its pending commands until the recording is published.
type recordingStart struct{ stop, cancel bool }

type paperEdit struct {
	raw, text   string
	startedTail bool
}

func (e *paperEdit) tail(full string) string {
	return canvas.TailAfterUserEdit(e.raw, full)
}

// Serialize a full ASR frame (including its publication) with a paper edit.
// Keep the original frame for aligning the next edit, even if its length changed.
type paperStream struct {
	domain.StreamingSTTEngine
	rec *recordingSession
}

func (s paperStream) StartStream(ctx context.Context, opts domain.TranscribeOptions, publish func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
	return s.StreamingSTTEngine.StartStream(ctx, opts, func(frame domain.PartialTranscript) {
		s.rec.withPaperPartial(frame, publish)
	})
}

func (rec *recordingSession) withPaperPartial(frame domain.PartialTranscript, publish func(domain.PartialTranscript)) {
	if strings.TrimSpace(frame.Text) == "" {
		return
	}
	rec.paperMu.Lock()
	defer rec.paperMu.Unlock()
	rec.lastRaw = frame.Text
	if rec.paper != nil && rec.canvas == nil {
		frame.Text = rec.paper.text + rec.paper.tail(frame.Text)
	}
	publish(frame)
}

var _ domain.LivePaperEditController = (*Controller)(nil)

func (c *Controller) ApplyLivePaperEdit(ctx context.Context, editedFullText string) error {
	c.mu.Lock()
	rec := c.rec
	c.mu.Unlock()
	if rec == nil {
		return domain.ErrNotFound
	}
	rec.paperMu.Lock()
	defer rec.paperMu.Unlock()
	if rec.canvas != nil {
		rec.canvas.feedMu.Lock()
		defer rec.canvas.feedMu.Unlock()
	}
	c.mu.Lock()
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return err
	}
	if c.stopped || c.rec != rec || rec.stopping || rec.cancelled {
		c.mu.Unlock()
		return domain.ErrNotFound
	}
	raw := rec.lastRaw
	if raw == "" {
		raw = rec.partial.Text
	}
	rec.paper = &paperEdit{raw: raw, text: editedFullText}
	c.snapshot.Capsule.LiveRevision = nil
	if cs := rec.canvas; cs != nil {
		c.mu.Unlock() // ApplyUserEdit publishes through onCanvasSnapshot.
		cs.feed.Reset()
		cs.doc.ApplyUserEdit(editedFullText)
		return nil
	}
	if rec.stopLive != nil {
		rec.stopLive()
	}
	// Keep immediate streaming publications enabled without accepting a pending AI draft.
	if rec.live == nil {
		rec.live = &livePolish{}
	}
	rec.live.draft = ""
	rec.partial.Text = editedFullText
	c.snapshot.Capsule.PartialText = editedFullText
	c.publishLocked()
	c.mu.Unlock()
	return nil
}

type recordingSession struct {
	paperMu           sync.Mutex
	lastRaw           string
	paper             *paperEdit
	stopLive          context.CancelFunc
	cli               *CLIResult
	usage             usageBatch
	options           domain.TranscribeOptions
	mode              domain.HotkeyMode
	target            domain.ActiveAppContext
	startedAt         time.Time
	visual            *VisualCaptureCollector
	ocrMu             sync.Mutex
	ocrText           string
	stopping          bool
	cancelled         bool
	cancelResetGen    uint64
	levelsStop        context.CancelFunc
	levelsDone        chan struct{}
	settings          domain.Settings
	engine            domain.STTEngine
	stream            *dictationStream
	partial           domain.PartialTranscript
	live              *livePolish
	canvas            *canvasSession
	autoStopOnSilence bool
	speechDetected    bool
	lastSpeechAt      time.Time
	lastPartialAt     time.Time
	bufferRound       bool
	polishSnapshot    *recordingPolishSnapshot
	tailQuietAt       atomic.Int64
}

func sttStageDetail(cfg domain.STTConfig, engine domain.STTEngine) string {
	switch cfg.Provider {
	case domain.STTOMLX:
		return "oMLX"
	case domain.STTSGLangOmni:
		return "Omni"
	case domain.STTAppleSpeech:
		return "Apple Speech"
	case domain.STTOpenAI:
		return "OpenAI"
	case domain.STTDeepgram:
		return "Deepgram"
	case domain.STTAssemblyAI:
		return "AssemblyAI"
	case domain.STTAliyun:
		return "Aliyun"
	case domain.STTVolcengine:
		return "Volcengine"
	}
	if engine != nil {
		if name := strings.TrimSpace(engine.Name()); name != "" {
			return name
		}
	}
	return ""
}

func llmStageDetail(cfg domain.LLMConfig, driver string) string {
	if strings.EqualFold(strings.TrimSpace(driver), string(domain.LLMCodex)) || cfg.IsCodex() {
		return "Codex"
	}
	if model := strings.TrimSpace(cfg.Model); model != "" {
		if formatted := domain.FormatModelDisplayName(model, ""); formatted != "" {
			model = formatted
		}
		if runes := []rune(model); len(runes) > 22 {
			model = string(runes[:22])
		}
		return model
	}
	return domain.FormatProviderDisplayName(cfg.Provider)
}

func (c *Controller) setCapsuleStageLocked(stage domain.CapsuleStage, detail string) {
	c.setCapsuleStageAtLocked(stage, detail, c.now())
}

func (c *Controller) setCapsuleStageAtLocked(stage domain.CapsuleStage, detail string, startedAt time.Time) {
	if c.snapshot.Capsule.Stage == stage && c.snapshot.Capsule.StageDetail == detail {
		return
	}
	c.snapshot.Capsule.Stage = stage
	c.snapshot.Capsule.StageDetail = detail
	if stage == domain.StageNone {
		c.snapshot.Capsule.StageStartedAt = time.Time{}
	} else {
		c.snapshot.Capsule.StageStartedAt = startedAt
	}
}

type hotkeyActiveResetter interface {
	ResetActive()
}

type hotkeyExternalRecordingTracker interface {
	SetExternalRecordingActive(bool)
}

type sttModelWarmer interface {
	WarmModel(context.Context, string)
}

type sttWarmer interface {
	Warm(context.Context)
}

func warmSTTEngine(engine domain.STTEngine, cfg domain.STTConfig) {
	if (cfg.Provider != domain.STTSGLangOmni && cfg.Provider != domain.STTAppleSpeech) || engine == nil {
		return
	}
	if model := strings.TrimSpace(cfg.Model); model != "" {
		if w, ok := engine.(sttModelWarmer); ok {
			go w.WarmModel(context.Background(), model)
			return
		}
	}
	if w, ok := engine.(sttWarmer); ok {
		go w.Warm(context.Background())
		return
	}
	if w, ok := engine.(sttModelWarmer); ok {
		go w.WarmModel(context.Background(), "")
	}
}

func (c *Controller) warmDictationHarness(settings domain.Settings, mode domain.HotkeyMode) {
	if !settings.LLM.IsCodex() || (!settings.AutoPolish && mode != domain.HotkeyTranslate) {
		return
	}
	warmer, ok := c.deps.LLM.(interface {
		Warmup(context.Context, domain.LLMConfig) error
	})
	if !ok {
		return
	}
	c.lifeMu.Lock()
	parent := c.lifeCtx
	c.lifeMu.Unlock()
	c.workersWg.Go(func() {
		ctx, cancel := context.WithTimeout(parent, 15*time.Second)
		defer cancel()
		_ = warmer.Warmup(ctx, settings.LLM)
	})
}

func (rec *recordingSession) tailDrainDelay(configured time.Duration, now time.Time) time.Duration {
	if quietAt := rec.tailQuietAt.Load(); quietAt != 0 {
		if age := now.Sub(time.Unix(0, quietAt)); age >= 0 && age <= 100*time.Millisecond {
			return min(configured, 50*time.Millisecond)
		}
	}
	return configured
}

func (c *Controller) resetHotkeyActive() {
	if resetter, ok := c.deps.Hotkeys.(hotkeyActiveResetter); ok {
		resetter.ResetActive()
	}
}

func (c *Controller) setExternalRecordingActive(enabled bool) {
	if tracker, ok := c.deps.Hotkeys.(hotkeyExternalRecordingTracker); ok {
		tracker.SetExternalRecordingActive(enabled)
	}
	if c.deps.OnRecordingActive != nil {
		c.deps.OnRecordingActive(enabled)
	}
}

func shouldAutoStopOnSilence(settings domain.Settings, mode domain.HotkeyMode) bool {
	if !settings.AutoStopOnSilence {
		return false
	}
	for _, b := range settings.Hotkeys.Bindings {
		if b.Mode == mode {
			return b.DoubleTap || b.Toggle
		}
	}
	return false
}

// StartRecording begins audio capture for HotkeyPTT or HotkeyTranslate.
func (c *Controller) StartRecording(ctx context.Context, mode domain.HotkeyMode) error {
	return c.startRecording(ctx, mode, false)
}

func (c *Controller) startRecording(ctx context.Context, mode domain.HotkeyMode, forceBuffer bool) error {
	if mode != domain.HotkeyPTT && mode != domain.HotkeyTranslate {
		return fmt.Errorf("%w: unsupported recording mode %q", domain.ErrInvalidConfig, mode)
	}
	if c.deps.Audio == nil {
		return fmt.Errorf("%w: audio recorder unavailable", domain.ErrInvalidConfig)
	}

	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return context.Canceled
	}
	if c.trialPage || c.recStarting != nil || c.rec != nil || c.procActive || c.polish != nil {
		c.mu.Unlock()
		return domain.ErrBusy
	}
	if mode == domain.HotkeyPTT && (forceBuffer || c.snapshot.Settings.VoiceBufferMode || c.buf.Snapshot().Visible) && c.buf.Snapshot().Phase == domain.BufferMerging {
		c.mu.Unlock()
		return domain.ErrBusy
	}
	start := &recordingStart{}
	c.recStarting = start
	c.workersWg.Add(1)
	defer func() {
		c.mu.Lock()
		c.recStarting = nil
		c.mu.Unlock()
		c.workersWg.Done()
	}()
	settings := cloneSettings(c.snapshot.Settings)
	c.resetGen++
	c.clearRemoteCapsuleLocked()
	if c.snapshot.Capsule.NeedsManualCopy {
		c.setCapsuleIdleLocked()
	}
	c.mu.Unlock()

	if err := c.checkEndpoints(ctx, domain.Settings{STT: settings.STT}); err != nil {
		c.resetHotkeyActive()
		return err
	}
	var target domain.ActiveAppContext
	if c.deps.Native != nil {
		if t, err := c.deps.Native.ActiveApp(ctx); err == nil {
			target = t
			target.SelectedText = ""
			if settings.UseSelectedText {
				if sel, err := c.deps.Native.SelectedText(ctx, target); err == nil {
					target.SelectedText = sel
				}
			}
		}
	}

	metadata := c.dictationMetadata(ctx, settings)
	applyCapsuleMicDevice(&metadata, c.resolveDictationMicDevice(ctx, settings))
	var engine domain.STTEngine
	if c.deps.STT != nil {
		engine, _ = c.deps.STT.Engine(settings.STT.Provider)
	}

	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return context.Canceled
	}
	c.mu.Unlock()

	err := c.deps.Audio.Start(ctx, domain.RecordingOptions{
		DeviceID: settings.AudioDeviceID,
	})
	if err != nil {
		log.Printf("audio start failed (mode=%s, device=%q): %v", mode, settings.AudioDeviceID, err)
		c.resetHotkeyActive()
		c.mu.Lock()
		resetGen := c.setCapsuleErrorLocked(mode, 0, mapAudioErrorKey(err))
		c.publishLocked()
		c.mu.Unlock()
		c.scheduleIdleReset(resetGen, domain.CapsuleError, c.errorResetDelay)
		return err
	}
	warmSTTEngine(engine, settings.STT)
	c.warmDictationHarness(settings, mode)

	levelsCtx, levelsCancel := context.WithCancel(context.Background())
	rec := &recordingSession{
		mode:              mode,
		target:            target,
		startedAt:         c.now(),
		visual:            NewVisualCaptureCollector(c.now()),
		levelsStop:        levelsCancel,
		levelsDone:        make(chan struct{}),
		settings:          settings,
		engine:            engine,
		autoStopOnSilence: shouldAutoStopOnSilence(settings, mode),
	}
	rec.options.Config = settings.STT
	if c.deps.Profile != nil {
		if _, err := c.deps.Profile.Reload(); err != nil {
			log.Printf("reload profile: %v", err)
		}
	}
	if c.deps.Vocabulary != nil {
		rec.options.ContextualStrings = c.deps.Vocabulary.Hints(target)
	}
	levelsCh := c.deps.Audio.LevelsChannel()
	streaming, pauseChunks := dictationSTTPaths(settings, engine)
	var samples <-chan domain.AudioChunk
	if streaming != nil || pauseChunks {
		samples = c.deps.Audio.Samples()
	}

	// Phase 1: sync latest CachedModel under c.mu, then prepare Live Canvas outside c.mu.
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		levelsCancel()
		cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = c.deps.Audio.Stop(cleanup)
		return context.Canceled
	}
	skipCanvasPrep := start.cancel
	if modelEndpoint(settings.LLM) == modelEndpoint(c.snapshot.Settings.LLM) {
		settings.LLM.CachedModel = c.snapshot.Settings.LLM.CachedModel
		rec.settings.LLM.CachedModel = settings.LLM.CachedModel
		if c.llmConfigured(settings.LLM) {
			metadata.AIModel = effectiveLLMModel(settings.LLM)
		}
	}
	c.mu.Unlock()

	var preparedCanvas *canvasSession
	if !skipCanvasPrep && settings.LiveStreamingEnabled() && samples != nil {
		preparedCanvas = c.prepareLiveCanvas(levelsCtx, rec)
	}

	// Phase 2: bind recording & prepared Live Canvas under c.mu (pure memory updates).
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		preparedCanvas.cancelAndReset()
		levelsCancel()
		cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = c.deps.Audio.Stop(cleanup)
		return context.Canceled
	}
	c.rec = rec
	c.bufPinnedOnce = false
	if mode == domain.HotkeyPTT && (forceBuffer || settings.VoiceBufferMode || c.buf.Snapshot().Visible) {
		rec.bufferRound = true
		c.buf.BeginRecording(target)
		c.snapshot.Buffer = c.buf.Snapshot()
	}
	// Manual cancel wins over a queued release. Never send cancelled audio to a stream.
	if start.cancel {
		close(rec.levelsDone)
		err := c.cancelRecordingLocked()
		preparedCanvas.cancelAndReset()
		return err
	}
	pending := *start
	if modelEndpoint(settings.LLM) == modelEndpoint(c.snapshot.Settings.LLM) {
		settings.LLM.CachedModel = c.snapshot.Settings.LLM.CachedModel
		rec.settings.LLM.CachedModel = settings.LLM.CachedModel
		if c.llmConfigured(settings.LLM) {
			metadata.AIModel = effectiveLLMModel(settings.LLM)
		}
	}
	c.capsuleLLM = settings.LLM
	if engine != nil && metadata.STTModel == "" {
		metadata.STTModel = engine.Name()
	}
	c.resetGen++
	c.capsuleTarget = domain.ActiveAppContext{}
	if c.recoveryTarget != (domain.ActiveAppContext{}) || c.snapshot.Recovery.CanInsertBack || c.snapshot.Recovery.OriginFocused {
		// Starting a new recording drops the stale recovery target while preserving
		// any unhandled recovery text on screen so it is never lost.
		c.clearRecoveryTargetLocked()
	}
	metadata.Phase = domain.CapsuleListening
	metadata.Mode = mode
	metadata.Message = domain.Message{Key: "capsule.listening"}
	if isValidExternalApp(target, c.bufferSelfPID()) {
		metadata.ReturnAppName = targetAppDisplayName(target)
	}
	c.snapshot.Capsule = metadata
	if samples != nil {
		if preparedCanvas != nil {
			c.attachLiveCanvasLocked(preparedCanvas)
		} else if settings.LiveStreamingEnabled() {
			liveCtx, stopLive := context.WithCancel(levelsCtx)
			rec.stopLive = stopLive
			c.startLivePolish(liveCtx, rec)
		}
		if pauseChunks {
			rec.stream = c.startPauseDictationLocked(rec, samples, nil)
		} else {
			rec.stream = c.startDictationStream(rec, paperStream{streaming, rec}, samples)
		}
	}
	rec.polishSnapshot = c.preloadRecordingPolish(rec.target, rec.settings, rec.mode)
	c.setExternalRecordingActive(true)
	c.publishLocked()
	c.mu.Unlock()

	if preparedCanvas != nil {
		preparedCanvas.startTickLoop(levelsCtx)
	}
	c.refreshModels(settings.LLM)

	if c.deps.ScreenOCR != nil {
		ocrFn := c.deps.ScreenOCR
		c.workersWg.Add(1)
		go func() {
			defer c.workersWg.Done()
			ocrCtx, cancelOCR := context.WithTimeout(levelsCtx, 450*time.Millisecond)
			defer cancelOCR()
			text, ocrErr := ocrFn(ocrCtx, "")
			if ocrErr != nil || strings.TrimSpace(text) == "" || levelsCtx.Err() != nil {
				return
			}
			rec.ocrMu.Lock()
			rec.ocrText = text
			rec.ocrMu.Unlock()
			c.mu.Lock()
			if c.rec == rec && !rec.stopping && !rec.cancelled {
				c.snapshot.Capsule.OCRContextReady = true
				c.publishLocked()
			}
			c.mu.Unlock()
		}()
	}

	c.workersWg.Add(1)
	go func() {
		defer c.workersWg.Done()
		c.runLevelsLoop(levelsCtx, rec, levelsCh)
	}()
	if pending.stop {
		return c.stopRecording(context.Background(), rec)
	}

	return nil
}

// StopRecording stops audio capture and runs transcription,
// polishing/translation, injection, and history persistence asynchronously.
func (c *Controller) StopRecording(ctx context.Context) error {
	return c.stopRecording(ctx, nil)
}

func (c *Controller) stopRecording(ctx context.Context, expected *recordingSession) error {
	c.mu.Lock()
	rec := c.rec
	if start := c.recStarting; !c.stopped && expected == nil && rec == nil && start != nil && !c.procActive {
		start.stop = true
		c.mu.Unlock()
		return nil
	}
	if c.stopped || rec == nil || rec.stopping || (expected != nil && expected != rec) {
		c.mu.Unlock()
		return fmt.Errorf("%w: no active recording", domain.ErrNotFound)
	}
	rec.stopping = true
	rec.levelsStop()
	c.snapshot.Capsule.LiveRevision = nil
	c.snapshot.Capsule.VisualSelect = nil
	c.snapshot.Capsule.VisualNotice = domain.Message{}
	c.setCapsuleStageLocked(domain.StageStoppingAudio, "")
	c.publishLocked()
	c.workersWg.Add(1)
	defer c.workersWg.Done()
	c.mu.Unlock()

	c.setExternalRecordingActive(false)
	c.resetHotkeyActive()
	if delay := rec.tailDrainDelay(c.deps.TailDrainDelay, time.Now()); delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
		}
	}
	buf, err := c.deps.Audio.Stop(ctx)
	<-rec.levelsDone

	if err != nil && ctx.Err() == nil && len(buf.Samples) > 0 {
		log.Printf("audio: recovering captured audio after stop error: %v", err)
		err = nil
	}
	if err != nil {
		rec.stream.cancel()
		rec.canvas.cancelAndReset()
		defer c.finishUsage(rec, 0)
		log.Printf("audio stop failed (mode=%s): %v", rec.mode, err)
		c.mu.Lock()
		c.rec = nil
		if rec.cancelled || c.stopped {
			c.mu.Unlock()
			if rec.cancelled {
				c.scheduleIdleReset(rec.cancelResetGen, domain.CapsuleCancelled, c.cancelResetDelay)
			}
			return err
		}
		if rec.bufferRound {
			c.buf.CancelRecording()
			c.snapshot.Buffer = c.buf.Snapshot()
		}
		resetGen := c.setCapsuleErrorLocked(rec.mode, 0, mapAudioErrorKey(err))
		c.publishLocked()
		c.mu.Unlock()
		c.scheduleIdleReset(resetGen, domain.CapsuleError, c.errorResetDelay)
		return err
	}

	procCtx, procCancel := context.WithCancel(context.Background())

	c.mu.Lock()
	c.rec = nil
	if rec.cancelled || c.stopped {
		c.mu.Unlock()
		c.finishUsage(rec, 0)
		procCancel()
		rec.stream.cancel()
		rec.canvas.cancelAndReset()
		if rec.cancelled {
			c.scheduleIdleReset(rec.cancelResetGen, domain.CapsuleCancelled, c.cancelResetDelay)
		}
		return nil
	}
	c.procActive = true
	c.procTarget = rec.target
	if rec.canvas != nil {
		c.canvasProcRec = rec
	} else {
		c.canvasProcRec = nil
	}
	c.procGen++
	procGen := c.procGen
	c.procCancel = func() {
		procCancel()
		rec.stream.cancel()
	}
	c.resetGen++
	c.applyPartialLocked(rec)
	c.snapshot.Capsule.Phase = domain.CapsuleTranscribing
	c.snapshot.Capsule.Duration = buf.Duration
	c.snapshot.Capsule.Message = domain.Message{Key: "capsule.transcribing"}
	c.setCapsuleStageLocked(domain.StageSTTFinalizing, sttStageDetail(rec.settings.STT, rec.engine))
	c.publishLocked()
	c.mu.Unlock()

	c.workersWg.Add(1)
	go func() {
		defer c.workersWg.Done()
		defer procCancel()
		defer rec.stream.cancel()
		c.runDictationPipeline(procCtx, procGen, rec, buf)
	}()

	return nil
}

// CancelRecording aborts active dictation or dismisses a recoverable result.
func (c *Controller) CancelRecording(_ context.Context) error {
	c.mu.Lock()
	return c.cancelRecordingLocked()
}

// cancelRecordingLocked consumes c.mu and releases it before stopping audio.
func (c *Controller) cancelRecordingLocked() error {
	rec := c.rec
	procActive := c.procActive
	procCancel := c.procCancel

	if rec == nil && !procActive && c.recStarting != nil {
		c.recStarting.cancel = true
		c.mu.Unlock()
		return nil
	}
	if (rec == nil || rec.cancelled) && !procActive {
		if c.buf.Snapshot().Phase == domain.BufferMerging {
			c.mu.Unlock()
			c.cancelActiveBufferMerge()
			c.buf.CancelRecording()
			c.publishBuffer()
			return nil
		}
		if c.snapshot.Capsule.NeedsManualCopy || c.remoteCapsuleActive {
			c.clearRemoteCapsuleLocked()
			c.resetGen++
			c.setCapsuleIdleLocked()
		}
		c.mu.Unlock()
		return nil
	}
	c.workersWg.Add(1)
	defer c.workersWg.Done()

	var mode domain.HotkeyMode
	var stopAudio bool
	var procCanvas *canvasSession
	if rec != nil {
		stopAudio = !rec.stopping
		rec.stopping = true
		rec.levelsStop()
		rec.cancelled = true
		mode = rec.mode
		if rec.bufferRound {
			c.buf.CancelRecording()
			c.snapshot.Buffer = c.buf.Snapshot()
		}
	}
	if procActive {
		mode = c.snapshot.Capsule.Mode
		if c.canvasProcRec != nil {
			procCanvas = c.canvasProcRec.canvas
		}
		c.procActive = false
		c.procTarget = domain.ActiveAppContext{}
		c.canvasProcRec = nil
		c.canvasSkip = nil
		c.procGen++
		c.procCancel = nil
	}
	c.capsuleTarget = domain.ActiveAppContext{}
	c.resetGen++
	resetGen := c.resetGen
	if rec != nil {
		rec.cancelResetGen = resetGen
	}
	c.snapshot.Capsule = domain.CapsuleState{
		Phase:   domain.CapsuleCancelled,
		Mode:    mode,
		Message: domain.Message{Key: "capsule.cancelled"},
	}
	c.publishLocked()
	c.mu.Unlock()

	if procCancel != nil {
		procCancel()
	}
	if rec != nil {
		c.setExternalRecordingActive(false)
		c.resetHotkeyActive()
		rec.stream.cancel()
		rec.canvas.cancelAndReset()
	} else if procCanvas != nil {
		procCanvas.cancelAndReset()
	}
	if stopAudio {
		defer c.finishUsage(rec, 0)
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = c.deps.Audio.Stop(cleanupCtx)
		cancel()
		<-rec.levelsDone
		c.mu.Lock()
		c.rec = nil
		c.mu.Unlock()
	}
	if rec == nil || stopAudio {
		c.scheduleIdleReset(resetGen, domain.CapsuleCancelled, c.cancelResetDelay)
	}
	return nil
}

func (c *Controller) runLevelsLoop(ctx context.Context, rec *recordingSession, levelsCh <-chan float32) {
	defer func() {
		close(rec.levelsDone)
		if ctx.Err() == nil {
			_ = c.stopRecording(context.Background(), rec)
		}
	}()

	levels := make([]float32, 0, maxWaveformLevels)
	var tailRMS [40]float64
	var tailFrames, quietTail int
	var tailThreshold float64
	ticker := time.NewTicker(levelPublishInterval)
	defer ticker.Stop()

	dirty := false
	lastPublish := time.Time{}
	lastFocusCheck := time.Time{}
	noiseFloor := float32(0.012)
	consecutiveSpeech := 0
	autoStopped := false
	var voiceWaitSince time.Time
	var lastVoiceAt time.Time

	checkFocusDrift := func(now time.Time) {
		if rec.target.ProcessID <= 0 || isSelfApp(rec.target, c.bufferSelfPID()) {
			return
		}
		peeker, ok := c.deps.Native.(domain.ActiveAppPeeker)
		if !ok {
			return
		}
		if !lastFocusCheck.IsZero() && now.Sub(lastFocusCheck) < c.focusDriftPollInterval {
			return
		}
		lastFocusCheck = now
		actual, err := peeker.PeekActiveApp(ctx)
		if err != nil || actual.ProcessID <= 0 {
			return
		}
		drifted := actual.ProcessID != rec.target.ProcessID
		c.mu.Lock()
		if c.rec == rec && !rec.stopping && !rec.cancelled && c.snapshot.Capsule.FocusDrifted != drifted {
			c.snapshot.Capsule.FocusDrifted = drifted
			if drifted {
				c.snapshot.Capsule.ReturnAppName = targetAppDisplayName(rec.target)
			}
			c.publishLocked()
		}
		c.mu.Unlock()
	}

	updateSTTWaiting := func(now time.Time) {
		if rec.stream == nil || !rec.stream.isConnected() {
			return
		}
		c.mu.Lock()
		if c.rec != rec || rec.stopping || rec.cancelled {
			c.mu.Unlock()
			return
		}
		lastPartial := rec.lastPartialAt
		stage := c.snapshot.Capsule.Stage
		if !lastPartial.IsZero() && !voiceWaitSince.IsZero() && !lastPartial.Before(voiceWaitSince) {
			voiceWaitSince = time.Time{}
			if stage == domain.StageSTTWaiting {
				c.setCapsuleStageLocked(domain.StageNone, "")
				c.publishLocked()
			}
			c.mu.Unlock()
			return
		}
		if voiceWaitSince.IsZero() {
			c.mu.Unlock()
			return
		}
		if !lastVoiceAt.IsZero() && now.Sub(lastVoiceAt) > sttWaitingIdleReset && stage != domain.StageSTTWaiting {
			voiceWaitSince = time.Time{}
			c.mu.Unlock()
			return
		}
		if stage == domain.StageNone && now.Sub(voiceWaitSince) >= sttWaitingThreshold {
			c.setCapsuleStageAtLocked(domain.StageSTTWaiting, sttStageDetail(rec.settings.STT, rec.engine), voiceWaitSince)
			c.publishLocked()
		}
		c.mu.Unlock()
	}

	maybeAutoStop := func(now time.Time) {
		if levelsCh == nil || !rec.autoStopOnSilence || autoStopped {
			return
		}
		c.mu.Lock()
		active := c.rec == rec && !rec.stopping && !rec.cancelled
		armed := rec.speechDetected
		lastSpeech := rec.lastSpeechAt
		c.mu.Unlock()
		if !active || !armed || lastSpeech.IsZero() || now.Sub(lastSpeech) < c.silenceAutoStopDelay {
			return
		}
		autoStopped = true
		c.workersWg.Add(1)
		go func() {
			defer c.workersWg.Done()
			_ = c.stopRecording(context.Background(), rec)
		}()
	}

	publish := func() {
		c.mu.Lock()
		if c.rec != rec || rec.stopping {
			c.mu.Unlock()
			return
		}
		dur := c.now().Sub(rec.startedAt)
		if dur < 0 {
			dur = 0
		}
		copied := make([]float32, len(levels))
		copy(copied, levels)
		c.snapshot.Capsule.Levels = copied
		c.snapshot.Capsule.Duration = dur
		c.applyPartialLocked(rec)
		c.publishLocked()
		c.mu.Unlock()
		dirty = false
		lastPublish = c.now()
	}

	for {
		select {
		case <-ctx.Done():
			return
		case lvl, ok := <-levelsCh:
			if !ok {
				// Preview is optional. Only the recorder can confirm capture ended.
				levelsCh = nil
				continue
			}
			if lvl < 0 {
				lvl = 0
			} else if lvl > 1 {
				lvl = 1
			}
			if c.deps.TailDrainDelay > 50*time.Millisecond {
				tailRMS[tailFrames%len(tailRMS)] = float64(lvl)
				tailFrames++
				if tailFrames == 1 || tailFrames%4 == 0 {
					tailThreshold = stt.ComputeAdaptiveVAD(tailRMS[:min(tailFrames, len(tailRMS))]).Threshold
				}
				if float64(lvl) < tailThreshold {
					quietTail++
					if quietTail >= 2 {
						rec.tailQuietAt.Store(time.Now().UnixNano())
					}
				} else {
					quietTail = 0
					rec.tailQuietAt.Store(0)
				}
			}
			now := c.now()
			if rec.stream != nil && lvl >= 0.04 {
				if voiceWaitSince.IsZero() {
					voiceWaitSince = now
				}
				lastVoiceAt = now
			}
			if rec.autoStopOnSilence {
				speechThresh := max(float32(0.045), noiseFloor*3.0)
				activeThresh := max(float32(0.028), noiseFloor*2.2)
				if lvl < activeThresh {
					noiseFloor = noiseFloor*0.95 + lvl*0.05
					if noiseFloor < 0.005 {
						noiseFloor = 0.005
					} else if noiseFloor > 0.04 {
						noiseFloor = 0.04
					}
					consecutiveSpeech = 0
				} else {
					c.mu.Lock()
					if c.rec == rec && !rec.stopping && !rec.cancelled {
						if rec.speechDetected {
							rec.lastSpeechAt = now
						} else if now.Sub(rec.startedAt) >= c.silenceKeyGuardDelay && lvl >= speechThresh {
							consecutiveSpeech++
							if consecutiveSpeech >= 2 {
								rec.speechDetected = true
								rec.lastSpeechAt = now
							}
						}
					}
					c.mu.Unlock()
				}
				maybeAutoStop(now)
			}
			if len(levels) >= maxWaveformLevels {
				copy(levels, levels[1:])
				levels[len(levels)-1] = lvl
			} else {
				levels = append(levels, lvl)
			}
			dirty = true
			updateSTTWaiting(now)
			if lastPublish.IsZero() || now.Sub(lastPublish) >= levelPublishInterval {
				publish()
			}
		case <-ticker.C:
			if levelsCh == nil && !c.deps.Audio.IsRecording() {
				return
			}
			now := c.now()
			maybeAutoStop(now)
			updateSTTWaiting(now)
			checkFocusDrift(now)
			if dirty || now.Sub(lastPublish) >= 2*levelPublishInterval {
				publish()
			}
		}
	}
}

func (c *Controller) runDictationPipeline(
	procCtx context.Context,
	procGen uint64,
	rec *recordingSession,
	buf domain.AudioBuffer,
) {
	mode, target, settings := rec.mode, rec.target, rec.settings
	defer c.finishUsage(rec, 0)
	defer rec.canvas.cancelAndReset()
	focusWatchCtx, stopFocusWatch := context.WithCancel(procCtx)
	defer stopFocusWatch()
	if target.ProcessID > 0 && !isSelfApp(target, c.bufferSelfPID()) {
		if peeker, ok := c.deps.Native.(domain.ActiveAppPeeker); ok {
			c.workersWg.Add(1)
			go func() {
				defer c.workersWg.Done()
				c.watchProcFocusDrift(focusWatchCtx, procGen, target, peeker)
			}()
		}
	}
	var trans domain.Transcription
	fail := func(key string) {
		stopFocusWatch()
		rec.canvas.cancelAndReset()
		saved := c.saveDictationHistory(procCtx, rec, buf, domain.HistoryEntry{RawText: trans.Text, OutputStatus: domain.OutputFailed, OutputMessage: domain.Message{Key: key}}, true)
		if saved {
			c.bumpLibraryRevision()
		}
		c.mu.Lock()
		if !c.procActive || c.procGen != procGen {
			c.mu.Unlock()
			return
		}
		c.procActive = false
		c.procTarget = domain.ActiveAppContext{}
		c.canvasProcRec = nil
		c.canvasSkip = nil
		c.procCancel = nil
		if rec.bufferRound {
			c.buf.CancelRecording()
			c.snapshot.Buffer = c.buf.Snapshot()
		}
		resetGen := c.setCapsuleErrorLocked(mode, buf.Duration, key)
		c.publishLocked()
		c.mu.Unlock()
		c.scheduleIdleReset(resetGen, domain.CapsuleError, c.errorResetDelay)
	}

	isCancelled := func() bool {
		if procCtx.Err() != nil {
			return true
		}
		c.mu.Lock()
		active := c.procActive && c.procGen == procGen
		c.mu.Unlock()
		return !active
	}

	setPhase := func(phase domain.CapsulePhase, msgKey string) bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		if procCtx.Err() != nil || !c.procActive || c.procGen != procGen {
			return false
		}
		c.snapshot.Capsule.Phase = phase
		c.snapshot.Capsule.Message = domain.Message{Key: msgKey}
		if phase == domain.CapsuleInjecting {
			c.setCapsuleStageLocked(domain.StageInjecting, "")
		}
		c.publishLocked()
		return true
	}

	setStage := func(stage domain.CapsuleStage, detail string) bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		if procCtx.Err() != nil || !c.procActive || c.procGen != procGen {
			return false
		}
		c.setCapsuleStageLocked(stage, detail)
		c.publishLocked()
		return true
	}

	if isCancelled() {
		return
	}

	// 1. Speech-to-text transcription.
	var streamed bool
	var usedIncremental bool
	var triedStream bool
	var err error
	llmAvailable := c.deps.LLM != nil && c.llmConfigured(settings.LLM)
	canLLMJudge := rec.paper == nil && mode == domain.HotkeyPTT && settings.AutoPolish && llmAvailable && !(settings.UseSelectedText && strings.TrimSpace(target.SelectedText) != "")
	// Even a quick commit must cover audio recorded after the last partial.
	if rec.engine == nil {
		fail("capsule.errors.stt_not_configured")
		return
	}
	speechCtx, cancelSpeech := context.WithTimeout(procCtx, stt.TranscriptionTimeout)
	var sawSTTFinalMetric atomic.Bool
	speechCtx = c.withSTTMetricsObserver(speechCtx, rec.settings.STT, rec.engine, func() bool {
		return c.procActive && c.procGen == procGen
	}, func() {
		sawSTTFinalMetric.Store(true)
	})
	sttStarted := c.now()
	if rec.stream != nil && rec.stream.pause != nil {
		trans, err = rec.stream.pause.finish(speechCtx, buf, func() {
			setStage(domain.StageSTTFallback, sttStageDetail(rec.settings.STT, rec.engine))
		})
		streamed = true
	} else if rec.stream != nil {
		triedStream = true
		trans, streamed, usedIncremental = rec.stream.finishWithMode(speechCtx, buf, canLLMJudge)
	}
	cancelSpeech()
	if !streamed && !isCancelled() {
		if triedStream {
			setStage(domain.StageSTTFallback, sttStageDetail(rec.settings.STT, rec.engine))
		}
		speechCtx, cancelSpeech = context.WithTimeout(procCtx, stt.TranscriptionTimeout)
		speechCtx = c.withSTTMetricsObserver(speechCtx, rec.settings.STT, rec.engine, func() bool {
			return c.procActive && c.procGen == procGen
		}, func() {
			sawSTTFinalMetric.Store(true)
		})
		sttStarted = c.now()
		trans, err = rec.engine.Transcribe(speechCtx, buf, rec.options)
		cancelSpeech()
	}
	sttElapsed := c.now().Sub(sttStarted)
	if isCancelled() {
		return
	}
	preservedPartial := false
	if err != nil && (rec.stream == nil || rec.stream.pause == nil) && !errors.Is(err, domain.ErrNoSpeech) && strings.TrimSpace(trans.Text) == "" {
		c.mu.Lock()
		partialFallback := rec.partial
		c.mu.Unlock()
		if strings.TrimSpace(partialFallback.Text) != "" {
			log.Printf("stt finalize failed (provider=%s, duration=%s): %v; preserving non-empty streaming partial (runes=%d)",
				settings.STT.Provider, buf.Duration, err, utf8.RuneCountInString(partialFallback.Text))
			trans = domain.Transcription{
				Text:     partialFallback.Text,
				Language: partialFallback.Language,
			}
			streamed = true
			preservedPartial = true
			err = nil
		}
	}
	if err != nil || strings.TrimSpace(trans.Text) == "" {
		if err == nil {
			err = domain.ErrNoSpeech
		}
		var peak, energy float64
		for _, sample := range buf.Samples {
			value := float64(sample)
			peak = max(peak, math.Abs(value))
			energy += value * value
		}
		rms := math.Sqrt(energy / float64(max(1, len(buf.Samples))))
		log.Printf("stt transcribe failed (provider=%s, duration=%s, samples=%d, peak=%.5f, rms=%.5f): %v", settings.STT.Provider, buf.Duration, len(buf.Samples), peak, rms, err)
		trans = domain.Transcription{}
		fail(mapSTTErrorKey(err))
		return
	}

	rawText := trans.Text
	if !preservedPartial && rec.paper != nil && rec.canvas == nil {
		rawText = rec.paper.text + rec.paper.tail(rawText)
	}
	if rec.canvas == nil && rec.visual != nil && rec.visual.Count() > 0 {
		rawText = ProjectMarkersIntoTranscript(rawText, buf.Duration.Milliseconds(), rec.visual.Anchors())
	}
	processedText := rawText
	c.mu.Lock()
	if !c.procActive || c.procGen != procGen {
		c.mu.Unlock()
		return
	}
	if language := strings.TrimSpace(trans.Language); language != "" {
		c.snapshot.Capsule.Language = language
	} else {
		trans.Language = effectiveSTTLanguage(settings.STT)
		if streamed && rec.partial.Language != "" {
			trans.Language = rec.partial.Language
		}
		c.snapshot.Capsule.Language = trans.Language
	}
	if rec.canvas == nil {
		c.snapshot.Capsule.PartialText = processedText
	}
	if !sawSTTFinalMetric.Load() {
		c.applySTTDurationFallbackLocked(rec.settings.STT, rec.engine, sttElapsed, buf.Duration)
	} else if buf.Duration > 0 && (c.snapshot.Capsule.Telemetry == nil || c.snapshot.Capsule.Telemetry.AudioDurationMS <= 0) {
		tel := cloneCaptionTelemetry(c.ensureCapsuleTelemetryLocked(rec.settings.STT, rec.engine))
		tel.AudioDurationMS = buf.Duration.Milliseconds()
		c.snapshot.Capsule.Telemetry = tel
	}
	c.publishLocked()
	c.mu.Unlock()

	// 2. Optional translation or AI polish.
	var llmProvider, sceneID, sceneName string
	var polishSuccessKey string
	var canvasLearnSnap domain.SubtitleCanvas
	polishStatus := domain.PolishNone
	var polishMessage domain.Message
	direct := false

	polishWithReplay := func(resolved resolvedPolish, inputText string, allowReplay bool) (finalRaw, polished string, skipped bool, err error) {
		finalRaw = inputText
		buildReq := func(text string, canReplay bool) domain.PolishRequest {
			req := resolved.polishRequest(text, trans.Language, target)
			if rec.visual != nil {
				req.Images = rec.visual.Images()
			}
			rec.ocrMu.Lock()
			ocrText := rec.ocrText
			rec.ocrMu.Unlock()
			req.ScreenContext = CombineScreenContext(VisualMarkers(req.Images), ocrText)
			req.CanRequestFullASR = canReplay
			if settings.ContextAdaptation {
				if resolved.scene.Kind == domain.SceneSocialReply {
					req.PersonalStyleExamples = rec.recordingStyleExamples(procCtx, c)
				}
				req.RecentContext = c.recentContext(target, text)
			}
			return req
		}

		req := buildReq(finalRaw, allowReplay)
		usageCtx := c.observeUsage(procCtx, rec, domain.UsageFeaturePolish)
		polished, skipped, err = c.polishDictation(usageCtx, procGen, settings.LLM, req)
		if isCancelled() || skipped || err != nil || !allowReplay || !isFullASRReplayToken(polished) {
			return finalRaw, polished, skipped, err
		}

		log.Printf("stt: polish model requested full-audio replay (prev_runes=%d)", utf8.RuneCountInString(finalRaw))
		c.mu.Lock()
		if c.procActive && c.procGen == procGen && procCtx.Err() == nil {
			c.snapshot.Capsule.Phase = domain.CapsuleTranscribing
			c.snapshot.Capsule.Message = domain.Message{Key: "capsule.transcribing"}
			c.snapshot.Capsule.PartialText = ""
			c.snapshot.Capsule.PolishedText = ""
			c.setCapsuleStageLocked(domain.StageSTTFallback, sttStageDetail(rec.settings.STT, rec.engine))
			c.publishLocked()
		}
		c.mu.Unlock()

		reSpeechCtx, cancelReSpeech := context.WithTimeout(procCtx, stt.TranscriptionTimeout)
		reTrans, reErr := rec.engine.Transcribe(reSpeechCtx, buf, rec.options)
		cancelReSpeech()
		if isCancelled() {
			return finalRaw, "", false, context.Canceled
		}
		if reErr == nil && strings.TrimSpace(reTrans.Text) != "" {
			finalRaw = reTrans.Text
			if rec.visual != nil && rec.visual.Count() > 0 {
				finalRaw = ProjectMarkersIntoTranscript(finalRaw, buf.Duration.Milliseconds(), rec.visual.Anchors())
			}
			if lang := strings.TrimSpace(reTrans.Language); lang != "" {
				trans.Language = lang
			}
		} else {
			log.Printf("stt: full-audio replay failed or returned empty (err=%v), falling back to incremental transcript", reErr)
		}

		c.mu.Lock()
		if c.procActive && c.procGen == procGen && procCtx.Err() == nil {
			if lang := strings.TrimSpace(trans.Language); lang != "" {
				c.snapshot.Capsule.Language = lang
			}
			c.snapshot.Capsule.PartialText = finalRaw
			c.publishLocked()
		}
		c.mu.Unlock()

		retryReq := buildReq(finalRaw, false)
		retryUsageCtx := c.observeUsage(procCtx, rec, domain.UsageFeaturePolish)
		polished, skipped, err = c.polishDictationWithSuppress(retryUsageCtx, procGen, settings.LLM, retryReq, true)
		if isCancelled() {
			return finalRaw, "", false, context.Canceled
		}
		if !skipped && err == nil && isFullASRReplayToken(polished) {
			log.Printf("stt: polish model repeated replay token on retry; falling back to transcript")
			return finalRaw, "", false, nil
		}
		return finalRaw, polished, skipped, err
	}

	if mode == domain.HotkeyTranslate {
		if !llmAvailable {
			fail("capsule.errors.llm_failed")
			return
		}
		targetLang := strings.TrimSpace(settings.TranslationLanguage)
		if targetLang == "" && len(settings.TranslationTargets) > 0 {
			targetLang = strings.TrimSpace(settings.TranslationTargets[0])
		}
		if targetLang == "" {
			targetLang = "en"
		}
		req := domain.TranslateRequest{
			Text:           processedText,
			SourceLanguage: trans.Language,
			TargetLanguage: targetLang,
		}
		usageCtx := c.observeUsage(procCtx, rec, domain.UsageFeatureTranslate)
		translated, _, err := c.runDictationAI(usageCtx, procGen, settings.LLM, false, false, func(ctx context.Context, config domain.LLMConfig, onDelta func(string)) (string, error) {
			if streaming, ok := c.deps.LLM.(domain.StreamingLLMClient); ok {
				return streaming.TranslateStream(ctx, config, req, onDelta)
			}
			return c.deps.LLM.Translate(ctx, config, req)
		})
		if isCancelled() {
			return
		}
		if err == errNoDictationModel {
			fail("capsule.errors.llm_failed")
			return
		}
		if err != nil {
			log.Printf("llm translate failed (baseUrl=%s, model=%s): %v", settings.LLM.BaseURL, settings.LLM.Model, err)
			fail(mapLLMErrorKey(err))
			return
		}
		processedText = translated
		polishStatus = domain.PolishDone
		llmProvider = settings.LLM.Provider
		sceneID = string(domain.SceneTranslation)
		sceneName = "Translation"
	} else if rec.canvas != nil && mode == domain.HotkeyPTT {
		resolved := rec.recordingPolish(procCtx, c)
		resolvedScene := resolved.scene

		if directRes, ok := rec.canvas.tryZeroLatencyCommit(rawText, settings, target, resolvedScene); ok {
			canvasLearnSnap = directRes.finalSnap
			processedText = strings.TrimSpace(directRes.text)
			c.mu.Lock()
			if c.procActive && c.procGen == procGen {
				c.snapshot.Capsule.CanSkipPolish = false
				c.snapshot.Capsule.PartialText = processedText
				c.publishLocked()
			}
			c.mu.Unlock()
			polishStatus = domain.PolishDone
			if directRes.driver != "" {
				llmProvider = directRes.driver
			} else {
				llmProvider = settings.LLM.Provider
			}
			sceneID = resolvedScene.ID
			sceneName = resolvedScene.Name
		} else {
			flushCtx, flushCancel := context.WithCancel(procCtx)
			attempt := &polishAttempt{cancel: flushCancel}
			c.mu.Lock()
			if c.procActive && c.procGen == procGen && procCtx.Err() == nil {
				c.polish = attempt
				c.canvasSkip = rec.canvas
				c.snapshot.Capsule.Phase = domain.CapsulePolishing
				c.snapshot.Capsule.Message = domain.Message{Key: "capsule.polishing"}
				c.snapshot.Capsule.CanSkipPolish = true
				if c.llmConfigured(settings.LLM) {
					c.snapshot.Capsule.AIModel = effectiveLLMModel(settings.LLM)
				}
				c.setCapsuleStageLocked(domain.StageCanvasFinalizing, llmStageDetail(settings.LLM, rec.canvas.currentDriver()))
				c.publishLocked()
				if c.deps.Hotkeys != nil {
					c.deps.Hotkeys.SetPolishSkipEnabled(true)
				}
			}
			c.mu.Unlock()

			allowCanvasReplay := canLLMJudge && usedIncremental && !rec.canvas.doc.HasSelfEdit()
			res := rec.canvas.flushAndCommitWithReplay(flushCtx, rawText, allowCanvasReplay)
			didCanvasReplay := false
			if res.requestFullASR {
				c.mu.Lock()
				attemptSkipped := attempt.skipped
				c.mu.Unlock()
				if allowCanvasReplay && !res.skipped && !attemptSkipped && !isCancelled() {
					didCanvasReplay = true
					log.Printf("stt: live canvas agent requested full-audio replay (prev_runes=%d)", utf8.RuneCountInString(rawText))
					c.mu.Lock()
					if c.procActive && c.procGen == procGen && procCtx.Err() == nil {
						c.snapshot.Capsule.Phase = domain.CapsuleTranscribing
						c.snapshot.Capsule.Message = domain.Message{Key: "capsule.transcribing"}
						c.setCapsuleStageLocked(domain.StageSTTFallback, sttStageDetail(rec.settings.STT, rec.engine))
						c.publishLocked()
					}
					c.mu.Unlock()

					reSpeechCtx, cancelReSpeech := context.WithTimeout(procCtx, stt.TranscriptionTimeout)
					reTrans, reErr := rec.engine.Transcribe(reSpeechCtx, buf, rec.options)
					cancelReSpeech()
					if isCancelled() {
						flushCancel()
						rec.canvas.cancelAndReset()
						return
					}
					reText := ""
					if reErr == nil && strings.TrimSpace(reTrans.Text) != "" {
						reText = reTrans.Text
						if rec.visual != nil && rec.visual.Count() > 0 {
							reText = ProjectMarkersIntoTranscript(reText, buf.Duration.Milliseconds(), rec.visual.Anchors())
						}
						rawText = reText
						if lang := strings.TrimSpace(reTrans.Language); lang != "" {
							trans.Language = lang
						}
					} else {
						log.Printf("stt: live canvas full-audio replay failed or returned empty (err=%v), continuing with incremental transcript", reErr)
					}

					c.mu.Lock()
					attemptSkipped = attempt.skipped
					if c.procActive && c.procGen == procGen && procCtx.Err() == nil {
						if lang := strings.TrimSpace(trans.Language); lang != "" {
							c.snapshot.Capsule.Language = lang
						}
						c.snapshot.Capsule.Phase = domain.CapsulePolishing
						c.snapshot.Capsule.Message = domain.Message{Key: "capsule.polishing"}
						c.setCapsuleStageLocked(domain.StageCanvasFinalizing, llmStageDetail(settings.LLM, rec.canvas.currentDriver()))
						c.publishLocked()
					}
					c.mu.Unlock()

					if attemptSkipped || rec.canvas.isSkipped() {
						rec.canvas.cancelAndReset()
						res = canvasCommitResult{text: rawText, skipped: true, driver: res.driver}
					} else {
						res = rec.canvas.flushAfterReplay(flushCtx, reText)
					}
				} else {
					rec.canvas.cancelAndReset()
					res = canvasCommitResult{text: rawText, skipped: res.skipped || attemptSkipped, driver: res.driver}
				}
			}
			flushCancel()
			canvasLearnSnap = res.finalSnap
			processedText = res.text
			if rec.paper == nil {
				processedText = strings.TrimSpace(processedText)
			}

			c.mu.Lock()
			skipped := res.skipped
			if !skipped {
				skipped = attempt.skipped
			}
			c.polish = nil
			c.canvasSkip = nil
			if c.deps.Hotkeys != nil {
				c.deps.Hotkeys.SetPolishSkipEnabled(false)
			}
			if c.procActive && c.procGen == procGen {
				c.snapshot.Capsule.CanSkipPolish = false
				c.snapshot.Capsule.PartialText = processedText
				c.publishLocked()
			}
			c.mu.Unlock()

			if isCancelled() {
				return
			}
			switch {
			case skipped:
				polishSuccessKey = "capsule.polishSkipped"
				polishStatus = domain.PolishSkipped
			case rec.paper == nil && (res.flushErr != nil || !res.finalApplied) && llmAvailable:
				fallbackInput := strings.TrimSpace(rawText)
				if res.hasSelfEdit {
					fallbackInput = processedText
				} else if fallbackInput == "" {
					fallbackInput = processedText
				}
				if fallbackInput == "" {
					if res.flushErr != nil {
						polishStatus = domain.PolishFailed
						polishMessage = domain.Message{Key: mapPolishErrorKey(res.flushErr)}
					} else {
						polishStatus = domain.PolishDone
						if res.driver != "" {
							llmProvider = res.driver
						} else {
							llmProvider = settings.LLM.Provider
						}
						sceneID = resolvedScene.ID
						sceneName = resolvedScene.Name
					}
					break
				}
				c.mu.Lock()
				if c.procActive && c.procGen == procGen {
					c.snapshot.Capsule.Canvas = nil
					c.snapshot.Capsule.PartialText = fallbackInput
					c.publishLocked()
				}
				c.mu.Unlock()

				var polished string
				var fbSkipped bool
				var fbErr error
				fallbackInput, polished, fbSkipped, fbErr = polishWithReplay(resolved, fallbackInput, canLLMJudge && usedIncremental && !res.hasSelfEdit && !didCanvasReplay)
				if !res.hasSelfEdit {
					rawText = fallbackInput
				}
				if isCancelled() {
					return
				}
				if fbSkipped {
					if !res.hasSelfEdit && processedText == "" {
						processedText = fallbackInput
					}
					polishSuccessKey = "capsule.polishSkipped"
					polishStatus = domain.PolishSkipped
				} else if fbErr != nil || strings.TrimSpace(polished) == "" {
					log.Printf("live canvas fallback polish failed (baseUrl=%s, model=%s): %v", settings.LLM.BaseURL, settings.LLM.Model, fbErr)
					if !res.hasSelfEdit && processedText == "" {
						processedText = fallbackInput
					}
					polishStatus = domain.PolishFailed
					errForKey := fbErr
					if errForKey == nil {
						errForKey = res.flushErr
					}
					polishMessage = domain.Message{Key: mapPolishErrorKey(errForKey)}
				} else {
					cleaned := strings.TrimSpace(domain.StripPolishMarkers(fallbackInput, polished))
					if cleaned == "" {
						if !res.hasSelfEdit && processedText == "" {
							processedText = fallbackInput
						}
						polishStatus = domain.PolishFailed
						polishMessage = domain.Message{Key: "history.polishReason.empty"}
					} else {
						processedText = cleaned
						canvasLearnSnap = domain.SubtitleCanvas{}
						polishStatus = domain.PolishDone
						if cand := c.activeLLMCandidate(settings.LLM); strings.TrimSpace(cand.Provider) != "" {
							llmProvider = cand.Provider
						} else {
							llmProvider = settings.LLM.Provider
						}
						sceneID = resolvedScene.ID
						sceneName = resolvedScene.Name
					}
				}
			case res.flushErr != nil:
				polishStatus = domain.PolishFailed
				polishMessage = domain.Message{Key: mapPolishErrorKey(res.flushErr)}
			default:
				polishStatus = domain.PolishDone
				if res.driver != "" {
					llmProvider = res.driver
				} else {
					llmProvider = settings.LLM.Provider
				}
				sceneID = resolvedScene.ID
				sceneName = resolvedScene.Name
			}
		}
	} else if settings.AutoPolish && llmAvailable {
		resolved := rec.recordingPolish(procCtx, c)
		resolvedScene, combinedInst := resolved.scene, resolved.instructions

		hasVisual := rec.visual != nil && rec.visual.Count() > 0
		if !hasVisual && shouldFastPathPolish(rawText, mode, resolvedScene, combinedInst, settings, target) {
			direct = true
			polishSuccessKey = "capsule.fastPathSuccess"
			polishStatus = domain.PolishFastPath
		} else {
			var polished string
			var skipped bool
			rawText, polished, skipped, err = polishWithReplay(resolved, rawText, canLLMJudge && usedIncremental)
			if isCancelled() {
				return
			}
			if skipped {
				processedText = rawText
				polishSuccessKey = "capsule.polishSkipped"
				polishStatus = domain.PolishSkipped
			} else if err != nil || strings.TrimSpace(polished) == "" {
				log.Printf("llm polish failed (baseUrl=%s, model=%s): %v", settings.LLM.BaseURL, settings.LLM.Model, err)
				processedText = rawText
				polishStatus = domain.PolishFailed
				polishMessage = domain.Message{Key: mapPolishErrorKey(err)}
			} else {
				processedText = strings.TrimSpace(domain.StripPolishMarkers(rawText, polished))
				if processedText == "" {
					processedText = rawText
					polishStatus = domain.PolishFailed
					polishMessage = domain.Message{Key: "history.polishReason.empty"}
				} else {
					polishStatus = domain.PolishDone
					llmProvider = settings.LLM.Provider
					sceneID = resolvedScene.ID
					sceneName = resolvedScene.Name
				}
			}
		}
	} else {
		direct = utf8.RuneCountInString(strings.TrimSpace(rawText)) < settings.EffectivePolishMinChars()
	}

	if rec.cli != nil {
		rec.cli.Unavailable = settings.AutoPolish && !llmAvailable
		if rec.cli.raw || rec.cli.Unavailable {
			direct = false // Return the literal transcript, including short phrases.
		}
		if rec.cli.raw {
			polishStatus = domain.PolishSkipped
		}
	}
	if rec.paper != nil && mode == domain.HotkeyPTT && rec.canvas == nil && !strings.HasPrefix(processedText, rec.paper.text) {
		// A whole-text polish must not undo the user's correction.
		processedText = rawText
		polishStatus = domain.PolishSkipped
	}
	if direct && rec.paper == nil {
		if vocab, ok := c.deps.Vocabulary.(interface{ ApplyCorrections(string) string }); ok {
			processedText = vocab.ApplyCorrections(rawText)
		}
	}

	// 2b. Route to persistent editable voice buffer when active.
	if rec.cli != nil {
		rec.cli.Text, rec.cli.Status = processedText, polishStatus
	} else if mode == domain.HotkeyPTT && !isCancelled() {
		c.mu.Lock()
		pinned := c.bufPinnedOnce
		if pinned {
			c.bufPinnedOnce = false
		}
		routeToBuffer := rec.bufferRound || pinned || c.buf.Snapshot().Visible || settings.VoiceBufferMode
		if routeToBuffer && c.procActive && c.procGen == procGen {
			stopFocusWatch()
			c.procActive = false
			c.procTarget = domain.ActiveAppContext{}
			c.canvasProcRec = nil
			c.canvasSkip = nil
			c.procCancel = nil
			c.resetGen++
			c.setCapsuleIdleLocked()
			c.mu.Unlock()
			if c.saveDictationHistory(procCtx, rec, buf, domain.HistoryEntry{RawText: rawText, ProcessedText: processedText, Language: trans.Language, OutputStatus: domain.OutputSkipped}, true) {
				c.bumpLibraryRevision()
			}
			c.completeBufferRound(target, processedText, settings, rec.bufferRound)
			return
		}
		c.mu.Unlock()
	}

	// Retain captured visual attachments from this dictation round.
	var retainedVisual []domain.ImageAttachment
	if rec.visual != nil {
		retainedVisual = rec.visual.Images()
	}
	if len(retainedVisual) > 0 && strings.TrimSpace(processedText) != "" {
		processedText = EnsureVisualMarkersPreserved(rawText, processedText, retainedVisual)
	}
	c.mu.Lock()
	if len(retainedVisual) > 0 {
		c.lastVisual = cloneImageAttachments(retainedVisual)
	} else {
		c.lastVisual = nil
	}
	c.mu.Unlock()
	if len(retainedVisual) > 0 && c.deps.OnVisualCaptureResult != nil {
		c.deps.OnVisualCaptureResult(cloneImageAttachments(retainedVisual))
	}

	// 3. Text injection (1A: never blindly inject into a newly switched window
	// and never silently overwrite the user's clipboard on failure).
	stopFocusWatch()
	outputStatus := domain.OutputSkipped
	outputMessage := domain.Message{Key: "history.outputStatus.skipped"}
	var outputErr error
	injectTarget := target
	visualCount := len(retainedVisual)
	var observedFrontmost domain.ActiveAppContext
	hasObservedFrontmost := false
	if isCancelled() {
		return
	}
	if settings.AutoInject && processedText != "" {
		if !setPhase(domain.CapsuleInjecting, "capsule.injecting") {
			return
		}
		if selfPID := c.bufferSelfPID(); selfPID > 0 && target.ProcessID == selfPID {
			outputErr = domain.ErrNoEditableField
			outputStatus = domain.OutputFailed
			outputMessage = domain.Message{Key: mapOutputErrorKey(outputErr)}
		} else {
			injectionMode := domain.InjectAtCursor
			if settings.UseSelectedText && strings.TrimSpace(target.SelectedText) != "" && sceneID != "" && mode != domain.HotkeyTranslate && revision.MatchString(rawText) {
				injectionMode = domain.InjectReplaceSelection
			}
			req := domain.InjectionRequest{
				Target:           target,
				Text:             processedText,
				Mode:             injectionMode,
				Method:           settings.OutputMethod,
				ProtectClipboard: settings.ProtectClipboard,
			}
			var result domain.InjectionResult
			var err error
			runInject := func(injectCtx context.Context, r domain.InjectionRequest) (domain.InjectionResult, error) {
				if len(retainedVisual) > 0 {
					if mm, ok := c.deps.Native.(domain.MultimodalInjector); ok {
						return mm.InjectMultimodal(injectCtx, r, retainedVisual)
					}
				}
				return c.injectCapsuleText(injectCtx, r)
			}
			result, err = runInject(procCtx, req)
			if errors.Is(err, domain.ErrTargetChanged) {
				rebound, retryRes, retryErr, attempted, obs, hasObs := c.tryRebindSameAppInject(procCtx, req, result, runInject)
				if hasObs {
					observedFrontmost = obs
					hasObservedFrontmost = true
				}
				if attempted {
					injectTarget = rebound
					result = retryRes
					err = retryErr
				}
			}
			outputStatus, outputMessage, outputErr = result.Status, result.Message, err
			if len(retainedVisual) > 0 && errors.Is(outputErr, domain.ErrSecureField) {
				// Restricted password field: strip [img_N] placeholders and skip image paste.
				processedText = StripVisualMarkerTokens(processedText)
				visualCount = 0
			}
		}
	}

	var recoveryReason domain.RecoveryReason
	if outputErr != nil && strings.TrimSpace(processedText) != "" {
		if !errors.Is(outputErr, domain.ErrTargetChanged) && !hasObservedFrontmost {
			if front, ok := c.tryPeekActiveApp(procCtx); ok {
				observedFrontmost = front
				hasObservedFrontmost = true
			}
		}
		recoveryReason = mapRecoveryReason(outputErr, target, observedFrontmost, hasObservedFrontmost)
	}

	// 4. Persist history (explicitly omitting target.SelectedText) and prune
	// BEFORE presenting the independent bottom-left recovery dock.
	if c.deps.Vocabulary != nil && !isCancelled() {
		learnText := processedText
		if mode == domain.HotkeyTranslate || sceneID == string(domain.SceneTranslation) || target.SelectedText != "" {
			learnText = rawText
		}
		if err := c.deps.Vocabulary.Learn(rawText, learnText); err != nil {
			log.Printf("learn vocabulary: %v", err)
		}
	}
	savedHistory := c.saveDictationHistory(procCtx, rec, buf, domain.HistoryEntry{
		RawText:       rawText,
		ProcessedText: processedText,
		Language:      trans.Language,
		LLMProvider:   llmProvider,
		SceneID:       sceneID,
		SceneName:     sceneName,
		BundleID:      injectTarget.BundleID,
		AppName:       injectTarget.AppName,
		OutputStatus:  outputStatus,
		OutputMessage: outputMessage,
		PolishStatus:  polishStatus,
		PolishMessage: polishMessage,
	}, false)

	c.mu.Lock()
	if savedHistory {
		c.snapshot.LibraryRevision++
	}
	if !c.procActive || c.procGen != procGen {
		if savedHistory {
			c.publishLocked()
		}
		c.mu.Unlock()
		return
	}
	c.procActive = false
	c.procTarget = domain.ActiveAppContext{}
	c.canvasProcRec = nil
	c.canvasSkip = nil
	c.procCancel = nil
	if outputErr != nil {
		if strings.TrimSpace(processedText) != "" {
			c.setRecoveryAndIdleCapsuleLocked(recoveryReason, processedText, target, visualCount)
			c.mu.Unlock()
			return
		}
		resetGen := c.setCapsuleErrorLocked(mode, buf.Duration, mapOutputErrorKey(outputErr))
		c.publishLocked()
		c.mu.Unlock()
		c.scheduleIdleReset(resetGen, domain.CapsuleError, c.errorResetDelay)
		return
	}
	c.resetGen++
	resetGen := c.resetGen
	c.capsuleTarget = domain.ActiveAppContext{}
	c.snapshot.Capsule.Phase = domain.CapsuleSuccess
	c.snapshot.Capsule.FocusDrifted = false
	c.snapshot.Capsule.ReturnAppName = ""
	c.snapshot.Capsule.CopiedToClipboard = false
	c.setCapsuleStageLocked(domain.StageNone, "")
	c.lastDictation = recentDictation{}
	if settings.ContextAdaptation && outputStatus == domain.OutputInserted && mode == domain.HotkeyPTT && utf8.RuneCountInString(processedText) <= 1500 {
		c.lastDictation = recentDictation{appName: injectTarget.AppName, bundleID: injectTarget.BundleID, windowTitle: injectTarget.WindowTitle, text: processedText, at: c.now()}
	}
	switch {
	case polishSuccessKey != "" && (outputStatus == domain.OutputInserted || outputStatus == domain.OutputCopied):
		c.snapshot.Capsule.Message = domain.Message{Key: polishSuccessKey}
	default:
		c.snapshot.Capsule.Message = domain.Message{Key: "capsule.success"}
	}
	c.publishLocked()
	c.mu.Unlock()

	c.scheduleIdleReset(resetGen, domain.CapsuleSuccess, c.successResetDelay)
	if len(canvasLearnSnap.Segments) > 0 && mode == domain.HotkeyPTT && sceneID != string(domain.SceneTranslation) && target.SelectedText == "" {
		c.learnCanvasVocabularyAsync(canvasLearnSnap)
	} else if mode == domain.HotkeyPTT && sceneID != "" && sceneID != string(domain.SceneTranslation) && target.SelectedText == "" {
		c.extractVocabulary(rec, rawText, processedText, target.AppName)
	}
}

func (c *Controller) scheduleIdleReset(resetGen uint64, phase domain.CapsulePhase, delay time.Duration) {
	if delay <= 0 {
		return
	}
	c.workersWg.Add(1)
	go func() {
		defer c.workersWg.Done()
		timer := time.NewTimer(delay)
		defer timer.Stop()

		select {
		case <-timer.C:
		case <-c.doneChan():
			return
		}

		c.mu.Lock()
		if c.resetGen == resetGen && c.rec == nil && !c.procActive && !c.remoteCapsuleActive && c.snapshot.Capsule.Phase == phase {
			c.setCapsuleIdleLocked()
		}
		c.mu.Unlock()
	}()
}

func (c *Controller) setCapsuleIdleLocked() {
	c.capsuleTarget = domain.ActiveAppContext{}
	c.snapshot.Capsule = domain.CapsuleState{
		Phase:   domain.CapsuleIdle,
		Message: domain.Message{Key: "capsule.idle"},
	}
	c.publishLocked()
}

func (c *Controller) watchProcFocusDrift(ctx context.Context, procGen uint64, target domain.ActiveAppContext, peeker domain.ActiveAppPeeker) {
	ticker := time.NewTicker(c.focusDriftPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			actual, err := peeker.PeekActiveApp(ctx)
			if err != nil || actual.ProcessID <= 0 {
				continue
			}
			drifted := actual.ProcessID != target.ProcessID
			c.mu.Lock()
			if !c.procActive || c.procGen != procGen {
				c.mu.Unlock()
				return
			}
			if c.snapshot.Capsule.FocusDrifted != drifted {
				c.snapshot.Capsule.FocusDrifted = drifted
				if drifted {
					c.snapshot.Capsule.ReturnAppName = targetAppDisplayName(target)
				}
				c.publishLocked()
			}
			c.mu.Unlock()
		}
	}
}

func isSelfApp(app domain.ActiveAppContext, selfPID int) bool {
	if app.ProcessID > 0 && selfPID > 0 && app.ProcessID == selfPID {
		return true
	}
	b := strings.ToLower(strings.TrimSpace(app.BundleID))
	return b == "dev.ybbapp.mypeless" || b == "dev.ybbapp.mypeless.beta"
}

func isValidExternalApp(app domain.ActiveAppContext, selfPID int) bool {
	if app.ProcessID <= 0 && strings.TrimSpace(app.BundleID) == "" {
		return false
	}
	return !isSelfApp(app, selfPID)
}

func targetAppDisplayName(app domain.ActiveAppContext) string {
	if name := strings.TrimSpace(app.AppName); name != "" {
		return name
	}
	if b := strings.TrimSpace(app.BundleID); b != "" {
		if idx := strings.LastIndex(b, "."); idx >= 0 && idx+1 < len(b) {
			return b[idx+1:]
		}
		return b
	}
	return ""
}

func (c *Controller) doneChan() <-chan struct{} {
	c.lifeMu.Lock()
	lifeCtx := c.lifeCtx
	c.lifeMu.Unlock()
	if lifeCtx == nil {
		return nil
	}
	return lifeCtx.Done()
}

func (c *Controller) setCapsuleErrorLocked(mode domain.HotkeyMode, duration time.Duration, key string) uint64 {
	c.resetGen++
	c.snapshot.Capsule = domain.CapsuleState{
		Phase:    domain.CapsuleError,
		Mode:     mode,
		Duration: duration,
		Message:  domain.Message{Key: key},
	}
	return c.resetGen
}

func (c *Controller) resolvePolish(ctx context.Context, target domain.ActiveAppContext, settings domain.Settings) (domain.Scene, string) {
	var sceneList []domain.Scene
	var styleRules []domain.AppStyleRule
	if c.deps.Store != nil {
		sceneList, _ = c.deps.Store.ListScenes(ctx)
		styleRules, _ = c.deps.Store.ListAppStyleRules(ctx)
	}
	var scene domain.Scene
	var instructions, source string
	if c.deps.Profile != nil {
		scene, instructions, source = c.deps.Profile.ResolvePolish(target, settings.DefaultSceneID, sceneList, styleRules, settings.ContextAdaptation)
	} else {
		scene, instructions = scenes.Resolve(target, settings.DefaultSceneID, sceneList, styleRules, settings.ContextAdaptation)
	}
	if source == "" {
		instructions = joinInstructions(settings.PolishInstructions, instructions)
	}
	return scene, instructions
}

func joinInstructions(globalInst, appInst string) string {
	g := strings.TrimSpace(globalInst)
	a := strings.TrimSpace(appInst)
	switch {
	case g == "":
		return a
	case a == "":
		return g
	default:
		return g + "\n" + a
	}
}

func mapAudioErrorKey(err error) string {
	if errors.Is(err, domain.ErrPermissionRequired) {
		return "capsule.errors.audio_failed"
	}
	return "capsule.errors.audio_failed"
}

func mapSTTErrorKey(err error) string {
	switch {
	case errors.Is(err, domain.ErrNoSpeech):
		return "capsule.errors.stt_no_speech_detected"
	case errors.Is(err, domain.ErrInvalidConfig):
		return "capsule.errors.stt_not_configured"
	case errors.Is(err, context.DeadlineExceeded):
		return "capsule.errors.stt_timeout"
	default:
		return "capsule.errors.stt_failed"
	}
}

func mapLLMErrorKey(err error) string {
	switch {
	case errors.Is(err, llm.ErrQuotaExceeded):
		return "capsule.errors.llm_quota_exceeded"
	case errors.Is(err, codexrpc.ErrCodexIsolationFailed):
		return "capsule.errors.llm_codex_isolation"
	case errors.Is(err, codexrpc.ErrCodexUnavailable):
		return "capsule.errors.llm_codex_unavailable"
	default:
		return "capsule.errors.llm_failed"
	}
}

func mapPolishErrorKey(err error) string {
	if err == nil {
		return "history.polishReason.empty"
	}
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		return "history.polishReason.timeout"
	}
	switch {
	case errors.Is(err, llm.ErrUnauthorized):
		return "history.polishReason.unauthorized"
	case errors.Is(err, llm.ErrQuotaExceeded):
		return "history.polishReason.quota"
	case errors.Is(err, codexrpc.ErrCodexIsolationFailed):
		return "history.polishReason.codexIsolation"
	case errors.Is(err, codexrpc.ErrCodexUnavailable):
		return "history.polishReason.codexUnavailable"
	case errors.Is(err, errNoDictationModel):
		return "history.polishReason.noModel"
	case errors.Is(err, domain.ErrEndpointApprovalRequired):
		return "history.polishReason.endpointUnapproved"
	}
	var opErr *net.OpError
	var dnsErr *net.DNSError
	var urlErr *url.Error
	if errors.Is(err, syscall.ECONNREFUSED) ||
		errors.As(err, &opErr) ||
		errors.As(err, &dnsErr) ||
		errors.As(err, &urlErr) ||
		strings.Contains(strings.ToLower(err.Error()), "connection refused") {
		return "history.polishReason.connection"
	}
	return "history.polishReason.unknown"
}

func (c *Controller) injectCapsuleText(ctx context.Context, req domain.InjectionRequest) (domain.InjectionResult, error) {
	var result domain.InjectionResult
	var err error
	if c.deps.Native == nil {
		err = domain.ErrInvalidConfig
	} else {
		result, err = c.deps.Native.InjectText(ctx, req)
	}
	if err == nil && (result.Status == domain.OutputFailed || result.Status == domain.OutputPartial) {
		err = errors.New("text output failed")
	}
	keepCopiedStatus := errors.Is(err, domain.ErrPasteUnconfirmed) || errors.Is(err, domain.ErrSecureInput)
	if err != nil {
		if result.Status != domain.OutputPartial && !(keepCopiedStatus && result.Status == domain.OutputCopied) {
			result.Status = domain.OutputFailed
		}
		if result.Message.Key == "" {
			result.Message = domain.Message{Key: mapOutputErrorKey(err)}
		}
	}
	return result, err
}

func mapOutputErrorKey(err error) string {
	switch {
	case errors.Is(err, domain.ErrPermissionRequired):
		return "capsule.errors.accessibility_required"
	case errors.Is(err, domain.ErrTargetChanged):
		return "errors.target_changed"
	case errors.Is(err, domain.ErrNoEditableField):
		return "capsule.errors.no_editable_field"
	case errors.Is(err, domain.ErrSecureField):
		return "capsule.errors.secure_field"
	case errors.Is(err, domain.ErrSecureInput):
		return "capsule.errors.secure_input"
	case errors.Is(err, domain.ErrPasteUnconfirmed):
		return "capsule.errors.paste_unconfirmed"
	default:
		return "capsule.errors.output_failed"
	}
}

func mapRecoveryReason(err error, target, frontmost domain.ActiveAppContext, hasFrontmost bool) domain.RecoveryReason {
	switch {
	case errors.Is(err, domain.ErrTargetChanged):
		return domain.RecoveryReasonFocusChanged
	case errors.Is(err, domain.ErrNoEditableField):
		return domain.RecoveryReasonNoEditable
	case errors.Is(err, domain.ErrSecureField):
		return domain.RecoveryReasonSecureField
	case errors.Is(err, domain.ErrSecureInput):
		return domain.RecoveryReasonSecureInput
	case errors.Is(err, domain.ErrPasteUnconfirmed):
		return domain.RecoveryReasonUnconfirmed
	default:
		if hasFrontmost && (target.ProcessID > 0 || strings.TrimSpace(target.BundleID) != "") && !sameAppContext(frontmost, target) {
			return domain.RecoveryReasonFocusChanged
		}
		return domain.RecoveryReasonInjectFailed
	}
}

// Save the recorder's complete track, independent of any preview windows.
// Failed and buffered rounds only need a separate row when audio exists.
func (c *Controller) saveDictationHistory(ctx context.Context, rec *recordingSession, buf domain.AudioBuffer, entry domain.HistoryEntry, audioOnly bool) bool {
	if c.deps.Store == nil {
		return false
	}
	settings := rec.settings
	entry.CreatedAt = c.now()
	entry.Duration = buf.Duration
	entry.Mode = rec.mode
	entry.Provider = settings.STT.Provider
	if entry.BundleID == "" {
		entry.BundleID = rec.target.BundleID
	}
	if entry.AppName == "" {
		entry.AppName = rec.target.AppName
	}
	ctx = context.WithoutCancel(ctx)
	if c.deps.SaveHistoryAudio != nil && settings.History.SaveAudio() && len(buf.Samples) > 0 {
		path, err := c.deps.SaveHistoryAudio(ctx, buf)
		if err != nil {
			log.Printf("dictation history audio save failed: %v", err)
		} else {
			entry.AudioPath = path
		}
	}
	if audioOnly && entry.AudioPath == "" {
		return false
	}
	historyCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if saved, err := c.deps.Store.CreateHistory(historyCtx, entry); err == nil {
		c.finishUsage(rec, saved.ID)
		c.wakeSync()

		if pruner, ok := c.deps.Store.(historyPruner); ok && settings.History.Enabled {
			_, _ = pruner.PruneHistory(historyCtx, settings.History)
		}
	} else {
		if entry.AudioPath != "" {
			_ = os.Remove(entry.AudioPath)
		}
		log.Printf("dictation history save failed: %v", err)
		return false
	}

	return true
}

// RetranscribeHistory runs the current recognizer on the entire local archive.
func (c *Controller) RetranscribeHistory(ctx context.Context, id int64) (domain.Transcription, error) {
	entry, err := c.GetHistory(ctx, id)
	if err != nil {
		return domain.Transcription{}, err
	}
	if entry.AudioPath == "" || c.deps.LoadHistoryAudio == nil || c.deps.STT == nil {
		return domain.Transcription{}, domain.ErrInvalidConfig
	}
	settings := c.Snapshot().Settings
	engine, err := c.deps.STT.Engine(settings.STT.Provider)
	if err != nil {
		return domain.Transcription{}, err
	}
	buf, err := c.deps.LoadHistoryAudio(ctx, entry.AudioPath)
	if err != nil {
		return domain.Transcription{}, err
	}
	opts := domain.TranscribeOptions{Config: settings.STT}
	if c.deps.Vocabulary != nil {
		opts.ContextualStrings = c.deps.Vocabulary.Hints(domain.ActiveAppContext{BundleID: entry.BundleID, AppName: entry.AppName})
	}
	return engine.Transcribe(ctx, buf, effectiveStreamOptions(settings, opts))
}
