package pipeline

import (
	"context"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
)

type livePolish struct {
	wake              chan struct{}
	appliedRaw, draft string
	seq               uint64
}

func (live *livePolish) notify() {
	select {
	case live.wake <- struct{}{}:
	default:
	}
}

const livePunctuation = "，。！？；：、,.!?;:~…"

func liveBoundary(char rune) bool {
	return unicode.IsSpace(char) || strings.ContainsRune(livePunctuation, char)
}

func trimTrailingPunct(text string) string {
	return strings.TrimRightFunc(text, liveBoundary)
}

func splitAfterPrefix(full, prefix string) (string, bool) {
	if rest, matched := strings.CutPrefix(full, prefix); matched {
		return rest, true
	}
	core := trimTrailingPunct(prefix)
	if rest, matched := strings.CutPrefix(full, core); core != "" && matched {
		return strings.TrimLeftFunc(rest, liveBoundary), true
	}
	return "", false
}

func (live *livePolish) tails(full string) (delta, display string, keep bool) {
	if rest, matched := splitAfterPrefix(full, live.appliedRaw); matched {
		return rest, rest, true
	}
	core, current := []rune(trimTrailingPunct(live.appliedRaw)), []rune(full)
	common := 0
	for common < min(len(core), len(current)) && core[common] == current[common] {
		common++
	}
	if live.draft == "" || len(core) == 0 || common*2 < len(core) {
		return full, full, false
	}
	if utf8.RuneCountInString(trimTrailingPunct(full)) <= len(core) {
		return "", "", true
	}
	display = string(current[len(core):])
	if common*5 >= len(core)*3 {
		return string(current[common:]), display, true
	}
	return display, display, true
}

func (c *Controller) startLivePolish(ctx context.Context, rec *recordingSession) {
	client, ok := c.deps.LLM.(domain.LivePolishClient)
	if !ok || rec.mode != domain.HotkeyPTT || !rec.settings.AutoPolish || !llmConfigured(rec.settings.LLM) {
		return
	}
	rec.live = &livePolish{wake: make(chan struct{}, 1)}
	c.workersWg.Add(1)
	go c.runLivePolish(ctx, rec, client)
}

func (c *Controller) runLivePolish(ctx context.Context, rec *recordingSession, client domain.LivePolishClient) {
	defer c.workersWg.Done()
	live := rec.live
	var last time.Time
	var retry <-chan time.Time
	var attempted string
	for {
		select {
		case <-ctx.Done():
			return
		case <-live.wake:
		case <-retry:
		}
		retry = nil
		c.mu.Lock()
		if c.rec != rec || rec.stopping || ctx.Err() != nil {
			c.mu.Unlock()
			return
		}
		raw := rec.partial.Text
		delta, _, _ := live.tails(raw)
		req := domain.LivePolishRequest{PrevDraft: live.draft, Delta: delta, Language: rec.partial.Language, Instructions: rec.settings.PolishInstructions}
		paused := c.now().Sub(rec.lastSpeechAt)
		config := rec.settings.LLM
		c.mu.Unlock()
		if raw == attempted || req.Delta == "" {
			continue
		}
		interval := 850 * time.Millisecond
		if correctionSignal(req.Delta) {
			interval = 350 * time.Millisecond
		} else if count := meaningfulCount(req.Delta); count < 6 {
			if req.PrevDraft != "" || count < 2 {
				continue
			}
			if remaining := 550*time.Millisecond - paused; remaining > 0 {
				retry = time.After(remaining)
				continue
			}
		}
		if remaining := interval - time.Since(last); remaining > 0 {
			retry = time.After(remaining)
			continue
		}
		if c.liveBudgetReached(ctx, rec) || c.checkEndpoints(ctx, domain.Settings{LLM: config}) != nil {
			continue
		}
		config = c.resolveLLM(ctx, config)
		if ctx.Err() != nil {
			return
		}
		last, attempted = time.Now(), raw
		text, err := client.PolishLiveDelta(c.observeUsage(ctx, rec, domain.UsageFeatureLivePolish), config, req)
		text = strings.TrimSpace(text)
		if err != nil || !validLiveDraft(req, text) {
			continue
		}
		baseline := req.PrevDraft
		if baseline == "" {
			baseline, _ = correctionBaseline(req.Delta)
		}
		oldSpan, newSpan, revised := detectLiveRevision(baseline, text, req.Delta)
		c.mu.Lock()
		rest, stillMatches := splitAfterPrefix(rec.partial.Text, raw)
		if c.rec == rec && !rec.stopping && ctx.Err() == nil && live.draft == req.PrevDraft && stillMatches {
			live.appliedRaw, live.draft = raw, text
			if revised {
				live.seq++
				c.snapshot.Capsule.LiveRevision = &domain.LiveRevision{Revision: live.seq, OldText: oldSpan, NewText: newSpan}
			}
			c.applyPartialLocked(rec)
			c.publishLocked()
			if rest != "" {
				live.notify()
			}
		}
		c.mu.Unlock()
	}
}

func correctionSignal(delta string) bool {
	_, found := correctionBaseline(delta)
	return found
}

func correctionBaseline(delta string) (string, bool) {
	lower := strings.ToLower(delta)
	first := len(lower)
	for _, cue := range []string{
		"不对", "不是", "改成", "改到", "改回", "改为", "改一下", "换成", "换到", "算了", "重说", "重新说", "错了",
		"其实是", "应该是", "还是用", "还是改", "不用了", "不要了", "去掉", "删掉", "把前面", "上一句", "我意思是", "我的意思是",
		"rather", "actually", "scratch that", "change to", "change it", "make it", "instead", "wait no",
	} {
		if index := strings.Index(lower, cue); index >= 0 && index < first {
			first = index
		}
	}
	if first == len(lower) {
		return "", false
	}
	return trimTrailingPunct(string([]rune(delta)[:utf8.RuneCountInString(lower[:first])])), true
}

func meaningfulCount(text string) int {
	count := 0
	for _, char := range text {
		if unicode.IsLetter(char) || unicode.IsNumber(char) {
			count++
		}
	}
	return count
}

func truncatedDraft(prev, next, delta string) bool {
	return 3*utf8.RuneCountInString(next) < utf8.RuneCountInString(prev) && !strings.Contains(delta, "重说") && !strings.Contains(strings.ToLower(delta), "scratch that")
}

func validLiveDraft(req domain.LivePolishRequest, next string) bool {
	if meaningfulCount(next) == 0 || next == req.PrevDraft || truncatedDraft(req.PrevDraft, next, req.Delta) {
		return false
	}
	if req.PrevDraft == "" {
		if baseline, found := correctionBaseline(req.Delta); found && meaningfulCount(baseline) > 0 {
			return !truncatedDraft(baseline, next, req.Delta) && !correctionSignal(next)
		}
		return !truncatedDraft(req.Delta, next, req.Delta)
	}
	if correctionSignal(req.Delta) {
		return !correctionSignal(strings.TrimPrefix(next, req.PrevDraft))
	}
	_, matched := splitAfterPrefix(next, req.PrevDraft)
	return matched
}

func liveWord(char rune) bool {
	return char < 128 && (unicode.IsLetter(char) || unicode.IsDigit(char) || strings.ContainsRune("._-", char))
}

func liveNumber(char rune) bool {
	return unicode.IsDigit(char) || strings.ContainsRune("零一二两三四五六七八九十百千万亿", char)
}

func revisionSpan(text []rune, start, end int) string {
	for start > 0 && (liveWord(text[start]) && liveWord(text[start-1]) || liveNumber(text[start]) && liveNumber(text[start-1])) {
		start--
	}
	for end < len(text) && (liveWord(text[end-1]) && liveWord(text[end]) || liveNumber(text[end-1]) && liveNumber(text[end])) {
		end++
	}
	if end < len(text) && liveNumber(text[end-1]) && strings.ContainsRune("点分块元个次天时秒年月日", text[end]) {
		end++
	}
	return strings.TrimSpace(string(text[start:min(end, start+18)]))
}

func detectLiveRevision(prevDraft, nextDraft, rawDelta string) (string, string, bool) {
	prev, next := []rune(trimTrailingPunct(prevDraft)), []rune(trimTrailingPunct(nextDraft))
	if !correctionSignal(rawDelta) || truncatedDraft(prevDraft, nextDraft, rawDelta) {
		return "", "", false
	}
	start := 0
	for start < min(len(prev), len(next)) && prev[start] == next[start] {
		start++
	}
	oldEnd, newEnd := len(prev), len(next)
	for oldEnd > start && newEnd > start && prev[oldEnd-1] == next[newEnd-1] {
		oldEnd--
		newEnd--
	}
	if meaningfulCount(string(prev[start:oldEnd])) == 0 || meaningfulCount(string(next[start:newEnd])) == 0 {
		return "", "", false
	}
	oldSpan, newSpan := revisionSpan(prev, start, oldEnd), revisionSpan(next, start, newEnd)
	if oldSpan == newSpan {
		return "", "", false
	}
	return oldSpan, newSpan, true
}
