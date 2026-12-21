package pipeline

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"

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

func (c *Controller) ComputeInfo() (domain.STTProvider, bool, bool) {
	settings := c.Snapshot().Settings
	return settings.STT.Provider, c.autoPolishEnabled(settings), c.deps.LLM != nil && c.llmConfigured(settings.LLM)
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

func isRemoteInjectBlockedErr(err error) bool {
	return errors.Is(err, domain.ErrPermissionRequired) ||
		errors.Is(err, domain.ErrRemoteDisabled) ||
		errors.Is(err, domain.ErrInvalidConfig)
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
	if req.Audio != nil && c.deps.STT != nil {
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
		opts := domain.TranscribeOptions{Config: settings.STT}
		if c.deps.Vocabulary != nil {
			opts.ContextualStrings = c.deps.Vocabulary.Hints(target)
		}
		speechCtx, cancel := context.WithTimeout(ctx, stt.TranscriptionTimeout)
		trans, err := sttEngine.Transcribe(speechCtx, *req.Audio, opts)
		cancel()
		if err != nil {
			failRemoteCapsule(mapSTTErrorKey(err))
			return result, outcome, err
		}
		entry.Language, entry.Duration, entry.Provider = trans.Language, req.Audio.Duration, settings.STT.Provider
		result.RawText, result.STTModel = trans.Text, sttModelName(settings.STT)
		if result.STTModel == "" {
			result.STTModel = sttEngine.Name()
		}
	}
	if strings.TrimSpace(result.RawText) == "" {
		failRemoteCapsule(mapSTTErrorKey(domain.ErrNoSpeech))
		return result, outcome, domain.ErrNoSpeech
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
	automatic := c.autoPolishEnabled(settings) && !shouldFastPathPolish(result.RawText, entry.Mode, scene, instructions, settings, target)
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
				if settings.ContextAdaptation && scene.Kind == domain.SceneSocialReply {
					polish.PersonalStyleExamples = c.styleExamples(ctx, target)
				}
				usageCtx := c.observeUsage(ctx, rec, domain.UsageFeaturePolish)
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
				var text string
				var err error
				if streaming, ok := c.deps.LLM.(domain.StreamingLLMClient); ok && onDelta != nil {
					text, err = streaming.PolishStream(usageCtx, config, polish, onDelta)
				} else {
					text, err = c.deps.LLM.Polish(usageCtx, config, polish)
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
					aiModel := config.Model
					if aiModel == "" {
						aiModel = displayModel
					}
					result.PolishedText, result.FinalText, result.AIModel = cleaned, cleaned, aiModel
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
			injectErr = domain.ErrPasteUnconfirmed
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
		case isRemoteInjectBlockedErr(injectErr):
			outcome.Injected = false
			outcome.Copied = false
			outcome.Err = injectErr
			entry.OutputStatus = domain.OutputFailed
			entry.OutputMessage = domain.Message{Key: mapOutputErrorKey(injectErr)}
		default:
			copied := false
			if injectRes.Status == domain.OutputCopied {
				copied = true
			} else if !errors.Is(injectErr, domain.ErrSecureField) && c.deps.Native != nil {
				if clipErr := c.deps.Native.ClipboardWrite(ctx, result.FinalText); clipErr == nil {
					copied = true
				}
			}
			outcome.Injected = false
			outcome.Copied = copied
			outcome.Err = injectErr
			if copied {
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
			case isRemoteInjectBlockedErr(outcome.Err):
				resetGen = c.setCapsuleErrorLocked(domain.HotkeyPTT, entry.Duration, mapOutputErrorKey(outcome.Err))
				c.publishLocked()
				scheduleReset, resetPhase, resetDelay = true, domain.CapsuleError, c.errorResetDelay
			default:
				c.setCapsuleErrorLocked(domain.HotkeyPTT, entry.Duration, mapOutputErrorKey(outcome.Err))
				c.snapshot.Capsule.ResultText = result.FinalText
				c.snapshot.Capsule.NeedsManualCopy = true
				c.snapshot.Capsule.CopiedToClipboard = outcome.Copied
				c.snapshot.Capsule.FocusDrifted = false
				c.snapshot.Capsule.ReturnAppName = ""
				c.capsuleTarget = domain.ActiveAppContext{}
				c.publishLocked()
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
