package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"log"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/stt"
)

// KeyboardHints keeps interim speech recognition aligned with the final pass.
func (c *Controller) KeyboardHints() []string {
	if c.deps.Vocabulary == nil {
		return nil
	}
	return c.deps.Vocabulary.Hints(domain.ActiveAppContext{AppName: "Mypeless Keyboard"})
}

// StartSharedStream keeps dialing and audio writes off the WebRTC receive path.
func (c *Controller) StartSharedStream(samples <-chan domain.AudioChunk) *domain.SharedStream {
	c.mu.Lock()
	if c.stopped || c.deps.STT == nil {
		c.mu.Unlock()
		return nil
	}
	settings := cloneSettings(c.snapshot.Settings)
	c.mu.Unlock()
	cfg, err := settings.ResolveSTT(settings.STT)
	if err != nil {
		return nil
	}
	engine, err := c.deps.STT.Engine(cfg.Provider)
	if err != nil || engine == nil {
		return nil
	}
	streaming, pauseChunks := dictationSTTPaths(settings, engine)
	if streaming == nil && !pauseChunks {
		return nil
	}
	opts := effectiveStreamOptions(settings, domain.TranscribeOptions{Config: cfg, ContextualStrings: c.KeyboardHints()})
	c.lifeMu.Lock()
	parent := c.lifeCtx
	if c.stopping || parent.Err() != nil {
		c.lifeMu.Unlock()
		return nil
	}
	c.workersWg.Add(1)
	c.lifeMu.Unlock()
	ctx, stop := context.WithCancel(parent)
	c.warmDictationHarness(settings, domain.HotkeyPTT)
	if pauseChunks {
		var (
			mu     sync.Mutex
			latest string
			pause  *pauseChunker
			ready  = make(chan struct{})
		)
		var onPartial func(domain.PartialTranscript)
		if settings.LiveStreamingEnabled() {
			onPartial = func(p domain.PartialTranscript) {
				if strings.TrimSpace(p.Text) == "" {
					return
				}
				mu.Lock()
				latest = p.Text
				mu.Unlock()
			}
		}
		go func() {
			defer c.workersWg.Done()
			if c.checkEndpoints(ctx, domain.Settings{STT: cfg}) != nil || ctx.Err() != nil {
				stop()
				close(ready)
				return
			}
			p := newPauseChunker(ctx, engine, opts, samples, nil, onPartial)
			mu.Lock()
			pause = p
			mu.Unlock()
			close(ready)
			<-p.done
		}()
		return &domain.SharedStream{
			Engine: engine, Options: opts, Cancel: stop,
			Preview: func() (string, bool) {
				mu.Lock()
				defer mu.Unlock()
				return latest, ctx.Err() == nil
			},
			Finish: func(finishCtx context.Context, audio domain.AudioBuffer) (domain.Transcription, bool, bool) {
				defer stop()
				select {
				case <-ready:
				case <-finishCtx.Done():
					return domain.Transcription{}, false, false
				case <-ctx.Done():
					return domain.Transcription{}, false, false
				}
				mu.Lock()
				p := pause
				mu.Unlock()
				if p == nil {
					return domain.Transcription{}, false, false
				}
				trans, err := p.finish(finishCtx, audio, nil)
				if err == nil {
					return trans, true, false
				}
				if errors.Is(err, domain.ErrNoSpeech) {
					return domain.Transcription{}, true, false
				}
				return domain.Transcription{}, false, false
			},
		}
	}
	stream := &dictationStream{digest: sha256.New(), stop: stop, done: make(chan struct{})}
	var latest string
	go func() {
		defer c.workersWg.Done()
		defer close(stream.done)
		if c.checkEndpoints(ctx, domain.Settings{STT: cfg}) != nil {
			stop()
			return
		}
		session, err := streaming.StartStream(ctx, opts, func(p domain.PartialTranscript) {
			if strings.TrimSpace(p.Text) == "" {
				return
			}
			stream.mu.Lock()
			latest = p.Text
			stream.longest = max(stream.longest, utf8.RuneCountInString(latest))
			stream.mu.Unlock()
		})
		stream.mu.Lock()
		stream.session = session
		stream.mu.Unlock()
		if err != nil || session == nil {
			stream.cancel()
			return
		}
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
			case chunk, ok := <-samples:
				if !ok {
					return
				}
				if session.PushAudio(chunk) != nil {
					stream.cancel()
					return
				}
				stream.format = chunk.Format
				stream.pushed += len(chunk.Samples)
				hashPCM(stream.digest, chunk.Samples)
			}
		}
		stream.cancel()
	}()
	return &domain.SharedStream{
		Engine: engine, Options: opts, Cancel: stream.cancel,
		Preview: func() (string, bool) {
			stream.mu.Lock()
			defer stream.mu.Unlock()
			return latest, ctx.Err() == nil
		},
		Finish: func(ctx context.Context, audio domain.AudioBuffer) (domain.Transcription, bool, bool) {
			return stream.finishWithMode(ctx, audio, true)
		},
	}
}

// RemotePreviewTranscribe runs lightweight, side-effect-free live preview
// transcription for phone keyboard shared-mic and background-mic sessions.
// It uses the controller's live STT registry (carrying OmniManager /
// OmniInstaller) and resolves provider plugins via Settings.ResolveSTT without
// persisting history, modifying the desktop capsule, or running LLM polish.
func (c *Controller) RemotePreviewTranscribe(ctx context.Context, audio domain.AudioBuffer) (string, error) {
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return "", context.Canceled
	}
	c.workersWg.Add(1)
	defer c.workersWg.Done()
	settings := cloneSettings(c.snapshot.Settings)
	c.mu.Unlock()

	if c.deps.STT == nil {
		return "", domain.ErrInvalidConfig
	}
	cfg, err := settings.ResolveSTT(settings.STT)
	if err != nil {
		return "", err
	}
	if err := c.checkEndpoints(ctx, domain.Settings{STT: cfg}); err != nil {
		return "", err
	}
	engine, err := c.deps.STT.Engine(cfg.Provider)
	if err != nil {
		return "", err
	}
	opts := domain.TranscribeOptions{
		Config:            cfg,
		ContextualStrings: c.KeyboardHints(),
	}
	result, err := engine.Transcribe(ctx, audio, opts)
	if err != nil {
		return "", err
	}
	return result.Text, nil
}

func (c *Controller) ComputeInfo() (domain.STTProvider, bool, bool) {
	settings := c.Snapshot().Settings
	return settings.STT.Provider, c.autoPolishEnabled(settings), c.deps.LLM != nil && c.llmConfigured(settings.LLM)
}

func (c *Controller) ComputeTelemetry() domain.ComputeTelemetry {
	c.mu.Lock()
	settings := cloneSettings(c.snapshot.Settings)
	capsule := c.snapshot.Capsule
	c.mu.Unlock()

	cfg, err := settings.ResolveSTT(settings.STT)
	if err != nil {
		cfg = settings.STT
	}
	configured := c.deps.LLM != nil && c.llmConfigured(settings.LLM)
	cand := c.activeLLMCandidate(settings.LLM)
	model := effectiveLLMModel(cand)
	status := c.computeAgentStatus(capsule.Canvas)
	if cand.IsCodex() && (model == "" || strings.EqualFold(model, "codex")) && status.Model != "" {
		model = status.Model
	}
	name, provider := domain.SplitModelAndProvider(cand.Provider, model, "")
	sttModel, label := computeSTTLabel(cfg)
	return domain.ComputeTelemetry{
		STTProvider:          cfg.Provider,
		STTModel:             sttModel,
		STTLabel:             label,
		AIEnabled:            settings.AutoPolish && configured,
		AIConfigured:         configured,
		AIProvider:           provider,
		AIModel:              name,
		AIModelFull:          domain.FormatModelWithProvider(cand.Provider, model, "", true),
		AISessionTurns:       status.TurnCount,
		AISessionInputTokens: status.ContextTokens,
		AISessionCachePct:    status.CacheHitPct,
		CapsulePhase:         string(capsule.Phase),
		CapsuleStage:         string(capsule.Stage),
		CapsuleStageDetail:   capsule.StageDetail,
	}
}

func (c *Controller) computeAgentStatus(canvas *domain.SubtitleCanvas) domain.AgentCanvasStatus {
	unknown := domain.AgentCanvasStatus{CacheHitPct: -1}
	if canvas != nil {
		if canvas.AgentStatus == (domain.AgentCanvasStatus{}) {
			return unknown
		}
		return canvas.AgentStatus
	}
	// The warm session can outlive the capsule. Skip it during a runtime reset.
	c.canvasMu.Lock()
	rt := c.canvasRT
	c.canvasMu.Unlock()
	if rt == nil || !rt.mu.TryLock() {
		return unknown
	}
	orch, reset := rt.orch, rt.forceReset
	rt.mu.Unlock()
	if orch == nil || reset {
		return unknown
	}
	return orch.AgentStatus()
}

func computeSTTLabel(cfg domain.STTConfig) (string, string) {
	if cfg.Provider == domain.STTAppleSpeech {
		return "", "Apple 语音"
	}
	model := sttModelName(cfg)
	provider := sttStageDetail(cfg, nil)
	if cfg.Provider == domain.STTSGLangOmni || provider == "" {
		provider = domain.FormatProviderDisplayName(string(cfg.Provider))
	}
	name := domain.FormatModelDisplayName(model, "")
	if size, ok := strings.CutPrefix(model, "Qwen3-ASR-"); ok {
		size, _, _ = strings.Cut(size, "-")
		name = "Qwen3-ASR " + size
	} else if model == "whisper-1" {
		name = "Whisper"
	}
	if provider == "" {
		return model, name
	}
	if name == "" || name == provider {
		return model, provider
	}
	return model, provider + " · " + name
}

func (c *Controller) autoPolishEnabled(settings domain.Settings) bool {
	return settings.AutoPolish && c.deps.LLM != nil && c.llmConfigured(settings.LLM)
}

func (c *Controller) isLocalBusyLocked() bool {
	if c.trialPage || c.recStarting != nil || c.rec != nil || c.procActive || c.polish != nil || c.resultActionActive {
		return true
	}
	if c.trial != nil {
		select {
		case <-c.trial.done:
		default:
			return true
		}
	}
	return false
}

func (c *Controller) isLocalBusy() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.isLocalBusyLocked()
}

func (c *Controller) clearRemoteCapsuleLocked() {
	if c.remoteCapsuleTimer != nil {
		c.remoteCapsuleTimer.Stop()
		c.remoteCapsuleTimer = nil
	}
	c.remoteCapsuleActive = false
	c.remoteCapsuleProc = false
	c.remoteCapsuleSession = ""
	c.remoteCapsuleDevice = ""
	c.remoteCapsuleGen++
}

func (c *Controller) ownsRemoteCapsuleLocked(gen uint64) bool {
	return !c.stopped && c.remoteCapsuleActive && c.remoteCapsuleProc && c.remoteCapsuleGen == gen && !c.isLocalBusyLocked()
}

func remoteAudioSource(deviceName string, watchDefault bool) string {
	lower := strings.ToLower(strings.TrimSpace(deviceName))
	if strings.Contains(lower, "watch") || (lower == "" && watchDefault) {
		return "watch"
	}
	return "lan"
}

// BeginRemoteDictationCapsule illuminates the desktop capsule in a passive
// listening state when a remote companion (e.g. Apple Watch) begins recording.
// If the desktop already owns an active local recording/processing turn, this
// is a safe no-op.
func (c *Controller) BeginRemoteDictationCapsule(deviceName, sessionID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped || c.isLocalBusyLocked() || c.remoteCapsuleProc {
		return
	}
	if c.remoteCapsuleTimer != nil {
		c.remoteCapsuleTimer.Stop()
		c.remoteCapsuleTimer = nil
	}
	label := strings.TrimSpace(deviceName)
	if label == "" {
		label = "Apple Watch"
	}
	sid := strings.TrimSpace(sessionID)
	c.resetGen++
	c.remoteCapsuleGen++
	gen := c.remoteCapsuleGen
	c.remoteCapsuleActive = true
	c.remoteCapsuleProc = false
	c.remoteCapsuleSession = sid
	c.remoteCapsuleDevice = label

	meta := c.remoteCapsuleMetadata(c.snapshot.Settings, remoteAudioSource(label, true))
	applyCapsuleMicDevice(&meta, label)
	meta.Phase = domain.CapsuleListening
	meta.Mode = domain.HotkeyPTT
	meta.Message = domain.Message{Key: "capsule.watchListening", Args: []any{label}}
	c.capsuleTarget = domain.ActiveAppContext{}
	c.snapshot.Capsule = meta

	ttl := c.remoteCapsuleTTL
	if ttl <= 0 {
		ttl = defaultRemoteCapsuleTTL
	}
	c.remoteCapsuleTimer = time.AfterFunc(ttl, func() {
		c.expireRemoteCapsule(gen)
	})
	c.publishLocked()
}

func (c *Controller) expireRemoteCapsule(gen uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped || !c.remoteCapsuleActive || c.remoteCapsuleProc || c.remoteCapsuleGen != gen || c.snapshot.Capsule.Phase != domain.CapsuleListening {
		return
	}
	c.clearRemoteCapsuleLocked()
	c.resetGen++
	c.setCapsuleIdleLocked()
}

// CancelRemoteDictationCapsule silently resets the desktop capsule to idle if
// and only if it is currently showing the remote listening state for sessionID.
func (c *Controller) CancelRemoteDictationCapsule(sessionID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped || !c.remoteCapsuleActive || c.remoteCapsuleProc || c.snapshot.Capsule.Phase != domain.CapsuleListening {
		return
	}
	if c.remoteCapsuleSession != strings.TrimSpace(sessionID) {
		return
	}
	c.clearRemoteCapsuleLocked()
	c.resetGen++
	c.setCapsuleIdleLocked()
}

func (c *Controller) beginRemoteComputeCapsule(req domain.ComputeRequest, settings domain.Settings, engine domain.STTEngine) (bool, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped || c.isLocalBusyLocked() || c.remoteCapsuleProc {
		return false, 0
	}
	device := strings.TrimSpace(req.DeviceName)
	if device == "" && c.remoteCapsuleActive && c.remoteCapsuleDevice != "" {
		device = c.remoteCapsuleDevice
	}
	if c.remoteCapsuleTimer != nil {
		c.remoteCapsuleTimer.Stop()
		c.remoteCapsuleTimer = nil
	}
	c.resetGen++
	c.remoteCapsuleGen++
	gen := c.remoteCapsuleGen
	c.remoteCapsuleActive = true
	c.remoteCapsuleProc = true
	c.remoteCapsuleSession = strings.TrimSpace(req.SessionID)
	c.remoteCapsuleDevice = device

	meta := c.remoteCapsuleMetadata(settings, remoteAudioSource(device, false))
	applyCapsuleMicDevice(&meta, device)
	if engine != nil && meta.STTModel == "" {
		meta.STTModel = engine.Name()
	}
	meta.Phase = domain.CapsuleTranscribing
	meta.Mode = domain.HotkeyPTT
	meta.Message = domain.Message{Key: "capsule.transcribing"}
	if req.Audio != nil {
		meta.Duration = req.Audio.Duration
	}
	c.capsuleTarget = domain.ActiveAppContext{}
	c.snapshot.Capsule = meta
	c.setCapsuleStageLocked(domain.StageSTTFinalizing, sttStageDetail(settings.STT, engine))
	c.publishLocked()
	return true, gen
}

func (c *Controller) currentActiveApp(ctx context.Context) (domain.ActiveAppContext, bool) {
	if c.deps.Native == nil {
		return domain.ActiveAppContext{}, false
	}
	if app, ok := c.tryPeekActiveApp(ctx); ok {
		return app, true
	}
	if c.isLocalBusy() {
		return domain.ActiveAppContext{}, false
	}
	app, err := c.deps.Native.ActiveApp(ctx)
	if err != nil {
		return domain.ActiveAppContext{}, false
	}
	return app, true
}

func logRemoteNoSpeech(stage string, req domain.ComputeRequest, buf *domain.AudioBuffer, hasImages bool) {
	samples := 0
	audioSec := 0.0
	if buf != nil {
		samples = len(buf.Samples)
		if buf.Format.SampleRate > 0 {
			ch := max(1, buf.Format.Channels)
			audioSec = float64(samples) / float64(buf.Format.SampleRate*ch)
		} else if buf.Duration > 0 {
			audioSec = buf.Duration.Seconds()
		}
	}
	log.Printf("remote compute no_speech: stage=%s sessionId=%s samples=%d audio_sec=%.3f has_images=%t explicit_polish=%t",
		stage, strings.TrimSpace(req.SessionID), samples, audioSec, hasImages, req.ExplicitPolish)
}

func (c *Controller) RemoteCompute(ctx context.Context, req domain.ComputeRequest) (domain.ComputeResult, error) {
	result, _, err := c.runRemoteCompute(ctx, req, nil, false)
	return result, err
}

// RemoteComputeWithInject runs STT, optional AI polish, desktop text injection
// with clipboard + recovery-bar fallback, and single-write history persistence,
// while driving the desktop floating capsule through the full lifecycle when
// no local dictation owns the capsule.
func (c *Controller) RemoteComputeWithInject(
	ctx context.Context,
	req domain.ComputeRequest,
	inject func(context.Context, string) (domain.InjectionResult, error),
) (domain.ComputeResult, domain.RemoteInjectOutcome, error) {
	return c.runRemoteCompute(ctx, req, inject, true)
}

func (c *Controller) runRemoteCompute(
	ctx context.Context,
	req domain.ComputeRequest,
	inject func(context.Context, string) (domain.InjectionResult, error),
	withInject bool,
) (domain.ComputeResult, domain.RemoteInjectOutcome, error) {
	var result domain.ComputeResult
	var outcome domain.RemoteInjectOutcome
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return result, outcome, context.Canceled
	}
	c.workersWg.Add(1)
	defer c.workersWg.Done()
	settings := cloneSettings(c.snapshot.Settings)
	c.mu.Unlock()

	var frontmost domain.ActiveAppContext
	hasFrontmost := false
	var target domain.ActiveAppContext
	entry := domain.HistoryEntry{
		Mode:          domain.HotkeyPTT,
		OutputStatus:  domain.OutputSkipped,
		OutputMessage: domain.Message{Key: "history.outputStatus.skipped"},
		PolishStatus:  domain.PolishNone,
	}
	if withInject {
		if app, ok := c.currentActiveApp(ctx); ok {
			frontmost = app
			hasFrontmost = true
		}
		if hasFrontmost && isValidExternalApp(frontmost, c.bufferSelfPID()) {
			target = frontmost
			if strings.TrimSpace(target.AppName) == "" {
				target.AppName = strings.TrimSpace(req.AppName)
			}
		} else {
			target = domain.ActiveAppContext{AppName: strings.TrimSpace(req.AppName)}
			if target.AppName == "" {
				target.AppName = strings.TrimSpace(req.DeviceName)
			}
			if target.AppName == "" {
				target.AppName = "remote-inject"
			}
		}
		entry.AppName = target.AppName
		entry.BundleID = target.BundleID
		if entry.BundleID == "" {
			entry.BundleID = "remote-inject"
		}
	} else {
		target = domain.ActiveAppContext{AppName: strings.TrimSpace(req.AppName)}
		if target.AppName == "" {
			target.AppName = "mobile-ime"
		}
		entry.AppName = target.AppName
		entry.BundleID = "mobile-ime"
	}

	switch req.Scene {
	case "chat":
		settings.DefaultSceneID = string(domain.SceneSocialReply)
	case "code":
		settings.DefaultSceneID = string(domain.SceneCodeComment)
	}
	if c.deps.Profile != nil {
		if _, err := c.deps.Profile.Reload(); err != nil {
			log.Printf("reload profile: %v", err)
		}
	}

	var sttEngine domain.STTEngine
	var sttEngineErr error
	if req.SharedStream != nil {
		settings.STT = req.SharedStream.Options.Config
		sttEngine = req.SharedStream.Engine
	} else if req.Audio != nil && c.deps.STT != nil {
		sttEngine, sttEngineErr = c.deps.STT.Engine(settings.STT.Provider)
	}

	var ownsCapsule bool
	var capsuleGen uint64
	finalizedCapsule := false
	if withInject {
		ownsCapsule, capsuleGen = c.beginRemoteComputeCapsule(req, settings, sttEngine)
		defer func() {
			if !ownsCapsule || finalizedCapsule {
				return
			}
			c.mu.Lock()
			if c.ownsRemoteCapsuleLocked(capsuleGen) {
				c.clearRemoteCapsuleLocked()
				c.resetGen++
				c.setCapsuleIdleLocked()
			}
			c.mu.Unlock()
		}()
	}

	audioDuration := time.Duration(0)
	if req.Audio != nil {
		audioDuration = req.Audio.Duration
	}
	failRemoteCapsule := func(key string) {
		if !withInject || !ownsCapsule {
			return
		}
		c.mu.Lock()
		if !c.ownsRemoteCapsuleLocked(capsuleGen) {
			c.mu.Unlock()
			return
		}
		finalizedCapsule = true
		c.clearRemoteCapsuleLocked()
		resetGen := c.setCapsuleErrorLocked(domain.HotkeyPTT, audioDuration, key)
		c.publishLocked()
		c.mu.Unlock()
		c.scheduleIdleReset(resetGen, domain.CapsuleError, c.errorResetDelay)
	}

	var usedIncremental bool
	var opts domain.TranscribeOptions
	result.RawText = req.Text
	if req.Audio != nil {
		if c.deps.STT == nil {
			failRemoteCapsule(mapSTTErrorKey(domain.ErrInvalidConfig))
			return result, outcome, domain.ErrInvalidConfig
		}
		if err := c.checkEndpoints(ctx, domain.Settings{STT: settings.STT}); err != nil {
			failRemoteCapsule(mapSTTErrorKey(err))
			return result, outcome, err
		}
		if sttEngineErr != nil {
			failRemoteCapsule(mapSTTErrorKey(sttEngineErr))
			return result, outcome, sttEngineErr
		}
		opts = domain.TranscribeOptions{Config: settings.STT}
		var trans domain.Transcription
		var streamed bool
		var err error
		if req.SharedStream != nil {
			opts = req.SharedStream.Options
			speechCtx, cancel := context.WithTimeout(ctx, stt.TranscriptionTimeout)
			trans, streamed, usedIncremental = req.SharedStream.Finish(speechCtx, *req.Audio)
			cancel()
		} else if c.deps.Vocabulary != nil {
			opts.ContextualStrings = c.deps.Vocabulary.Hints(target)
		}
		var sawRemoteMetric atomic.Bool
		if !streamed {
			if ctx.Err() != nil {
				return result, outcome, ctx.Err()
			}
			speechCtx, cancel := context.WithTimeout(ctx, stt.TranscriptionTimeout)
			speechCtx = c.withSTTMetricsObserver(speechCtx, settings.STT, sttEngine, nil, func() {
				sawRemoteMetric.Store(true)
			})
			sttStarted := c.now()
			trans, err = sttEngine.Transcribe(speechCtx, *req.Audio, opts)
			sttElapsed := c.now().Sub(sttStarted)
			cancel()
			if err == nil && !sawRemoteMetric.Load() {
				c.mu.Lock()
				c.applySTTDurationFallbackLocked(settings.STT, sttEngine, sttElapsed, req.Audio.Duration)
				c.publishLocked()
				c.mu.Unlock()
			}
		}
		if err != nil {
			if errors.Is(err, domain.ErrNoSpeech) {
				logRemoteNoSpeech("runRemoteCompute.stt_no_speech", req, req.Audio, false)
			}
			failRemoteCapsule(mapSTTErrorKey(err))
			return result, outcome, err
		}
		entry.Language, entry.Duration, entry.Provider = trans.Language, req.Audio.Duration, settings.STT.Provider
		result.RawText, result.STTModel = strings.TrimSpace(trans.Text), sttModelName(settings.STT)
		if result.STTModel == "" {
			result.STTModel = sttEngine.Name()
		}
	}
	if strings.TrimSpace(result.RawText) == "" {
		logRemoteNoSpeech("runRemoteCompute.raw_empty", req, req.Audio, false)
		failRemoteCapsule(mapSTTErrorKey(domain.ErrNoSpeech))
		return result, outcome, domain.ErrNoSpeech
	}
	if req.Audio != nil && req.OnTranscribed != nil {
		req.OnTranscribed(result.RawText)
	}
	result.FinalText = result.RawText

	if withInject && ownsCapsule {
		c.mu.Lock()
		if c.ownsRemoteCapsuleLocked(capsuleGen) {
			if lang := strings.TrimSpace(entry.Language); lang != "" {
				c.snapshot.Capsule.Language = lang
			}
			c.snapshot.Capsule.PartialText = result.RawText
			c.publishLocked()
		}
		c.mu.Unlock()
	}

	resolved := c.resolvePolishStructured(ctx, target, settings)
	scene, instructions := resolved.scene, resolved.instructions
	result.Scene = scene.ID
	rec := &recordingSession{settings: settings, target: target, mode: entry.Mode}
	defer c.finishUsage(rec, 0)
	automatic := c.autoPolishEnabled(settings) && (usedIncremental || !shouldFastPathPolish(result.RawText, entry.Mode, scene, instructions, settings, target))
	if req.SkipPolish {
		entry.PolishStatus = domain.PolishSkipped
	} else if c.autoPolishEnabled(settings) && !automatic {
		entry.PolishStatus = domain.PolishFastPath
	}
	if req.ExplicitPolish && (c.deps.LLM == nil || !c.llmConfigured(settings.LLM)) {
		failRemoteCapsule(mapLLMErrorKey(domain.ErrInvalidConfig))
		return result, outcome, domain.ErrInvalidConfig
	}
	if !req.SkipPolish && (req.ExplicitPolish || automatic) {
		if err := c.checkEndpoints(ctx, domain.Settings{LLM: settings.LLM}); err != nil {
			if !withInject || req.ExplicitPolish {
				failRemoteCapsule(mapLLMErrorKey(err))
				return result, outcome, err
			}
			entry.PolishStatus = domain.PolishFailed
			entry.PolishMessage = domain.Message{Key: mapPolishErrorKey(err)}
		} else {
			config := c.resolveLLM(ctx, settings.LLM)
			if c.hasRunnableLLM(config) {
				activeCand := c.activeLLMCandidate(config)
				displayModel := c.activeDisplayModel(config)
				if !activeCand.IsCodex() && strings.TrimSpace(activeCand.Model) == "" {
					activeCand.Model = effectiveLLMModel(activeCand)
				}
				if withInject && ownsCapsule {
					stageDetail := llmStageDetail(activeCand, "")
					c.mu.Lock()
					if c.ownsRemoteCapsuleLocked(capsuleGen) {
						c.snapshot.Capsule.Phase = domain.CapsulePolishing
						c.snapshot.Capsule.Message = domain.Message{Key: "capsule.polishing"}
						c.snapshot.Capsule.CanSkipPolish = false
						c.snapshot.Capsule.AIModel = displayModel
						c.snapshot.Capsule.PolishedText = ""
						c.setCapsuleStageLocked(domain.StageAIWaiting, stageDetail)
						c.publishLocked()
					}
					c.mu.Unlock()
				}
				polish := resolved.polishRequest(result.RawText, entry.Language, target)
				if req.ExplicitPolish && req.PolishStyle != "" {
					polish.PolishStyle = req.PolishStyle
				}
				if settings.ContextAdaptation && scene.Kind == domain.SceneSocialReply {
					polish.PersonalStyleExamples = c.styleExamples(ctx, target)
				}

				var streamBuf strings.Builder
				onDelta := req.OnDelta
				if withInject && ownsCapsule {
					userDelta := req.OnDelta
					onDelta = func(chunk string) {
						if userDelta != nil {
							userDelta(chunk)
						}
						if chunk == "" {
							return
						}
						c.mu.Lock()
						if c.ownsRemoteCapsuleLocked(capsuleGen) {
							streamBuf.WriteString(chunk)
							streamed := streamBuf.String()
							if c.snapshot.Capsule.Stage == domain.StageAIWaiting {
								c.setCapsuleStageLocked(domain.StageAIStreaming, c.snapshot.Capsule.StageDetail)
							}
							c.snapshot.Capsule.PolishedText = streamed
							c.snapshot.Capsule.PartialText = streamed
							c.publishLocked()
						}
						c.mu.Unlock()
					}
				}
				result.AIModel = domain.FormatModelWithProvider(activeCand.Provider, displayModel, "", true)
				runPolish := func(polish domain.PolishRequest) (string, error) {
					if req.OnPolishing != nil {
						req.OnPolishing(result.AIModel)
					}
					if err := ctx.Err(); err != nil {
						return "", err
					}
					usageCtx := c.observeUsage(ctx, rec, domain.UsageFeaturePolish)
					if streaming, ok := c.deps.LLM.(domain.StreamingLLMClient); ok && onDelta != nil {
						if !usedIncremental {
							return streaming.PolishStream(usageCtx, config, polish, onDelta)
						}
						filter := replayTokenFilter{forward: onDelta}
						text, err := streaming.PolishStream(usageCtx, config, polish, filter.Push)
						filter.Finish(text)
						return text, err
					}
					return c.deps.LLM.Polish(usageCtx, config, polish)
				}
				polish.CanRequestFullASR = usedIncremental
				text, err := runPolish(polish)
				if usedIncremental && err == nil && ctx.Err() == nil && isFullASRReplayToken(text) {
					replayCtx, cancel := context.WithTimeout(ctx, stt.TranscriptionTimeout)
					replay, replayErr := sttEngine.Transcribe(replayCtx, *req.Audio, opts)
					cancel()
					if ctx.Err() != nil {
						return result, outcome, ctx.Err()
					}
					if raw := strings.TrimSpace(replay.Text); replayErr == nil && raw != "" {
						result.RawText, result.FinalText = raw, raw
						if replay.Language != "" {
							entry.Language = replay.Language
						}
					}
					if req.OnTranscribed != nil {
						req.OnTranscribed(result.RawText)
					}
					retry := resolved.polishRequest(result.RawText, entry.Language, target)
					retry.PersonalStyleExamples = polish.PersonalStyleExamples
					text, err = runPolish(retry)
					if isFullASRReplayToken(text) {
						text = ""
					}
				}
				if err := ctx.Err(); err != nil {
					return result, outcome, err
				}
				if err != nil {
					if !withInject || req.ExplicitPolish {
						failRemoteCapsule(mapLLMErrorKey(err))
						return result, outcome, err
					}
					log.Printf("remote inject polish failed (baseUrl=%s, model=%s): %v", settings.LLM.BaseURL, settings.LLM.Model, err)
					entry.PolishStatus = domain.PolishFailed
					entry.PolishMessage = domain.Message{Key: mapPolishErrorKey(err)}
				} else if strings.TrimSpace(text) != "" {
					cleaned := text
					if withInject {
						if stripped := strings.TrimSpace(domain.StripPolishMarkers(result.RawText, text)); stripped != "" {
							cleaned = stripped
						}
					}
					result.PolishedText, result.FinalText = cleaned, cleaned
					result.Polished = true
					entry.LLMProvider = config.Provider
					entry.PolishStatus = domain.PolishDone
				}
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return result, outcome, err
	}
	if req.ExplicitPolish && result.PolishedText == "" {
		failRemoteCapsule(mapLLMErrorKey(errNoDictationModel))
		return result, outcome, errNoDictationModel
	}
	if result.PolishedText == "" {
		if vocab, ok := c.deps.Vocabulary.(interface{ ApplyCorrections(string) string }); ok {
			result.FinalText = vocab.ApplyCorrections(result.RawText)
		}
	}

	if withInject {
		if strings.TrimSpace(result.FinalText) == "" {
			logRemoteNoSpeech("runRemoteCompute.final_empty", req, req.Audio, false)
			failRemoteCapsule(mapSTTErrorKey(domain.ErrNoSpeech))
			return result, outcome, domain.ErrNoSpeech
		}
		if ownsCapsule {
			c.mu.Lock()
			if c.ownsRemoteCapsuleLocked(capsuleGen) {
				c.snapshot.Capsule.Phase = domain.CapsuleInjecting
				c.snapshot.Capsule.Message = domain.Message{Key: "capsule.injecting"}
				c.snapshot.Capsule.PartialText = result.FinalText
				c.snapshot.Capsule.PolishedText = result.PolishedText
				c.snapshot.Capsule.CanSkipPolish = false
				c.setCapsuleStageLocked(domain.StageInjecting, "")
				c.publishLocked()
			}
			c.mu.Unlock()
		}

		// Re-check frontmost app right before injection in case focus changed
		// during transcription or AI polish.
		if app, ok := c.currentActiveApp(ctx); ok {
			frontmost = app
			hasFrontmost = true
			if isValidExternalApp(app, c.bufferSelfPID()) {
				if strings.TrimSpace(app.AppName) != "" {
					entry.AppName = app.AppName
				}
				if strings.TrimSpace(app.BundleID) != "" {
					entry.BundleID = app.BundleID
				}
			}
		}
		frontmostSelf := hasFrontmost && isSelfApp(frontmost, c.bufferSelfPID())

		var injectRes domain.InjectionResult
		var injectErr error
		if frontmostSelf {
			injectErr = domain.ErrNoEditableField
		} else if inject != nil {
			injectRes, injectErr = inject(ctx, result.FinalText)
			if injectErr == nil && (injectRes.Status == domain.OutputFailed || injectRes.Status == domain.OutputPartial) {
				injectErr = errors.New("text output failed")
			}
		} else {
			injectTarget := frontmost
			if !hasFrontmost || !isValidExternalApp(frontmost, c.bufferSelfPID()) {
				injectTarget = domain.ActiveAppContext{}
			}
			injectRes, injectErr = c.injectCapsuleText(ctx, domain.InjectionRequest{
				Target:           injectTarget,
				Text:             result.FinalText,
				Mode:             domain.InjectAtCursor,
				Method:           settings.OutputMethod,
				ProtectClipboard: settings.ProtectClipboard,
			})
		}

		switch {
		case injectErr == nil:
			outcome.Injected = true
			outcome.Copied = false
			entry.OutputStatus = domain.OutputInserted
			entry.OutputMessage = domain.Message{}
		default:
			outcome.Injected = false
			outcome.Copied = injectRes.Status == domain.OutputCopied
			outcome.Err = injectErr
			if outcome.Copied {
				entry.OutputStatus = domain.OutputCopied
				entry.OutputMessage = domain.Message{Key: "history.outputStatus.copied"}
			} else {
				entry.OutputStatus = domain.OutputFailed
				entry.OutputMessage = domain.Message{Key: mapOutputErrorKey(injectErr)}
			}
		}
	}

	savedHistory := false
	if c.deps.Store != nil {
		entry.CreatedAt, entry.RawText, entry.ProcessedText = c.now(), result.RawText, result.FinalText
		entry.SceneID, entry.SceneName = scene.ID, scene.Name
		saved, err := c.deps.Store.CreateHistory(ctx, entry)
		if err != nil {
			return result, outcome, err
		}
		savedHistory = true
		c.finishUsage(rec, saved.ID)
		c.wakeSync()
		if pruner, ok := c.deps.Store.(historyPruner); ok && settings.History.Enabled {
			_, _ = pruner.PruneHistory(ctx, settings.History)
		}
	}

	if withInject {
		var scheduleReset bool
		var resetGen uint64
		var resetPhase domain.CapsulePhase
		var resetDelay time.Duration
		c.mu.Lock()
		if savedHistory {
			c.snapshot.LibraryRevision++
		}
		if ownsCapsule && c.ownsRemoteCapsuleLocked(capsuleGen) {
			finalizedCapsule = true
			c.clearRemoteCapsuleLocked()
			switch {
			case outcome.Injected:
				c.resetGen++
				resetGen = c.resetGen
				c.capsuleTarget = domain.ActiveAppContext{}
				c.snapshot.Capsule.Phase = domain.CapsuleSuccess
				c.snapshot.Capsule.PartialText = result.FinalText
				c.snapshot.Capsule.ResultText = ""
				c.snapshot.Capsule.NeedsManualCopy = false
				c.snapshot.Capsule.CopiedToClipboard = false
				c.snapshot.Capsule.FocusDrifted = false
				c.snapshot.Capsule.ReturnAppName = ""
				c.snapshot.Capsule.CanSkipPolish = false
				c.setCapsuleStageLocked(domain.StageNone, "")
				c.snapshot.Capsule.Message = domain.Message{Key: "capsule.success"}
				c.publishLocked()
				scheduleReset, resetPhase, resetDelay = true, domain.CapsuleSuccess, c.successResetDelay
			case strings.TrimSpace(result.FinalText) != "":
				reason := mapRecoveryReason(outcome.Err, target, frontmost, hasFrontmost)
				c.setRecoveryAndIdleCapsuleLocked(reason, result.FinalText, target, 0)
			default:
				resetGen = c.setCapsuleErrorLocked(domain.HotkeyPTT, entry.Duration, mapOutputErrorKey(outcome.Err))
				c.publishLocked()
				scheduleReset, resetPhase, resetDelay = true, domain.CapsuleError, c.errorResetDelay
			}
		} else if savedHistory {
			c.publishLocked()
		}
		c.mu.Unlock()
		if scheduleReset {
			c.scheduleIdleReset(resetGen, resetPhase, resetDelay)
		}
	} else if savedHistory {
		c.mu.Lock()
		c.snapshot.LibraryRevision++
		c.publishLocked()
		c.mu.Unlock()
	}

	if c.deps.Vocabulary != nil {
		learnText := result.FinalText
		if scene.Kind == domain.SceneTranslation {
			learnText = result.RawText
		}
		if err := c.deps.Vocabulary.Learn(result.RawText, learnText); err != nil {
			log.Printf("phone vocabulary learn: %v", err)
		}
		if result.PolishedText != "" && scene.Kind != domain.SceneTranslation {
			c.extractVocabulary(rec, result.RawText, result.FinalText, target.AppName)
		}
	}
	return result, outcome, nil
}

const (
	maxRemoteStreamDuration = 70 * time.Second
	remoteLevelSubframeMS   = 40
)

// watchPartialStream taps streaming STT partial frames (after paperStream applies
// any user live paper edits) and forwards changed non-empty transcripts to Watch.
type watchPartialStream struct {
	domain.StreamingSTTEngine
	onPartial func(string)
}

func (s watchPartialStream) StartStream(
	ctx context.Context,
	opts domain.TranscribeOptions,
	publish func(domain.PartialTranscript),
) (domain.StreamingSTTSession, error) {
	var lastMu sync.Mutex
	var lastText string
	return s.StreamingSTTEngine.StartStream(ctx, opts, func(frame domain.PartialTranscript) {
		publish(frame)
		if s.onPartial == nil {
			return
		}
		text := strings.TrimSpace(frame.Text)
		if text == "" {
			return
		}
		lastMu.Lock()
		changed := text != lastText
		if changed {
			lastText = text
		}
		lastMu.Unlock()
		if changed {
			s.onPartial(text)
		}
	})
}

func decodePCM16LE(data []byte) []float32 {
	n := len(data) / 2
	out := make([]float32, n)
	for i := range n {
		out[i] = float32(int16(binary.LittleEndian.Uint16(data[i*2:]))) / 32768
	}
	return out
}

func pushStreamLevels(levelsCh chan float32, samples []float32, format domain.AudioFormat) {
	if len(samples) == 0 {
		return
	}
	step := (format.SampleRate * max(1, format.Channels) * remoteLevelSubframeMS) / 1000
	if step <= 0 {
		step = 640
	}
	for start := 0; start < len(samples); start += step {
		end := min(len(samples), start+step)
		var sum float64
		for _, v := range samples[start:end] {
			sum += float64(v * v)
		}
		lvl := float32(math.Sqrt(sum / float64(end-start)))
		select {
		case levelsCh <- lvl:
		default:
			select {
			case <-levelsCh:
			default:
			}
			select {
			case levelsCh <- lvl:
			default:
			}
		}
	}
}

// RunRemoteStream drives the full desktop dictation pipeline (live waveform levels,
// streaming STT partials, Live Canvas / typewriter paper, incremental finish, AI polish,
// desktop injection with clipboard + recovery-bar fallback, and single-write history)
// directly from a remote PCM16 stream (e.g. Apple Watch WebSocket).
//
// Closing chunks while ctx is still active triggers normal stop & finalization.
// Cancelling ctx before chunks closes silently cancels the session and reclaims
// the desktop capsule to Idle without injecting text.
func (c *Controller) RunRemoteStream(
	ctx context.Context,
	req domain.ComputeRequest,
	audioFormat domain.AudioFormat,
	chunks <-chan []byte,
	onPartial func(string),
	inject func(context.Context, string) (domain.InjectionResult, error),
) (domain.ComputeResult, domain.RemoteInjectOutcome, error) {
	var zeroRes domain.ComputeResult
	var zeroOut domain.RemoteInjectOutcome

	if audioFormat.SampleRate == 0 {
		audioFormat.SampleRate = 16000
	}
	if audioFormat.Channels == 0 {
		audioFormat.Channels = 1
	}
	if audioFormat.SampleRate < 8000 || audioFormat.SampleRate > 192000 || audioFormat.Channels < 1 || audioFormat.Channels > 2 {
		return zeroRes, zeroOut, domain.ErrInvalidConfig
	}

	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return zeroRes, zeroOut, context.Canceled
	}
	c.workersWg.Add(1)
	defer c.workersWg.Done()
	settings := cloneSettings(c.snapshot.Settings)
	c.mu.Unlock()

	switch req.Scene {
	case "chat":
		settings.DefaultSceneID = string(domain.SceneSocialReply)
	case "code":
		settings.DefaultSceneID = string(domain.SceneCodeComment)
	}
	if c.deps.Profile != nil {
		if _, err := c.deps.Profile.Reload(); err != nil {
			log.Printf("reload profile: %v", err)
		}
	}
	if c.deps.STT == nil {
		return zeroRes, zeroOut, domain.ErrInvalidConfig
	}
	if err := c.checkEndpoints(ctx, domain.Settings{STT: settings.STT}); err != nil {
		return zeroRes, zeroOut, err
	}
	engine, engineErr := c.deps.STT.Engine(settings.STT.Provider)
	if engineErr != nil {
		return zeroRes, zeroOut, engineErr
	}

	var target domain.ActiveAppContext
	if c.deps.Native != nil {
		if app, ok := c.currentActiveApp(ctx); ok && isValidExternalApp(app, c.bufferSelfPID()) {
			target = app
			target.SelectedText = ""
			if settings.UseSelectedText {
				if sel, err := c.deps.Native.SelectedText(ctx, target); err == nil {
					target.SelectedText = sel
				}
			}
		}
	}

	var (
		ownsDesktop    bool
		rec            *recordingSession
		levelsCtx      context.Context
		levelsCancel   context.CancelFunc
		levelsCh       chan float32
		samplesCh      chan domain.AudioChunk
		preparedCanvas *canvasSession
		start          *recordingStart
	)

	// Phase 1: check desktop ownership and reserve c.recStarting under c.mu.
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return zeroRes, zeroOut, context.Canceled
	}
	if !c.isLocalBusyLocked() && !c.remoteCapsuleProc {
		ownsDesktop = true
		start = &recordingStart{}
		c.recStarting = start
		if modelEndpoint(settings.LLM) == modelEndpoint(c.snapshot.Settings.LLM) {
			settings.LLM.CachedModel = c.snapshot.Settings.LLM.CachedModel
		}
	}
	c.mu.Unlock()

	if ownsDesktop {
		defer func() {
			c.mu.Lock()
			if c.recStarting == start {
				c.recStarting = nil
			}
			c.mu.Unlock()
		}()

		levelsCtx, levelsCancel = context.WithCancel(context.Background())
		levelsCh = make(chan float32, 16)
		rec = &recordingSession{
			mode:       domain.HotkeyPTT,
			target:     target,
			startedAt:  c.now(),
			levelsStop: levelsCancel,
			levelsDone: make(chan struct{}),
			settings:   settings,
			engine:     engine,
		}
		rec.options.Config = settings.STT
		if c.deps.Vocabulary != nil {
			rec.options.ContextualStrings = c.deps.Vocabulary.Hints(target)
		}

		streaming, pauseChunks := dictationSTTPaths(settings, engine)
		if settings.LiveStreamingEnabled() && (streaming != nil || pauseChunks) && !req.SkipPolish {
			preparedCanvas = c.prepareLiveCanvas(levelsCtx, rec)
		}

		// Phase 2: attach recording & prepared Live Canvas under c.mu (pure memory updates).
		c.mu.Lock()
		if c.recStarting == start {
			c.recStarting = nil
		}
		if c.stopped || start.cancel || ctx.Err() != nil {
			c.mu.Unlock()
			preparedCanvas.cancelAndReset()
			levelsCancel()
			if err := ctx.Err(); err != nil {
				return zeroRes, zeroOut, err
			}
			return zeroRes, zeroOut, context.Canceled
		}
		c.clearRemoteCapsuleLocked()
		c.rec = rec
		c.bufPinnedOnce = false
		if settings.VoiceBufferMode || c.buf.Snapshot().Visible {
			rec.bufferRound = true
			c.buf.BeginRecording(target)
			c.snapshot.Buffer = c.buf.Snapshot()
		}

		metadata := c.remoteCapsuleMetadata(settings, remoteAudioSource(req.DeviceName, true))
		applyCapsuleMicDevice(&metadata, req.DeviceName)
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
		metadata.Phase = domain.CapsuleListening
		metadata.Mode = domain.HotkeyPTT
		metadata.Message = domain.Message{Key: "capsule.listening"}
		if isValidExternalApp(target, c.bufferSelfPID()) {
			metadata.ReturnAppName = targetAppDisplayName(target)
		}
		c.snapshot.Capsule = metadata

		if streaming != nil || pauseChunks {
			samplesCh = make(chan domain.AudioChunk, 512)
			if !req.SkipPolish && settings.LiveStreamingEnabled() {
				if preparedCanvas != nil {
					c.attachLiveCanvasLocked(preparedCanvas)
				} else {
					liveCtx, stopLive := context.WithCancel(levelsCtx)
					rec.stopLive = stopLive
					c.startLivePolish(liveCtx, rec)
				}
			}
			if pauseChunks {
				var onPartialFrame func(domain.PartialTranscript)
				if onPartial != nil {
					var lastMu sync.Mutex
					var lastText string
					onPartialFrame = func(frame domain.PartialTranscript) {
						text := strings.TrimSpace(frame.Text)
						if text == "" {
							return
						}
						lastMu.Lock()
						changed := text != lastText
						if changed {
							lastText = text
						}
						lastMu.Unlock()
						if changed {
							onPartial(text)
						}
					}
				}
				rec.stream = c.startPauseDictationLocked(rec, samplesCh, onPartialFrame)
			} else {
				rec.stream = c.startDictationStream(rec, watchPartialStream{
					StreamingSTTEngine: paperStream{StreamingSTTEngine: streaming, rec: rec},
					onPartial:          onPartial,
				}, samplesCh)
			}
		}
		if !req.SkipPolish {
			rec.polishSnapshot = c.preloadRecordingPolish(rec.target, rec.settings, rec.mode)
		}
		c.setExternalRecordingActive(true)
		c.publishLocked()
		c.mu.Unlock()

		if preparedCanvas != nil {
			preparedCanvas.startTickLoop(levelsCtx)
		}
		warmSTTEngine(engine, settings.STT)
		if !req.SkipPolish {
			c.warmDictationHarness(settings, domain.HotkeyPTT)
		}
		c.refreshModels(settings.LLM)
		c.workersWg.Add(1)
		go func() {
			defer c.workersWg.Done()
			c.runLevelsLoop(levelsCtx, rec, levelsCh)
		}()
	}

	var samplesClosed bool
	closeSamples := func() {
		if samplesCh != nil && !samplesClosed {
			samplesClosed = true
			close(samplesCh)
		}
	}

	cancelDesktop := func() {
		if !ownsDesktop {
			return
		}
		c.mu.Lock()
		wasDesktopCancelled := rec.cancelled
		activeRec := c.rec == rec
		if activeRec && !rec.stopping {
			rec.stopping = true
			rec.cancelled = true
			rec.levelsStop()
			if rec.bufferRound {
				c.buf.CancelRecording()
				c.snapshot.Buffer = c.buf.Snapshot()
			}
			c.rec = nil
			c.resetGen++
			c.setCapsuleIdleLocked()
		}
		c.mu.Unlock()

		if activeRec && !wasDesktopCancelled {
			c.setExternalRecordingActive(false)
			c.resetHotkeyActive()
			rec.stream.cancel()
			rec.canvas.cancelAndReset()
			<-rec.levelsDone
			c.finishUsage(rec, 0)
		} else {
			rec.levelsStop()
			<-rec.levelsDone
		}
		closeSamples()
	}

	channels := max(1, audioFormat.Channels)
	samplePeriod := time.Second / time.Duration(audioFormat.SampleRate)
	maxSamples := int(maxRemoteStreamDuration/time.Second) * audioFormat.SampleRate * channels
	var allSamples []float32
	var desktopCancelled <-chan struct{}
	if ownsDesktop {
		desktopCancelled = levelsCtx.Done()
	}

readLoop:
	for {
		select {
		case <-ctx.Done():
			cancelDesktop()
			return zeroRes, zeroOut, ctx.Err()
		case <-desktopCancelled:
			cancelDesktop()
			return zeroRes, zeroOut, context.Canceled
		case raw, ok := <-chunks:
			if !ok {
				break readLoop
			}
			if len(raw) == 0 || len(raw)%(2*channels) != 0 {
				continue
			}
			pcm := decodePCM16LE(raw)
			remaining := maxSamples - len(allSamples)
			if remaining <= 0 {
				continue
			}
			if len(pcm) > remaining {
				pcm = pcm[:remaining]
			}
			offset := time.Duration(len(allSamples)/channels) * samplePeriod
			allSamples = append(allSamples, pcm...)
			if ownsDesktop {
				if samplesCh != nil {
					select {
					case samplesCh <- domain.AudioChunk{Format: audioFormat, Samples: pcm, Offset: offset}:
					default:
					}
				}
				pushStreamLevels(levelsCh, pcm, audioFormat)
			}
		}
	}

	if ctx.Err() != nil {
		cancelDesktop()
		return zeroRes, zeroOut, ctx.Err()
	}

	buf := domain.AudioBuffer{
		Format:   audioFormat,
		Samples:  allSamples,
		Duration: time.Duration(len(allSamples)/channels) * samplePeriod,
	}

	if !ownsDesktop {
		if len(buf.Samples) == 0 {
			logRemoteNoSpeech("RunRemoteStream.empty_samples", req, &buf, false)
			return zeroRes, zeroOut, domain.ErrNoSpeech
		}
		req.Audio = &buf
		return c.runRemoteCompute(ctx, req, inject, true)
	}

	// Transition from listening into processing (mirroring stopRecording in dictation.go).
	c.mu.Lock()
	if c.stopped || c.rec != rec || rec.stopping || rec.cancelled {
		c.mu.Unlock()
		cancelDesktop()
		return zeroRes, zeroOut, context.Canceled
	}
	rec.stopping = true
	rec.levelsStop()
	c.snapshot.Capsule.LiveRevision = nil
	c.setCapsuleStageLocked(domain.StageStoppingAudio, "")
	c.publishLocked()
	c.mu.Unlock()

	c.setExternalRecordingActive(false)
	c.resetHotkeyActive()
	<-rec.levelsDone
	closeSamples()

	procCtx, procCancel := context.WithCancel(ctx)
	defer procCancel()

	c.mu.Lock()
	c.rec = nil
	if rec.cancelled || c.stopped || ctx.Err() != nil {
		c.mu.Unlock()
		c.finishUsage(rec, 0)
		rec.stream.cancel()
		rec.canvas.cancelAndReset()
		return zeroRes, zeroOut, context.Canceled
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

	defer rec.stream.cancel()
	return c.finishRemoteStreamPipeline(procCtx, procGen, rec, buf, req, inject)
}

func (c *Controller) finishRemoteStreamPipeline(
	procCtx context.Context,
	procGen uint64,
	rec *recordingSession,
	buf domain.AudioBuffer,
	req domain.ComputeRequest,
	inject func(context.Context, string) (domain.InjectionResult, error),
) (domain.ComputeResult, domain.RemoteInjectOutcome, error) {
	var result domain.ComputeResult
	var outcome domain.RemoteInjectOutcome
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
		saved := c.saveDictationHistory(procCtx, rec, buf, domain.HistoryEntry{
			RawText:       trans.Text,
			OutputStatus:  domain.OutputFailed,
			OutputMessage: domain.Message{Key: key},
		}, true)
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
		rec.canvas.cancelAndReset()
		return result, outcome, context.Canceled
	}
	if len(buf.Samples) == 0 {
		hasImages := rec.visual != nil && rec.visual.Count() > 0
		logRemoteNoSpeech("finishRemoteStreamPipeline.empty_samples", req, &buf, hasImages)
		rec.canvas.cancelAndReset()
		fail(mapSTTErrorKey(domain.ErrNoSpeech))
		return result, outcome, domain.ErrNoSpeech
	}

	// 1. Speech-to-text finalization (preferring streaming FinishIncremental).
	var streamed bool
	var usedIncremental bool
	var triedStream bool
	var err error
	llmAvailable := !req.SkipPolish && c.deps.LLM != nil && c.llmConfigured(settings.LLM)
	canLLMJudge := rec.paper == nil && settings.AutoPolish && llmAvailable && !(settings.UseSelectedText && strings.TrimSpace(target.SelectedText) != "")
	if rec.engine == nil {
		rec.canvas.cancelAndReset()
		fail("capsule.errors.stt_not_configured")
		return result, outcome, domain.ErrInvalidConfig
	}
	speechCtx, cancelSpeech := context.WithTimeout(procCtx, stt.TranscriptionTimeout)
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
		trans, err = rec.engine.Transcribe(speechCtx, buf, rec.options)
		cancelSpeech()
	}
	if isCancelled() {
		rec.canvas.cancelAndReset()
		return result, outcome, context.Canceled
	}
	if err != nil || strings.TrimSpace(trans.Text) == "" {
		if err == nil {
			err = domain.ErrNoSpeech
		}
		if errors.Is(err, domain.ErrNoSpeech) {
			hasImages := rec.visual != nil && rec.visual.Count() > 0
			logRemoteNoSpeech("finishRemoteStreamPipeline.stt_no_speech", req, &buf, hasImages)
		}
		rec.canvas.cancelAndReset()
		trans = domain.Transcription{}
		fail(mapSTTErrorKey(err))
		return result, outcome, err
	}

	rawText := trans.Text
	if rec.paper != nil && rec.canvas == nil {
		rawText = rec.paper.text + rec.paper.tail(rawText)
	}
	processedText := rawText
	result.RawText = rawText
	result.STTModel = sttModelName(settings.STT)
	if result.STTModel == "" {
		result.STTModel = rec.engine.Name()
	}

	c.mu.Lock()
	if !c.procActive || c.procGen != procGen {
		c.mu.Unlock()
		rec.canvas.cancelAndReset()
		return result, outcome, context.Canceled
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
	c.publishLocked()
	c.mu.Unlock()

	// 2. Live Canvas commit or AI polish (reusing desktop polish helpers directly).
	var llmProvider, sceneID, sceneName string
	var polishSuccessKey string
	var canvasLearnSnap domain.SubtitleCanvas
	polishStatus := domain.PolishNone
	var polishMessage domain.Message
	direct := false

	polishWithReplay := func(resolved resolvedPolish, inputText string, allowReplay bool) (finalRaw, polished string, skipped bool, err error) {
		finalRaw = inputText
		buildReq := func(text string, canReplay bool) domain.PolishRequest {
			pReq := resolved.polishRequest(text, trans.Language, target)
			pReq.CanRequestFullASR = canReplay
			if settings.ContextAdaptation {
				if resolved.scene.Kind == domain.SceneSocialReply {
					pReq.PersonalStyleExamples = rec.recordingStyleExamples(procCtx, c)
				}
				pReq.RecentContext = c.recentContext(target, text)
			}
			return pReq
		}

		pReq := buildReq(finalRaw, allowReplay)
		usageCtx := c.observeUsage(procCtx, rec, domain.UsageFeaturePolish)
		polished, skipped, err = c.polishDictation(usageCtx, procGen, settings.LLM, pReq)
		if isCancelled() || skipped || err != nil || !allowReplay || !isFullASRReplayToken(polished) {
			return finalRaw, polished, skipped, err
		}

		log.Printf("watch-stream stt: polish model requested full-audio replay (prev_runes=%d)", utf8.RuneCountInString(finalRaw))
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
			if lang := strings.TrimSpace(reTrans.Language); lang != "" {
				trans.Language = lang
			}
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
			return finalRaw, "", false, nil
		}
		return finalRaw, polished, skipped, err
	}

	if req.SkipPolish {
		rec.canvas.cancelAndReset()
		polishStatus = domain.PolishSkipped
	} else if rec.canvas != nil {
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
		} else if llmAvailable && !rec.canvas.needsCanvasFinal(rawText) {
			skipped, fallbackText := rec.canvas.abortForDirectPolish(rawText)
			if isCancelled() {
				return result, outcome, context.Canceled
			}
			if skipped {
				processedText = strings.TrimSpace(fallbackText)
				if processedText == "" {
					processedText = rawText
				}
				c.mu.Lock()
				if c.procActive && c.procGen == procGen {
					c.snapshot.Capsule.CanSkipPolish = false
					c.snapshot.Capsule.PartialText = processedText
					c.publishLocked()
				}
				c.mu.Unlock()
				polishSuccessKey = "capsule.polishSkipped"
				polishStatus = domain.PolishSkipped
			} else if shouldFastPathPolish(rawText, mode, resolvedScene, resolved.instructions, settings, target) {
				c.mu.Lock()
				if c.procActive && c.procGen == procGen {
					c.snapshot.Capsule.Canvas = nil
					c.snapshot.Capsule.PartialText = rawText
					c.publishLocked()
				}
				c.mu.Unlock()
				direct = true
				polishSuccessKey = "capsule.fastPathSuccess"
				polishStatus = domain.PolishFastPath
			} else {
				c.mu.Lock()
				if c.procActive && c.procGen == procGen {
					c.snapshot.Capsule.Canvas = nil
					c.snapshot.Capsule.PartialText = rawText
					c.publishLocked()
				}
				c.mu.Unlock()

				var polished string
				var directSkipped bool
				var directErr error
				rawText, polished, directSkipped, directErr = polishWithReplay(resolved, rawText, canLLMJudge && usedIncremental)
				if isCancelled() {
					return result, outcome, context.Canceled
				}
				if directSkipped {
					processedText = rawText
					polishSuccessKey = "capsule.polishSkipped"
					polishStatus = domain.PolishSkipped
				} else if directErr != nil || strings.TrimSpace(polished) == "" {
					processedText = rawText
					polishStatus = domain.PolishFailed
					polishMessage = domain.Message{Key: mapPolishErrorKey(directErr)}
				} else {
					cleaned := strings.TrimSpace(domain.StripPolishMarkers(rawText, polished))
					if cleaned == "" {
						processedText = rawText
						polishStatus = domain.PolishFailed
						polishMessage = domain.Message{Key: "history.polishReason.empty"}
					} else {
						processedText = cleaned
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
			}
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

			res := rec.canvas.flushAndCommit(flushCtx, rawText)
			flushCancel()
			canvasLearnSnap = res.finalSnap
			processedText = res.text
			if rec.paper == nil {
				processedText = strings.TrimSpace(processedText)
			}

			c.mu.Lock()
			skipped := res.skipped || attempt.skipped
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
				return result, outcome, context.Canceled
			}
			switch {
			case skipped:
				polishSuccessKey = "capsule.polishSkipped"
				polishStatus = domain.PolishSkipped
			case rec.paper == nil && (res.flushErr != nil || !res.finalApplied) && llmAvailable:
				fallbackInput := strings.TrimSpace(rawText)
				if res.hasSelfEdit || fallbackInput == "" {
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
				fallbackInput, polished, fbSkipped, fbErr = polishWithReplay(resolved, fallbackInput, canLLMJudge && usedIncremental && !res.hasSelfEdit)
				if !res.hasSelfEdit {
					rawText = fallbackInput
				}
				if isCancelled() {
					return result, outcome, context.Canceled
				}
				if fbSkipped {
					if !res.hasSelfEdit && processedText == "" {
						processedText = fallbackInput
					}
					polishSuccessKey = "capsule.polishSkipped"
					polishStatus = domain.PolishSkipped
				} else if fbErr != nil || strings.TrimSpace(polished) == "" {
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

		if shouldFastPathPolish(rawText, mode, resolvedScene, combinedInst, settings, target) {
			direct = true
			polishSuccessKey = "capsule.fastPathSuccess"
			polishStatus = domain.PolishFastPath
		} else {
			var polished string
			var skipped bool
			rawText, polished, skipped, err = polishWithReplay(resolved, rawText, canLLMJudge && usedIncremental)
			if isCancelled() {
				return result, outcome, context.Canceled
			}
			if skipped {
				processedText = rawText
				polishSuccessKey = "capsule.polishSkipped"
				polishStatus = domain.PolishSkipped
			} else if err != nil || strings.TrimSpace(polished) == "" {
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

	if rec.paper != nil && rec.canvas == nil && !strings.HasPrefix(processedText, rec.paper.text) {
		processedText = rawText
		polishStatus = domain.PolishSkipped
	}
	if direct && rec.paper == nil {
		if vocab, ok := c.deps.Vocabulary.(interface{ ApplyCorrections(string) string }); ok {
			processedText = vocab.ApplyCorrections(rawText)
		}
	}

	result.RawText = rawText
	result.FinalText = processedText
	result.Scene = sceneID
	if polishStatus == domain.PolishDone {
		result.Polished = true
		result.PolishedText = processedText
		result.AIModel = c.activeDisplayModel(settings.LLM)
		if result.AIModel == "" {
			result.AIModel = effectiveLLMModel(settings.LLM)
		}
	}

	if strings.TrimSpace(processedText) == "" {
		hasImages := rec.visual != nil && rec.visual.Count() > 0
		logRemoteNoSpeech("finishRemoteStreamPipeline.final_empty", req, &buf, hasImages)
		fail(mapSTTErrorKey(domain.ErrNoSpeech))
		return result, outcome, domain.ErrNoSpeech
	}

	// 2b. Route to persistent editable voice buffer when active.
	if !isCancelled() {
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
			if c.saveDictationHistory(procCtx, rec, buf, domain.HistoryEntry{
				RawText:       rawText,
				ProcessedText: processedText,
				Language:      trans.Language,
				LLMProvider:   llmProvider,
				SceneID:       sceneID,
				SceneName:     sceneName,
				OutputStatus:  domain.OutputSkipped,
				PolishStatus:  polishStatus,
				PolishMessage: polishMessage,
			}, true) {
				c.bumpLibraryRevision()
			}
			c.completeBufferRound(target, processedText, settings, rec.bufferRound)
			outcome.Injected = true
			return result, outcome, nil
		}
		c.mu.Unlock()
	}

	// 3. Text injection (1A: never blindly inject into a newly switched window
	// and never silently overwrite the user's clipboard on failure).
	stopFocusWatch()
	if isCancelled() {
		return result, outcome, context.Canceled
	}
	if !setPhase(domain.CapsuleInjecting, "capsule.injecting") {
		return result, outcome, context.Canceled
	}

	injectTarget := target
	var observedFrontmost domain.ActiveAppContext
	hasObservedFrontmost := false
	if app, ok := c.currentActiveApp(procCtx); ok {
		observedFrontmost = app
		hasObservedFrontmost = true
	}
	frontmostSelf := hasObservedFrontmost && isSelfApp(observedFrontmost, c.bufferSelfPID())
	targetCaptured := isValidExternalApp(target, c.bufferSelfPID())
	focusDrifted := targetCaptured && hasObservedFrontmost &&
		(observedFrontmost.ProcessID > 0 || strings.TrimSpace(observedFrontmost.BundleID) != "") &&
		!sameAppContext(observedFrontmost, target)

	var outputRes domain.InjectionResult
	var outputErr error
	if focusDrifted {
		outputErr = domain.ErrTargetChanged
	} else if frontmostSelf {
		outputErr = domain.ErrNoEditableField
	} else if inject != nil {
		outputRes, outputErr = inject(procCtx, processedText)
		if outputErr == nil && (outputRes.Status == domain.OutputFailed || outputRes.Status == domain.OutputPartial) {
			outputErr = errors.New("text output failed")
		}
	} else {
		if !targetCaptured && hasObservedFrontmost && isValidExternalApp(observedFrontmost, c.bufferSelfPID()) {
			injectTarget = observedFrontmost
		}
		injectionMode := domain.InjectAtCursor
		if settings.UseSelectedText && strings.TrimSpace(target.SelectedText) != "" && sceneID != "" && revision.MatchString(rawText) {
			injectionMode = domain.InjectReplaceSelection
		}
		outputRes, outputErr = c.injectCapsuleText(procCtx, domain.InjectionRequest{
			Target:           injectTarget,
			Text:             processedText,
			Mode:             injectionMode,
			Method:           settings.OutputMethod,
			ProtectClipboard: settings.ProtectClipboard,
		})
	}

	outputStatus := domain.OutputInserted
	outputMessage := domain.Message{}
	switch {
	case outputErr == nil:
		outcome.Injected = true
		outcome.Copied = false
	default:
		outcome.Injected = false
		outcome.Copied = outputRes.Status == domain.OutputCopied
		outcome.Err = outputErr
		if outcome.Copied {
			outputStatus = domain.OutputCopied
			outputMessage = domain.Message{Key: "history.outputStatus.copied"}
		} else {
			outputStatus = domain.OutputFailed
			outputMessage = domain.Message{Key: mapOutputErrorKey(outputErr)}
		}
	}

	var recoveryReason domain.RecoveryReason
	if outputErr != nil && strings.TrimSpace(processedText) != "" {
		recoveryReason = mapRecoveryReason(outputErr, target, observedFrontmost, hasObservedFrontmost)
	}

	// 4. Vocabulary learning & single-write history persistence.
	if c.deps.Vocabulary != nil && !isCancelled() {
		learnText := processedText
		if sceneID == string(domain.SceneTranslation) || target.SelectedText != "" {
			learnText = rawText
		}
		if err := c.deps.Vocabulary.Learn(rawText, learnText); err != nil {
			log.Printf("watch-stream vocabulary learn: %v", err)
		}
	}

	historyAppName := strings.TrimSpace(injectTarget.AppName)
	historyBundleID := strings.TrimSpace(injectTarget.BundleID)
	if historyAppName == "" {
		historyAppName = strings.TrimSpace(req.AppName)
	}
	if historyAppName == "" {
		historyAppName = strings.TrimSpace(req.DeviceName)
	}
	if historyAppName == "" {
		historyAppName = "remote-inject"
	}
	if historyBundleID == "" {
		historyBundleID = "remote-inject"
	}

	savedHistory := c.saveDictationHistory(procCtx, rec, buf, domain.HistoryEntry{
		RawText:       rawText,
		ProcessedText: processedText,
		Language:      trans.Language,
		LLMProvider:   llmProvider,
		SceneID:       sceneID,
		SceneName:     sceneName,
		BundleID:      historyBundleID,
		AppName:       historyAppName,
		OutputStatus:  outputStatus,
		OutputMessage: outputMessage,
		PolishStatus:  polishStatus,
		PolishMessage: polishMessage,
	}, false)

	var scheduleReset bool
	var resetGen uint64
	var resetPhase domain.CapsulePhase
	var resetDelay time.Duration

	c.mu.Lock()
	if savedHistory {
		c.snapshot.LibraryRevision++
	}
	if !c.procActive || c.procGen != procGen {
		if savedHistory {
			c.publishLocked()
		}
		c.mu.Unlock()
		return result, outcome, nil
	}
	c.procActive = false
	c.procTarget = domain.ActiveAppContext{}
	c.canvasProcRec = nil
	c.canvasSkip = nil
	c.procCancel = nil

	switch {
	case outcome.Injected:
		c.resetGen++
		resetGen = c.resetGen
		c.capsuleTarget = domain.ActiveAppContext{}
		c.snapshot.Capsule.Phase = domain.CapsuleSuccess
		c.snapshot.Capsule.PartialText = processedText
		c.snapshot.Capsule.ResultText = ""
		c.snapshot.Capsule.NeedsManualCopy = false
		c.snapshot.Capsule.CopiedToClipboard = false
		c.snapshot.Capsule.FocusDrifted = false
		c.snapshot.Capsule.ReturnAppName = ""
		c.snapshot.Capsule.CanSkipPolish = false
		c.setCapsuleStageLocked(domain.StageNone, "")
		c.lastDictation = recentDictation{}
		if settings.ContextAdaptation && utf8.RuneCountInString(processedText) <= 1500 {
			c.lastDictation = recentDictation{
				appName:     injectTarget.AppName,
				bundleID:    injectTarget.BundleID,
				windowTitle: injectTarget.WindowTitle,
				text:        processedText,
				at:          c.now(),
			}
		}
		if polishSuccessKey != "" {
			c.snapshot.Capsule.Message = domain.Message{Key: polishSuccessKey}
		} else {
			c.snapshot.Capsule.Message = domain.Message{Key: "capsule.success"}
		}
		c.publishLocked()
		scheduleReset, resetPhase, resetDelay = true, domain.CapsuleSuccess, c.successResetDelay
	case strings.TrimSpace(processedText) != "":
		c.setRecoveryAndIdleCapsuleLocked(recoveryReason, processedText, target, 0)
	default:
		resetGen = c.setCapsuleErrorLocked(mode, buf.Duration, mapOutputErrorKey(outcome.Err))
		c.publishLocked()
		scheduleReset, resetPhase, resetDelay = true, domain.CapsuleError, c.errorResetDelay
	}
	c.mu.Unlock()

	if scheduleReset {
		c.scheduleIdleReset(resetGen, resetPhase, resetDelay)
	}
	if outcome.Injected {
		if len(canvasLearnSnap.Segments) > 0 && sceneID != string(domain.SceneTranslation) && target.SelectedText == "" {
			c.learnCanvasVocabularyAsync(canvasLearnSnap)
		} else if sceneID != "" && sceneID != string(domain.SceneTranslation) && target.SelectedText == "" {
			c.extractVocabulary(rec, rawText, processedText, target.AppName)
		}
	}
	return result, outcome, nil
}
