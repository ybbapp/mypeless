package pipeline

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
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
	var samePreferred, sameFallback, otherPreferred, otherFallback []string
	chatApp := scenes.Classify(domain.ActiveAppContext{BundleID: app.BundleID, AppName: app.AppName}) == domain.SceneSocialReply
	for _, entry := range page.Entries {
		text := strings.TrimSpace(entry.ProcessedText)
		if entry.Mode == domain.HotkeyTranslate || (entry.SceneID != "" && entry.SceneID != string(domain.SceneSocialReply) && entry.SceneID != string(domain.ScenePolish)) || text == "" || codeLike.MatchString(text) {
			continue
		}
		if !isCleanStyleExample(entry, text) {
			continue
		}
		preferred := isPreferredStyleExample(text)
		sameApp := app.BundleID != "" && entry.BundleID == app.BundleID || app.AppName != "" && strings.EqualFold(entry.AppName, app.AppName)
		if sameApp && (chatApp || entry.SceneID == string(domain.SceneSocialReply)) {
			if preferred {
				samePreferred = append(samePreferred, text)
			} else {
				sameFallback = append(sameFallback, text)
			}
		} else if entry.SceneID == string(domain.SceneSocialReply) || scenes.Classify(domain.ActiveAppContext{AppName: entry.AppName, BundleID: entry.BundleID}) == domain.SceneSocialReply {
			if preferred {
				otherPreferred = append(otherPreferred, text)
			} else {
				otherFallback = append(otherFallback, text)
			}
		}
	}
	var examples []string
	seen := map[string]bool{}
	remaining := 300
	candidates := make([]string, 0, len(samePreferred)+len(sameFallback)+len(otherPreferred)+len(otherFallback))
	candidates = append(candidates, samePreferred...)
	candidates = append(candidates, sameFallback...)
	candidates = append(candidates, otherPreferred...)
	candidates = append(candidates, otherFallback...)
	for _, text := range candidates {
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

var fillerOnlyStyleExamples = map[string]bool{
	"嗯": true, "嗯嗯": true, "啊": true, "啊啊": true,
	"呃": true, "呃呃": true, "哦": true, "哦哦": true,
	"那个": true, "就是": true, "然后": true,
}

var repeatedFillerStutters = []string{
	"那个那个", "就是就是", "这个这个", "然后然后",
	"其实其实", "因为因为", "所以所以", "但是但是",
	"而且而且", "或者或者", "如果如果", "不是不是",
}

func isCleanStyleExample(entry domain.HistoryEntry, text string) bool {
	if entry.PolishStatus == domain.PolishFailed || entry.PolishStatus == domain.PolishSkipped || entry.OutputStatus == domain.OutputFailed {
		return false
	}
	runeLen := utf8.RuneCountInString(text)
	if runeLen < 2 || runeLen > 100 {
		return false
	}
	meaningful := 0
	hanCount := 0
	uniqHan := make(map[rune]struct{}, runeLen)
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			meaningful++
		}
		if unicode.Is(unicode.Han, r) {
			hanCount++
			uniqHan[r] = struct{}{}
		}
	}
	if meaningful == 0 {
		return false
	}
	core := strings.TrimFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r)
	})
	if core == "" || fillerOnlyStyleExamples[core] {
		return false
	}
	if hasUnpunctuatedRunOn(text) {
		return false
	}
	if hasRepeatedSeamOrStutter(text) {
		return false
	}
	// Check low unique-character ratio on Han text only; Latin alphabets have
	// only 26 letters so normal English sentences legitimately fall below 0.45.
	if hanCount >= 16 && float64(len(uniqHan))/float64(hanCount) < 0.45 {
		return false
	}
	if raw := strings.TrimSpace(entry.RawText); raw != "" {
		rawRunes := utf8.RuneCountInString(raw)
		if rawRunes >= 10 && runeLen >= rawRunes*2 {
			return false
		}
		if runeLen >= 12 && countClausePunct(text) == 0 && countClauseSeparators(raw) >= 2 {
			return false
		}
	}
	return true
}

func isPreferredStyleExample(text string) bool {
	return utf8.RuneCountInString(text) < 12 || countClausePunct(text) > 0
}

func isClausePunct(r rune) bool {
	switch r {
	case '，', '。', '？', '！', '；', '：', ',', '.', '?', '!', ';', ':':
		return true
	default:
		return false
	}
}

func countClausePunct(text string) int {
	n := 0
	for _, r := range text {
		if isClausePunct(r) {
			n++
		}
	}
	return n
}

func countClauseSeparators(text string) int {
	n := 0
	prevSep := false
	for _, r := range text {
		sep := isClausePunct(r) || r == '\n' || r == '\r'
		if sep && !prevSep {
			n++
		}
		prevSep = sep
	}
	return n
}

func hasUnpunctuatedRunOn(text string) bool {
	spanNonSpace := 0
	spanHan := 0
	spanWords := 0
	inWord := false
	flush := func() bool {
		if spanHan >= 30 || (spanHan >= 15 && spanNonSpace >= 30) || spanWords >= 14 {
			return true
		}
		spanNonSpace = 0
		spanHan = 0
		spanWords = 0
		inWord = false
		return false
	}
	for _, r := range text {
		if isClausePunct(r) || r == '\n' {
			if flush() {
				return true
			}
			continue
		}
		if unicode.IsSpace(r) {
			inWord = false
			continue
		}
		spanNonSpace++
		if unicode.Is(unicode.Han, r) {
			spanHan++
			inWord = false
		} else if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if !inWord {
				spanWords++
				inWord = true
			}
		}
	}
	return flush()
}

func hasRepeatedSeamOrStutter(text string) bool {
	for _, stutter := range repeatedFillerStutters {
		if strings.Contains(text, stutter) {
			return true
		}
	}
	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		maxK := min(8, (len(runes)-i)/2)
		for k := 3; k <= maxK; k++ {
			match := true
			hasHan := false
			for j := 0; j < k; j++ {
				if runes[i+j] != runes[i+k+j] {
					match = false
					break
				}
				if unicode.Is(unicode.Han, runes[i+j]) {
					hasHan = true
				}
			}
			if match && hasHan {
				return true
			}
		}
	}
	return false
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

const polishGlossaryLimit = 560

type resolvedPolish struct {
	scene              domain.Scene
	instructions       string
	globalInstructions string
	glossary           string
	vocab              domain.Vocabulary
	staticSceneRules   []domain.PolishSceneRule
	activeRuleID       string
	activeRuleOverflow string
	ignoreGlobal       bool
}

func (c *Controller) promptGlossary() string {
	return StaticPolishGlossary(c.deps.Vocabulary)
}

func (c *Controller) recallGlossary(rawText string) string {
	return RecallPolishGlossary(c.deps.Vocabulary, rawText)
}

func (c *Controller) withGlossary(instructions string) string {
	if glossary := c.promptGlossary(); glossary != "" {
		return joinInstructions(instructions, glossary)
	}
	return instructions
}

func (c *Controller) resolvePolishStructured(ctx context.Context, target domain.ActiveAppContext, settings domain.Settings) resolvedPolish {
	var sceneList []domain.Scene
	var styleRules []domain.AppStyleRule
	if c.deps.Store != nil {
		sceneList, _ = c.deps.Store.ListScenes(ctx)
		styleRules, _ = c.deps.Store.ListAppStyleRules(ctx)
	}

	var out resolvedPolish
	if c.deps.Profile != nil {
		res := c.deps.Profile.ResolvePolishStructured(target, settings.DefaultSceneID, sceneList, styleRules, settings.ContextAdaptation)
		out.scene = res.Scene
		out.staticSceneRules = append(out.staticSceneRules, res.StaticRules...)
		out.activeRuleID = res.ActiveRuleID
		out.activeRuleOverflow = strings.TrimSpace(res.Extra)
		out.ignoreGlobal = res.IgnoreGlobal
		out.globalInstructions = strings.TrimSpace(res.Global)
		if out.globalInstructions == "" {
			out.globalInstructions = strings.TrimSpace(settings.PolishInstructions)
		}
		out.instructions = res.Instructions
		if res.Source == "" {
			out.instructions = joinInstructions(settings.PolishInstructions, out.instructions)
		}
	} else {
		scene, extra := scenes.Resolve(target, settings.DefaultSceneID, sceneList, styleRules, settings.ContextAdaptation)
		out.scene = scene
		out.globalInstructions = strings.TrimSpace(settings.PolishInstructions)
		out.activeRuleOverflow = strings.TrimSpace(extra)
		out.instructions = joinInstructions(settings.PolishInstructions, extra)
	}

	// Include custom non-builtin scenes and enabled DB app style rules in Tier 1
	// so switching across apps or custom scenes keeps the system prompt prefix stable.
	for _, s := range sceneList {
		if s.Builtin || strings.TrimSpace(s.ID) == "" || strings.TrimSpace(s.Prompt) == "" {
			continue
		}
		out.staticSceneRules = append(out.staticSceneRules, domain.PolishSceneRule{
			ID:            "scene:" + strings.TrimSpace(s.ID),
			SceneID:       strings.TrimSpace(s.ID),
			Body:          strings.TrimSpace(s.Prompt),
			InheritGlobal: true,
		})
	}
	for _, r := range styleRules {
		body := strings.TrimSpace(r.Instructions)
		if !r.Enabled || body == "" {
			continue
		}
		ruleID := fmt.Sprintf("apprule:%d", r.ID)
		out.staticSceneRules = append(out.staticSceneRules, domain.PolishSceneRule{
			ID:            ruleID,
			SceneID:       strings.TrimSpace(r.SceneID),
			Body:          body,
			InheritGlobal: true,
		})
		if out.activeRuleID == "" && out.activeRuleOverflow != "" && out.activeRuleOverflow == body {
			out.activeRuleID = ruleID
			out.activeRuleOverflow = ""
		}
	}

	if out.ignoreGlobal {
		out.globalInstructions = ""
	}
	out.vocab = c.deps.Vocabulary
	out.glossary = c.promptGlossary()
	if out.glossary != "" {
		out.instructions = joinInstructions(out.instructions, out.glossary)
	}
	return out
}

func (r resolvedPolish) activeInstructions() domain.PolishRequest {
	return domain.PolishRequest{
		Scene:              r.scene,
		Instructions:       r.instructions,
		GlobalInstructions: r.globalInstructions,
		Glossary:           r.glossary,
		StaticSceneRules:   r.staticSceneRules,
		ActiveRuleID:       r.activeRuleID,
		ActiveRuleOverflow: r.activeRuleOverflow,
		IgnoreGlobal:       r.ignoreGlobal,
		StructuredPrompt:   true,
	}
}

func (r resolvedPolish) polishRequest(text, language string, target domain.ActiveAppContext) domain.PolishRequest {
	req := r.activeInstructions()
	req.Text, req.Language, req.App = text, language, target
	if r.vocab != nil {
		staticCore, dynamicExtra := SplitPolishGlossary(r.vocab, text)
		req.Glossary = staticCore
		req.RecalledGlossary = dynamicExtra
	}
	sys, _ := scenes.BuildPolishPrompt(req)
	req.PromptCacheKey = scenes.PromptCacheKey(sys)
	return req
}

func (r resolvedPolish) livePolishRequest(prevDraft, delta, replace, language string, target domain.ActiveAppContext) domain.LivePolishRequest {
	req := domain.LivePolishRequest{
		PrevDraft:          prevDraft,
		Delta:              delta,
		Replace:            replace,
		Language:           language,
		Instructions:       r.instructions,
		Scene:              r.scene,
		App:                target,
		GlobalInstructions: r.globalInstructions,
		Glossary:           r.glossary,
		StaticSceneRules:   r.staticSceneRules,
		ActiveRuleID:       r.activeRuleID,
		ActiveRuleOverflow: r.activeRuleOverflow,
		IgnoreGlobal:       r.ignoreGlobal,
		StructuredPrompt:   true,
	}
	sys, _ := scenes.BuildLivePolishPrompt(req)
	req.PromptCacheKey = scenes.PromptCacheKey(sys)
	return req
}

func isFullASRReplayToken(text string) bool {
	return strings.TrimSpace(text) == domain.FullASRReplayToken
}

type replayTokenFilter struct {
	forward func(string)
	decided bool
	buf     strings.Builder
}

func (f *replayTokenFilter) Push(delta string) {
	if delta == "" {
		return
	}
	if f.decided {
		f.forward(delta)
		return
	}
	f.buf.WriteString(delta)
	cur := f.buf.String()
	trimmedLeft := strings.TrimLeftFunc(cur, unicode.IsSpace)
	if trimmedLeft == "" {
		if len(cur) > 8 {
			f.flush()
		}
		return
	}
	if trimmedLeft[0] != '[' {
		f.flush()
		return
	}
	if strings.HasPrefix(domain.FullASRReplayToken, trimmedLeft) {
		return
	}
	if strings.HasPrefix(trimmedLeft, domain.FullASRReplayToken) {
		rest := trimmedLeft[len(domain.FullASRReplayToken):]
		if strings.TrimSpace(rest) == "" && len(cur) <= len(domain.FullASRReplayToken)+16 {
			return
		}
	}
	f.flush()
}

func (f *replayTokenFilter) flush() {
	f.decided = true
	if f.buf.Len() > 0 {
		out := f.buf.String()
		f.buf.Reset()
		f.forward(out)
	}
}

func (f *replayTokenFilter) Finish(finalText string) {
	if f.decided || f.buf.Len() == 0 {
		return
	}
	if isFullASRReplayToken(finalText) {
		f.buf.Reset()
		f.decided = true
		return
	}
	f.flush()
}

func (c *Controller) polishDictation(ctx context.Context, procGen uint64, config domain.LLMConfig, req domain.PolishRequest) (string, bool, error) {
	return c.polishDictationWithSuppress(ctx, procGen, config, req, req.CanRequestFullASR)
}

func (c *Controller) polishDictationWithSuppress(ctx context.Context, procGen uint64, config domain.LLMConfig, req domain.PolishRequest, suppressReplayToken bool) (string, bool, error) {
	if !req.StructuredPrompt {
		req.Instructions = c.withGlossary(req.Instructions)
	}
	call := func(r domain.PolishRequest) (string, bool, error) {
		return c.runDictationAI(ctx, procGen, config, true, suppressReplayToken, func(ctx context.Context, config domain.LLMConfig, onDelta func(string)) (string, error) {
			if streaming, ok := c.deps.LLM.(domain.StreamingLLMClient); ok {
				if suppressReplayToken {
					filter := &replayTokenFilter{forward: onDelta}
					out, err := streaming.PolishStream(ctx, config, r, filter.Push)
					if err == nil {
						filter.Finish(out)
					}
					return out, err
				}
				return streaming.PolishStream(ctx, config, r, onDelta)
			}
			return c.deps.LLM.Polish(ctx, config, r)
		})
	}
	out, skipped, err := call(req)
	if len(req.Images) > 0 && !skipped && err != nil && IsImageUnsupportedError(err) {
		textOnly := req
		textOnly.Images = nil
		return call(textOnly)
	}
	return out, skipped, err
}

func (c *Controller) hasRunnableLLM(config domain.LLMConfig) bool {
	if strings.TrimSpace(config.Model) != "" {
		return true
	}
	for _, cand := range config.Candidates() {
		if cand.IsCodex() {
			if c.deps.CodexAvailable == nil || c.deps.CodexAvailable() {
				return true
			}
			continue
		}
		if strings.TrimSpace(cand.Model) != "" || strings.TrimSpace(cand.CachedModel) != "" {
			return true
		}
	}
	return false
}

func (c *Controller) activeLLMCandidate(config domain.LLMConfig) domain.LLMConfig {
	candidates := config.Candidates()
	if len(candidates) == 0 {
		return config
	}
	candRunnable := func(cand domain.LLMConfig) bool {
		if cand.IsCodex() {
			return c.deps.CodexAvailable == nil || c.deps.CodexAvailable()
		}
		return effectiveLLMModel(cand) != ""
	}
	cooldowns := c.ModelCooldowns()
	if len(cooldowns) > 0 {
		cooling := make(map[string]time.Time, len(cooldowns))
		for _, cd := range cooldowns {
			cooling[cd.Key] = cd.Until
		}
		for _, cand := range candidates {
			if _, busy := cooling[cand.CanonicalKey()]; !busy {
				if candRunnable(cand) {
					return cand
				}
			}
		}
		// All candidates are cooling down; mirror RouterClient by picking the
		// soonest-expiring runnable candidate.
		var best domain.LLMConfig
		var bestUntil time.Time
		found := false
		for _, cand := range candidates {
			if !candRunnable(cand) {
				continue
			}
			until := cooling[cand.CanonicalKey()]
			if !found || until.Before(bestUntil) {
				best = cand
				bestUntil = until
				found = true
			}
		}
		if found {
			return best
		}
	}
	if candRunnable(config) {
		return config
	}
	for _, cand := range candidates {
		if candRunnable(cand) {
			return cand
		}
	}
	return candidates[0]
}

func (c *Controller) activeDisplayModel(config domain.LLMConfig) string {
	cand := c.activeLLMCandidate(config)
	if cand.IsCodex() {
		if m := strings.TrimSpace(cand.Model); m != "" && !strings.EqualFold(m, string(domain.LLMCodex)) {
			return m
		}
		return string(domain.LLMCodex)
	}
	if m := effectiveLLMModel(cand); m != "" {
		return m
	}
	return ""
}

func (c *Controller) runDictationAI(ctx context.Context, procGen uint64, config domain.LLMConfig, skippable bool, suppressReplayToken bool, request func(context.Context, domain.LLMConfig, func(string)) (string, error)) (text string, skipped bool, err error) {
	if err = c.checkEndpoints(ctx, domain.Settings{LLM: config}); err != nil {
		return "", false, err
	}
	config = c.resolveLLM(ctx, config)
	if !c.hasRunnableLLM(config) {
		return "", false, errNoDictationModel
	}
	activeCand := c.activeLLMCandidate(config)
	displayModel := c.activeDisplayModel(config)
	if !activeCand.IsCodex() && strings.TrimSpace(activeCand.Model) == "" {
		activeCand.Model = effectiveLLMModel(activeCand)
	}
	stageDetail := llmStageDetail(activeCand, "")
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
			if skipped || err != nil || (suppressReplayToken && isFullASRReplayToken(text)) {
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
	c.snapshot.Capsule.AIModel = displayModel
	c.setCapsuleStageLocked(domain.StageAIWaiting, stageDetail)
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
	enteredStreaming := false
	if c.snapshot.Capsule.Stage == domain.StageAIWaiting {
		c.setCapsuleStageLocked(domain.StageAIStreaming, c.snapshot.Capsule.StageDetail)
		enteredStreaming = true
	}
	if attempt.timer != nil {
		if enteredStreaming {
			attempt.timer.Stop()
			attempt.timer = nil
			publish()
		}
		return
	}
	if delay := interval - time.Since(attempt.last); delay > 0 && !enteredStreaming {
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

// recordingPolishSnapshot is immutable once done is closed.
type recordingPolishSnapshot struct {
	done     chan struct{}
	resolved resolvedPolish
	examples []string
	ready    bool
}

func (c *Controller) preloadRecordingPolish(target domain.ActiveAppContext, settings domain.Settings, mode domain.HotkeyMode) *recordingPolishSnapshot {
	if mode != domain.HotkeyPTT || !settings.AutoPolish || c.deps.LLM == nil {
		return nil
	}
	snapshot := &recordingPolishSnapshot{done: make(chan struct{})}
	c.workersWg.Go(func() {
		defer close(snapshot.done)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		snapshot.resolved = c.resolvePolishStructured(ctx, target, settings)
		if settings.ContextAdaptation && snapshot.resolved.scene.Kind == domain.SceneSocialReply {
			snapshot.examples = c.styleExamples(ctx, target)
		}
		snapshot.ready = ctx.Err() == nil
	})
	return snapshot
}

func (rec *recordingSession) preloadedPolish(ctx context.Context) *recordingPolishSnapshot {
	if snapshot := rec.polishSnapshot; snapshot != nil {
		select {
		case <-ctx.Done():
		case <-snapshot.done:
			if snapshot.ready {
				return snapshot
			}
		}
	}
	return nil
}

func (rec *recordingSession) recordingPolish(ctx context.Context, c *Controller) resolvedPolish {
	if snapshot := rec.preloadedPolish(ctx); snapshot != nil {
		return snapshot.resolved
	}
	return c.resolvePolishStructured(ctx, rec.target, rec.settings)
}

func (rec *recordingSession) recordingStyleExamples(ctx context.Context, c *Controller) []string {
	if snapshot := rec.preloadedPolish(ctx); snapshot != nil {
		return snapshot.examples
	}
	return c.styleExamples(ctx, rec.target)
}
