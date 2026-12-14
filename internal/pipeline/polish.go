package pipeline

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
)

func shouldFastPathPolish(rawText string, mode domain.HotkeyMode, scene domain.Scene, instructions string, settings domain.Settings, target domain.ActiveAppContext) bool {
	if settings.DisablePolishFastPath || mode == domain.HotkeyTranslate || scene.Kind != domain.ScenePolish ||
		(settings.UseSelectedText && strings.TrimSpace(target.SelectedText) != "") {
		return false
	}
	text := strings.TrimSpace(rawText)
	if text == "" {
		return false
	}
	minChars := settings.EffectivePolishMinChars()
	if minChars <= 0 {
		return false
	}
	return utf8.RuneCountInString(text) < minChars
}

type polishAttempt struct {
	cancel  context.CancelFunc
	skipped bool
	text    strings.Builder
	timer   *time.Timer
	last    time.Time
}

var errNoDictationModel = errors.New("no dictation AI model available")

func (c *Controller) polishDictation(ctx context.Context, procGen uint64, config domain.LLMConfig, req domain.PolishRequest) (string, bool, error) {
	if vocab, ok := c.deps.Vocabulary.(interface{ PromptGlossary(int) string }); ok {
		if glossary := vocab.PromptGlossary(400); glossary != "" {
			req.Instructions = joinInstructions(req.Instructions, glossary)
		}
	}
	return c.runDictationAI(ctx, procGen, config, true, func(ctx context.Context, config domain.LLMConfig, onDelta func(string)) (string, error) {
		if streaming, ok := c.deps.LLM.(domain.StreamingLLMClient); ok {
			return streaming.PolishStream(ctx, config, req, onDelta)
		}
		return c.deps.LLM.Polish(ctx, config, req)
	})
}

func (c *Controller) runDictationAI(ctx context.Context, procGen uint64, config domain.LLMConfig, skippable bool, request func(context.Context, domain.LLMConfig, func(string)) (string, error)) (text string, skipped bool, err error) {
	if err = c.checkEndpoints(ctx, domain.Settings{LLM: config}); err != nil {
		return "", false, err
	}
	config = c.resolveLLM(ctx, config)
	if config.Model == "" {
		return "", false, errNoDictationModel
	}
	polishCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	attempt := &polishAttempt{cancel: cancel}

	c.mu.Lock()
	if !c.procActive || c.procGen != procGen || ctx.Err() != nil {
		c.mu.Unlock()
		return "", false, context.Canceled
	}
	if skippable && c.deps.Hotkeys != nil {
		c.deps.Hotkeys.SetPolishSkipEnabled(true)
	}
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		skipped = attempt.skipped
		c.polish = nil
		if attempt.timer != nil {
			attempt.timer.Stop()
		}
		if skippable && c.deps.Hotkeys != nil {
			c.deps.Hotkeys.SetPolishSkipEnabled(false)
		}
		if c.procActive && c.procGen == procGen {
			c.snapshot.Capsule.CanSkipPolish = false
			if skipped || err != nil {
				c.snapshot.Capsule.PolishedText = ""
			} else {
				c.snapshot.Capsule.PolishedText = text
			}
			c.publishLocked()
		}
	}()
	c.polish = attempt
	c.snapshot.Capsule.Phase = domain.CapsulePolishing
	c.snapshot.Capsule.Message = domain.Message{Key: "capsule.polishing"}
	c.snapshot.Capsule.CanSkipPolish = skippable
	c.snapshot.Capsule.AIModel = config.Model
	c.publishLocked()
	c.mu.Unlock()

	type result struct {
		text string
		err  error
	}
	resultCh := make(chan result, 1)
	c.workersWg.Add(1)
	go func() {
		defer c.workersWg.Done()
		text, err := request(polishCtx, config, func(delta string) {
			c.publishAIDelta(polishCtx, procGen, attempt, delta)
		})
		resultCh <- result{text: text, err: err}
	}()
	select {
	case result := <-resultCh:
		return result.text, false, result.err
	case <-polishCtx.Done():
		return "", false, polishCtx.Err()
	}
}

func (c *Controller) publishAIDelta(ctx context.Context, procGen uint64, attempt *polishAttempt, delta string) {
	const interval = 35 * time.Millisecond
	active := func() bool {
		return ctx.Err() == nil && c.polish == attempt && c.procActive && c.procGen == procGen
	}
	publish := func() {
		attempt.last = time.Now()
		c.snapshot.Capsule.PolishedText = attempt.text.String()
		c.publishLocked()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if delta == "" || !active() {
		return
	}
	attempt.text.WriteString(delta)
	if attempt.timer != nil {
		return
	}
	if delay := interval - time.Since(attempt.last); delay > 0 {
		attempt.timer = time.AfterFunc(delay, func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			attempt.timer = nil
			if active() {
				publish()
			}
		})
	} else {
		publish()
	}
}
