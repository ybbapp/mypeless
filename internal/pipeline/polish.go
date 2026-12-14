package pipeline

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
)

var polishEnglishDisfluencies = [][]string{
	{"um"}, {"uh"}, {"er"}, {"erm"}, {"hmm"},
	{"you", "know"}, {"i", "mean"}, {"wait", "no"}, {"actually", "no"},
	{"sorry", "no"}, {"never", "mind"},
}

const polishCJK = `\p{Han}\p{Hiragana}\p{Katakana}\p{Hangul}`
const polishWordPart = `(?:[^\P{L}` + polishCJK + `]|[\p{N}\p{M}_])+`

var polishWords = regexp.MustCompile(`[` + polishCJK + `]|` + polishWordPart + `(?:['’]` + polishWordPart + `)*`)
var pausedChineseFiller = regexp.MustCompile(`(?:那个|不是|啊)[\s\p{Z}\p{P}]+[\p{L}\p{N}]`)
var initialChineseFiller = regexp.MustCompile(`^(?:啊|不是|那个(?:$|[我你您他她咱]))`)

func shouldFastPathPolish(rawText string, mode domain.HotkeyMode, scene domain.Scene, instructions string, settings domain.Settings, target domain.ActiveAppContext) bool {
	if settings.DisablePolishFastPath || mode == domain.HotkeyTranslate || scene.Kind != domain.ScenePolish ||
		strings.TrimSpace(instructions) != "" || (settings.UseSelectedText && strings.TrimSpace(target.SelectedText) != "") ||
		strings.ContainsAny(rawText, "\r\n\v\f\u0085\u2028\u2029") {
		return false
	}
	text := strings.TrimSpace(rawText)
	if utf8.RuneCountInString(text) > 64 {
		return false
	}
	if last, size := utf8.DecodeLastRuneInString(text); strings.ContainsRune("。！？.!?", last) {
		text = text[:len(text)-size]
	}
	chars := []rune(text)
	if len(chars) == 0 {
		return false
	}
	for _, marker := range []string{"嗯", "呃", "就是说", "怎么说呢", "然后呢", "不对", "重来", "我的意思是", "等等", "啊啊"} {
		if strings.Contains(text, marker) {
			return false
		}
	}
	if initialChineseFiller.MatchString(strings.TrimLeftFunc(text, unicode.IsPunct)) || pausedChineseFiller.MatchString(text) {
		return false
	}
	cjkCount := 0
	commaCount := 0
	for index, char := range chars {
		switch char {
		case '。', '！', '？', '!', '?', '；', ';', '…':
			return false
		case '.':
			if index == 0 || index+1 == len(chars) || !unicode.IsDigit(chars[index-1]) || !unicode.IsDigit(chars[index+1]) {
				return false
			}
		case ',', '，':
			commaCount++
		}
		if !isPolishCJK(char) {
			continue
		}
		cjkCount++
		for size := 2; size <= 4 && index+2*size <= len(chars); size++ {
			phrase := chars[index : index+size]
			if !slices.ContainsFunc(phrase, func(char rune) bool { return !isPolishCJK(char) }) &&
				slices.Equal(phrase, chars[index+size:index+2*size]) {
				return false
			}
		}
	}
	words := polishWords.FindAllString(strings.ToLower(text), -1)
	wordCount := 0
	for index, word := range words {
		first, _ := utf8.DecodeRuneInString(word)
		if isPolishCJK(first) || !strings.ContainsFunc(word, unicode.IsLetter) {
			continue
		}
		wordCount++
		if index > 0 && word == words[index-1] {
			return false
		}
		for _, marker := range polishEnglishDisfluencies {
			if index+len(marker) <= len(words) && slices.Equal(marker, words[index:index+len(marker)]) {
				return false
			}
		}
	}
	if !strings.ContainsFunc(text, func(char rune) bool { return unicode.IsLetter(char) || unicode.IsNumber(char) }) {
		return false
	}
	if wordCount <= 3 && len(chars) <= 24 && cjkCount <= 8 && commaCount <= 2 {
		return true
	}
	return cjkCount <= 28 && wordCount <= 16 && commaCount <= 1
}

func isPolishCJK(char rune) bool {
	return unicode.In(char, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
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
