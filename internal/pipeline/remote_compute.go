package pipeline

import (
	"context"
	"log"
	"strings"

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
	return settings.STT.Provider, c.autoPolishEnabled(settings), c.deps.LLM != nil && llmConfigured(settings.LLM)
}

func (c *Controller) autoPolishEnabled(settings domain.Settings) bool {
	return settings.AutoPolish && c.deps.LLM != nil && llmConfigured(settings.LLM)
}

func (c *Controller) RemoteCompute(ctx context.Context, req domain.ComputeRequest) (domain.ComputeResult, error) {
	var result domain.ComputeResult
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return result, context.Canceled
	}
	c.workersWg.Add(1)
	defer c.workersWg.Done()
	settings := cloneSettings(c.snapshot.Settings)
	c.mu.Unlock()
	target := domain.ActiveAppContext{AppName: strings.TrimSpace(req.AppName)}
	if target.AppName == "" {
		target.AppName = "mobile-ime"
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
	entry := domain.HistoryEntry{
		Mode: domain.HotkeyPTT, AppName: target.AppName, BundleID: "mobile-ime",
		OutputStatus: domain.OutputSkipped, OutputMessage: domain.Message{Key: "history.outputStatus.skipped"},
		PolishStatus: domain.PolishNone,
	}
	result.RawText = req.Text
	if req.Audio != nil {
		if c.deps.STT == nil {
			return result, domain.ErrInvalidConfig
		}
		if err := c.checkEndpoints(ctx, domain.Settings{STT: settings.STT}); err != nil {
			return result, err
		}
		engine, err := c.deps.STT.Engine(settings.STT.Provider)
		if err != nil {
			return result, err
		}
		opts := domain.TranscribeOptions{Config: settings.STT}
		if c.deps.Vocabulary != nil {
			opts.ContextualStrings = c.deps.Vocabulary.Hints(target)
		}
		speechCtx, cancel := context.WithTimeout(ctx, stt.TranscriptionTimeout)
		trans, err := engine.Transcribe(speechCtx, *req.Audio, opts)
		cancel()
		if err != nil {
			return result, err
		}
		entry.Language, entry.Duration, entry.Provider = trans.Language, req.Audio.Duration, settings.STT.Provider
		result.RawText, result.STTModel = trans.Text, sttModelName(settings.STT)
		if result.STTModel == "" {
			result.STTModel = engine.Name()
		}
	}
	if strings.TrimSpace(result.RawText) == "" {
		return result, domain.ErrNoSpeech
	}
	result.FinalText = result.RawText
	scene, instructions := c.resolvePolish(ctx, target, settings)
	result.Scene = scene.ID
	rec := &recordingSession{settings: settings, target: target, mode: entry.Mode}
	defer c.finishUsage(rec, 0)
	automatic := c.autoPolishEnabled(settings) && !shouldFastPathPolish(result.RawText, entry.Mode, scene, instructions, settings, target)
	if req.SkipPolish {
		entry.PolishStatus = domain.PolishSkipped
	} else if c.autoPolishEnabled(settings) && !automatic {
		entry.PolishStatus = domain.PolishFastPath
	}
	if req.ExplicitPolish && (c.deps.LLM == nil || !llmConfigured(settings.LLM)) {
		return result, domain.ErrInvalidConfig
	}
	if !req.SkipPolish && (req.ExplicitPolish || automatic) {
		if err := c.checkEndpoints(ctx, domain.Settings{LLM: settings.LLM}); err != nil {
			return result, err
		}
		config := c.resolveLLM(ctx, settings.LLM)
		if config.Model != "" {
			polish := domain.PolishRequest{Text: result.RawText, Language: entry.Language, Scene: scene, App: target, Instructions: c.withGlossary(instructions)}
			if settings.ContextAdaptation && scene.Kind == domain.SceneSocialReply {
				polish.PersonalStyleExamples = c.styleExamples(ctx, target)
			}
			usageCtx := c.observeUsage(ctx, rec, domain.UsageFeaturePolish)
			var text string
			var err error
			if streaming, ok := c.deps.LLM.(domain.StreamingLLMClient); ok && req.OnDelta != nil {
				text, err = streaming.PolishStream(usageCtx, config, polish, req.OnDelta)
			} else {
				text, err = c.deps.LLM.Polish(usageCtx, config, polish)
			}
			if err != nil {
				return result, err
			}
			if strings.TrimSpace(text) != "" {
				result.PolishedText, result.FinalText, result.AIModel = text, text, config.Model
				entry.LLMProvider = config.Provider
				entry.PolishStatus = domain.PolishDone
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if req.ExplicitPolish && result.PolishedText == "" {
		return result, errNoDictationModel
	}
	if result.PolishedText == "" {
		if vocab, ok := c.deps.Vocabulary.(interface{ ApplyCorrections(string) string }); ok {
			result.FinalText = vocab.ApplyCorrections(result.RawText)
		}
	}
	if c.deps.Store != nil {
		entry.CreatedAt, entry.RawText, entry.ProcessedText = c.now(), result.RawText, result.FinalText
		entry.SceneID, entry.SceneName = scene.ID, scene.Name
		saved, err := c.deps.Store.CreateHistory(ctx, entry)
		if err != nil {
			return result, err
		}
		c.finishUsage(rec, saved.ID)
		c.wakeSync()
		if pruner, ok := c.deps.Store.(historyPruner); ok && settings.History.Enabled {
			_, _ = pruner.PruneHistory(ctx, settings.History)
		}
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
	return result, nil
}
