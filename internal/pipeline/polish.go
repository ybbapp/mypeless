package pipeline

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/scenes"
)

const revisionMarkers = `不对|错了|算了|不是|改成|改为|换成|不用了?|去掉|取消|重新说|其实|反而|补充|加上|删掉|前面那个不算|刚才说的|\b(?:wait|actually|instead|scratch that|never mind|correction|change that to|replace|add to that)\b`

var revision = regexp.MustCompile(`(?i)` + revisionMarkers)
var followUp = regexp.MustCompile(`(?i)^(?:` + revisionMarkers + `)`)
var codeLike = regexp.MustCompile("[`{}<>;\\n]|://|:=|=>|==|\\b(func|const|import|return|class|sudo|git)\\b")

type recentDictation struct {
	appName, bundleID, windowTitle, text string
	at                                   time.Time
}

func (c *Controller) recentContext(app domain.ActiveAppContext, text string) string {
	if app.SelectedText != "" || app.WindowTitle == "" || (app.AppName == "" && app.BundleID == "") || !followUp.MatchString(strings.TrimSpace(text)) {
		return ""
	}
	c.mu.Lock()
	last := c.lastDictation
	c.mu.Unlock()
	age := c.now().Sub(last.at)
	if age < 0 || age > time.Minute || last.appName != app.AppName || last.bundleID != app.BundleID || last.windowTitle != app.WindowTitle {
		return ""
	}
	return last.text
}

func (c *Controller) styleExamples(ctx context.Context, app domain.ActiveAppContext) []string {
	if c.deps.Store == nil {
		return nil
	}
	page, err := c.deps.Store.SearchHistory(ctx, domain.HistoryQuery{Limit: 40})
	if err != nil {
		return nil
	}
	var same, other []string
	chatApp := scenes.Classify(domain.ActiveAppContext{BundleID: app.BundleID, AppName: app.AppName}) == domain.SceneSocialReply
	for _, entry := range page.Entries {
		text := strings.TrimSpace(entry.ProcessedText)
		if entry.Mode == domain.HotkeyTranslate || (entry.SceneID != "" && entry.SceneID != string(domain.SceneSocialReply) && entry.SceneID != string(domain.ScenePolish)) || text == "" || utf8.RuneCountInString(text) > 100 || codeLike.MatchString(text) {
			continue
		}
		sameApp := app.BundleID != "" && entry.BundleID == app.BundleID || app.AppName != "" && strings.EqualFold(entry.AppName, app.AppName)
		if sameApp && (chatApp || entry.SceneID == string(domain.SceneSocialReply)) {
			same = append(same, text)
		} else if entry.SceneID == string(domain.SceneSocialReply) || scenes.Classify(domain.ActiveAppContext{AppName: entry.AppName, BundleID: entry.BundleID}) == domain.SceneSocialReply {
			other = append(other, text)
		}
	}
	var examples []string
	seen := map[string]bool{}
	remaining := 300
	for _, text := range append(same, other...) {
		length := utf8.RuneCountInString(text)
		if seen[text] || length > remaining {
			continue
		}
		seen[text] = true
		examples = append(examples, text)
		remaining -= length + 1
		if len(examples) == 5 {
			break
		}
	}
	return examples
}

func shouldFastPathPolish(rawText string, mode domain.HotkeyMode, scene domain.Scene, instructions string, settings domain.Settings, target domain.ActiveAppContext) bool {
	if settings.DisablePolishFastPath || mode == domain.HotkeyTranslate || scene.Kind != domain.ScenePolish ||
		(settings.UseSelectedText && strings.TrimSpace(target.SelectedText) != "") {
		return false
	}
	text := strings.TrimSpace(rawText)
	if text == "" || revision.MatchString(text) {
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

func (c *Controller) withGlossary(instructions string) string {
	if vocab, ok := c.deps.Vocabulary.(interface{ PromptGlossary(int) string }); ok {
		if glossary := vocab.PromptGlossary(400); glossary != "" {
			return joinInstructions(instructions, glossary)
		}
	}
	return instructions
}

func (c *Controller) polishDictation(ctx context.Context, procGen uint64, config domain.LLMConfig, req domain.PolishRequest) (string, bool, error) {
	req.Instructions = c.withGlossary(req.Instructions)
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
