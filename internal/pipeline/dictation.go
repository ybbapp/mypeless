package pipeline

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/dictionary"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/llm"
	"github.com/ybbapp/mypeless/internal/scenes"
)

type recordingSession struct {
	mode       domain.HotkeyMode
	target     domain.ActiveAppContext
	startedAt  time.Time
	stopping   bool
	levelsStop context.CancelFunc
	levelsDone chan struct{}
}

// StartRecording begins audio capture for HotkeyPTT or HotkeyTranslate.
func (c *Controller) StartRecording(ctx context.Context, mode domain.HotkeyMode) error {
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
	if c.rec != nil || c.procActive {
		c.mu.Unlock()
		return domain.ErrBusy
	}
	c.workersWg.Add(1)
	defer c.workersWg.Done()
	settings := cloneSettings(c.snapshot.Settings)
	c.resetGen++
	c.mu.Unlock()

	var target domain.ActiveAppContext
	if c.deps.Native != nil {
		if t, err := c.deps.Native.ActiveApp(ctx); err == nil {
			target = t
			if settings.UseSelectedText {
				if sel, err := c.deps.Native.SelectedText(ctx, target); err == nil {
					target.SelectedText = sel
				}
			}
		}
	}

	// Re-check concurrency after native capture before starting microphone.
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return context.Canceled
	}
	if c.rec != nil || c.procActive {
		c.mu.Unlock()
		return domain.ErrBusy
	}
	c.mu.Unlock()

	err := c.deps.Audio.Start(ctx, domain.RecordingOptions{
		DeviceID:    settings.AudioDeviceID,
		MaxDuration: settings.MaxRecordingDuration,
	})
	if err != nil {
		log.Printf("audio start failed (mode=%s, device=%q): %v", mode, settings.AudioDeviceID, err)
		c.mu.Lock()
		resetGen := c.setCapsuleErrorLocked(mode, 0, mapAudioErrorKey(err))
		c.publishLocked()
		c.mu.Unlock()
		c.scheduleIdleReset(resetGen, domain.CapsuleError, c.errorResetDelay)
		return err
	}

	levelsCtx, levelsCancel := context.WithCancel(context.Background())
	rec := &recordingSession{
		mode:       mode,
		target:     target,
		startedAt:  c.now(),
		levelsStop: levelsCancel,
		levelsDone: make(chan struct{}),
	}

	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		levelsCancel()
		cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = c.deps.Audio.Stop(cleanup)
		return context.Canceled
	}
	c.rec = rec
	c.resetGen++
	c.snapshot.Capsule = domain.CapsuleState{
		Phase:   domain.CapsuleListening,
		Mode:    mode,
		Message: domain.Message{Key: "capsule.listening"},
	}
	c.publishLocked()
	c.mu.Unlock()

	levelsCh := c.deps.Audio.LevelsChannel()
	c.workersWg.Add(1)
	go func() {
		defer c.workersWg.Done()
		c.runLevelsLoop(levelsCtx, rec, levelsCh)
	}()

	return nil
}

// StopRecording stops audio capture and runs transcription, correction,
// polishing/translation, injection, and history persistence asynchronously.
func (c *Controller) StopRecording(ctx context.Context) error {
	c.mu.Lock()
	rec := c.rec
	if c.stopped || rec == nil || rec.stopping {
		c.mu.Unlock()
		return fmt.Errorf("%w: no active recording", domain.ErrNotFound)
	}
	rec.stopping = true
	c.workersWg.Add(1)
	defer c.workersWg.Done()
	settings := cloneSettings(c.snapshot.Settings)
	c.mu.Unlock()

	rec.levelsStop()
	buf, err := c.deps.Audio.Stop(ctx)
	<-rec.levelsDone

	if err != nil {
		log.Printf("audio stop failed (mode=%s): %v", rec.mode, err)
		c.mu.Lock()
		if c.rec == rec {
			c.rec = nil
		}
		resetGen := c.setCapsuleErrorLocked(rec.mode, 0, mapAudioErrorKey(err))
		c.publishLocked()
		c.mu.Unlock()
		c.scheduleIdleReset(resetGen, domain.CapsuleError, c.errorResetDelay)
		return err
	}

	procCtx, procCancel := context.WithCancel(context.Background())

	c.mu.Lock()
	if c.rec != rec {
		c.mu.Unlock()
		procCancel()
		return nil
	}
	c.rec = nil
	c.procActive = true
	c.procGen++
	procGen := c.procGen
	c.procCancel = procCancel
	c.resetGen++
	c.snapshot.Capsule = domain.CapsuleState{
		Phase:    domain.CapsuleTranscribing,
		Mode:     rec.mode,
		Duration: buf.Duration,
		Message:  domain.Message{Key: "capsule.transcribing"},
	}
	c.publishLocked()
	c.mu.Unlock()

	c.workersWg.Add(1)
	go func() {
		defer c.workersWg.Done()
		defer procCancel()
		c.runDictationPipeline(procCtx, procGen, rec.mode, rec.target, buf, settings)
	}()

	return nil
}

// CancelRecording aborts an active recording or in-flight transcription/polish.
func (c *Controller) CancelRecording(_ context.Context) error {
	c.mu.Lock()
	rec := c.rec
	procActive := c.procActive
	procCancel := c.procCancel

	if rec == nil && !procActive {
		c.mu.Unlock()
		return nil
	}

	var mode domain.HotkeyMode
	if rec != nil {
		rec.stopping = true
		mode = rec.mode
		c.rec = nil
	}
	if procActive {
		mode = c.snapshot.Capsule.Mode
		c.procActive = false
		c.procGen++
		c.procCancel = nil
	}
	c.resetGen++
	resetGen := c.resetGen
	c.snapshot.Capsule = domain.CapsuleState{
		Phase:   domain.CapsuleCancelled,
		Mode:    mode,
		Message: domain.Message{Key: "capsule.cancelled"},
	}
	c.publishLocked()
	c.mu.Unlock()

	c.scheduleIdleReset(resetGen, domain.CapsuleCancelled, c.cancelResetDelay)

	if procCancel != nil {
		procCancel()
	}
	if rec != nil {
		rec.levelsStop()
		if c.deps.Audio != nil {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_, _ = c.deps.Audio.Stop(cleanupCtx)
			cancel()
		}
		<-rec.levelsDone
	}
	return nil
}

func (c *Controller) runLevelsLoop(ctx context.Context, rec *recordingSession, levelsCh <-chan float32) {
	defer close(rec.levelsDone)

	levels := make([]float32, 0, maxWaveformLevels)
	ticker := time.NewTicker(levelPublishInterval)
	defer ticker.Stop()

	dirty := false
	lastPublish := time.Time{}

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
		c.snapshot.Capsule = domain.CapsuleState{
			Phase:    domain.CapsuleListening,
			Mode:     rec.mode,
			Levels:   copied,
			Duration: dur,
			Message:  domain.Message{Key: "capsule.listening"},
		}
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
				return
			}
			if lvl < 0 {
				lvl = 0
			} else if lvl > 1 {
				lvl = 1
			}
			if len(levels) >= maxWaveformLevels {
				copy(levels, levels[1:])
				levels[len(levels)-1] = lvl
			} else {
				levels = append(levels, lvl)
			}
			dirty = true
			if lastPublish.IsZero() || c.now().Sub(lastPublish) >= levelPublishInterval {
				publish()
			}
		case <-ticker.C:
			if dirty || c.now().Sub(lastPublish) >= 2*levelPublishInterval {
				publish()
			}
		}
	}
}

func (c *Controller) runDictationPipeline(
	procCtx context.Context,
	procGen uint64,
	mode domain.HotkeyMode,
	target domain.ActiveAppContext,
	buf domain.AudioBuffer,
	settings domain.Settings,
) {
	fail := func(key string) {
		c.mu.Lock()
		if !c.procActive || c.procGen != procGen {
			c.mu.Unlock()
			return
		}
		c.procActive = false
		c.procCancel = nil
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
		c.snapshot.Capsule = domain.CapsuleState{
			Phase:    phase,
			Mode:     mode,
			Duration: buf.Duration,
			Message:  domain.Message{Key: msgKey},
		}
		c.publishLocked()
		return true
	}

	if isCancelled() {
		return
	}

	// 1. Speech-to-text transcription.
	if c.deps.STT == nil {
		fail("capsule.errors.stt_not_configured")
		return
	}
	engine, err := c.deps.STT.Engine(settings.STT.Provider)
	if err != nil {
		fail("capsule.errors.stt_not_configured")
		return
	}

	var dictEntries []domain.DictionaryEntry
	var correctionRules []domain.CorrectionRule
	if c.deps.Store != nil {
		if entries, err := c.deps.Store.ListDictionary(procCtx); err == nil {
			dictEntries = entries
		}
		if rules, err := c.deps.Store.ListCorrections(procCtx); err == nil {
			correctionRules = rules
		}
	}
	if isCancelled() {
		return
	}

	trans, err := engine.Transcribe(procCtx, buf, domain.TranscribeOptions{
		Config:     settings.STT,
		Vocabulary: dictEntries,
	})
	if isCancelled() {
		return
	}
	if err != nil {
		log.Printf("stt transcribe failed (provider=%s, duration=%s, samples=%d): %v", settings.STT.Provider, buf.Duration, len(buf.Samples), err)
		fail(mapSTTErrorKey(err))
		return
	}
	if strings.TrimSpace(trans.Text) == "" {
		fail("capsule.errors.stt_no_speech_detected")
		return
	}

	// 2. Apply dictionary phrase corrections.
	rawText := trans.Text
	processedText := dictionary.ApplyCorrections(rawText, correctionRules)

	// 3. Optional translation or AI polish.
	var llmProvider, sceneID, sceneName string
	llmConfigured := c.deps.LLM != nil && strings.TrimSpace(settings.LLM.BaseURL) != "" && strings.TrimSpace(settings.LLM.Model) != ""

	if mode == domain.HotkeyTranslate {
		if !llmConfigured {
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
		if !setPhase(domain.CapsulePolishing, "capsule.polishing") {
			return
		}
		translated, err := c.deps.LLM.Translate(procCtx, settings.LLM, domain.TranslateRequest{
			Text:           processedText,
			SourceLanguage: trans.Language,
			TargetLanguage: targetLang,
		})
		if isCancelled() {
			return
		}
		if err != nil {
			log.Printf("llm translate failed (baseUrl=%s, model=%s): %v", settings.LLM.BaseURL, settings.LLM.Model, err)
			fail(mapLLMErrorKey(err))
			return
		}
		processedText = translated
		llmProvider = settings.LLM.Provider
		sceneID = string(domain.SceneTranslation)
		sceneName = "Translation"
	} else if settings.AutoPolish && llmConfigured {
		var sceneList []domain.Scene
		var styleRules []domain.AppStyleRule
		if c.deps.Store != nil {
			if sl, err := c.deps.Store.ListScenes(procCtx); err == nil {
				sceneList = sl
			}
			if rl, err := c.deps.Store.ListAppStyleRules(procCtx); err == nil {
				styleRules = rl
			}
		}
		resolvedScene, extraInst := scenes.Resolve(target, settings.DefaultSceneID, sceneList, styleRules)
		combinedInst := joinInstructions(settings.PolishInstructions, extraInst)

		if !setPhase(domain.CapsulePolishing, "capsule.polishing") {
			return
		}
		polished, err := c.deps.LLM.Polish(procCtx, settings.LLM, domain.PolishRequest{
			Text:         processedText,
			Language:     trans.Language,
			Scene:        resolvedScene,
			App:          target,
			Instructions: combinedInst,
			Vocabulary:   dictEntries,
		})
		if isCancelled() {
			return
		}
		if err != nil {
			log.Printf("llm polish failed (baseUrl=%s, model=%s): %v", settings.LLM.BaseURL, settings.LLM.Model, err)
			fail(mapLLMErrorKey(err))
			return
		}
		processedText = polished
		llmProvider = settings.LLM.Provider
		sceneID = resolvedScene.ID
		sceneName = resolvedScene.Name
	}

	// 4. Text injection.
	outputStatus := domain.OutputSkipped
	outputMessage := domain.Message{Key: "history.outputStatus.skipped"}
	if settings.AutoInject && c.deps.Native != nil {
		if !setPhase(domain.CapsuleInjecting, "capsule.injecting") {
			return
		}
		injRes, err := c.deps.Native.InjectText(procCtx, domain.InjectionRequest{
			Target:           target,
			Text:             processedText,
			Mode:             domain.InjectAtCursor,
			Method:           settings.OutputMethod,
			ProtectClipboard: settings.ProtectClipboard,
		})
		if isCancelled() {
			return
		}
		if err != nil {
			fail(mapOutputErrorKey(err))
			return
		}
		outputStatus = injRes.Status
		outputMessage = injRes.Message
	}

	// 5. Persist history (explicitly omitting target.SelectedText) and prune.
	savedHistory := false
	if c.deps.Store != nil {
		entry := domain.HistoryEntry{
			CreatedAt:     c.now(),
			RawText:       rawText,
			ProcessedText: processedText,
			Language:      trans.Language,
			Duration:      buf.Duration,
			Mode:          mode,
			Provider:      settings.STT.Provider,
			LLMProvider:   llmProvider,
			BundleID:      target.BundleID,
			AppName:       target.AppName,
			SceneID:       sceneID,
			SceneName:     sceneName,
			OutputStatus:  outputStatus,
			OutputMessage: outputMessage,
		}
		if _, err := c.deps.Store.CreateHistory(procCtx, entry); err == nil {
			savedHistory = true
			if pruner, ok := c.deps.Store.(historyPruner); ok && settings.History.Enabled {
				_, _ = pruner.PruneHistory(procCtx, settings.History)
			}
		}
	}

	// 6. Publish CapsuleSuccess and schedule automatic return to CapsuleIdle.
	c.mu.Lock()
	if !c.procActive || c.procGen != procGen {
		c.mu.Unlock()
		return
	}
	c.procActive = false
	c.procCancel = nil
	if savedHistory {
		c.snapshot.LibraryRevision++
	}
	c.resetGen++
	resetGen := c.resetGen
	c.snapshot.Capsule = domain.CapsuleState{
		Phase:    domain.CapsuleSuccess,
		Mode:     mode,
		Duration: buf.Duration,
		Message:  domain.Message{Key: "capsule.success"},
	}
	c.publishLocked()
	c.mu.Unlock()

	c.scheduleIdleReset(resetGen, domain.CapsuleSuccess, c.successResetDelay)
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
		if c.resetGen == resetGen && c.rec == nil && !c.procActive && c.snapshot.Capsule.Phase == phase {
			c.snapshot.Capsule = domain.CapsuleState{
				Phase:   domain.CapsuleIdle,
				Message: domain.Message{Key: "capsule.idle"},
			}
			c.publishLocked()
		}
		c.mu.Unlock()
	}()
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
	default:
		return "capsule.errors.llm_failed"
	}
}

func mapOutputErrorKey(err error) string {
	switch {
	case errors.Is(err, domain.ErrPermissionRequired):
		return "capsule.errors.accessibility_required"
	case errors.Is(err, domain.ErrTargetChanged):
		return "errors.target_changed"
	default:
		return "capsule.errors.output_failed"
	}
}
