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
		req := domain.LivePolishRequest{PrevDraft: live.draft, Delta: strings.TrimPrefix(raw, live.appliedRaw), Language: rec.partial.Language, Instructions: rec.settings.PolishInstructions}
		config := rec.settings.LLM
		c.mu.Unlock()
		if raw == attempted || req.Delta == "" {
			continue
		}
		interval := 850 * time.Millisecond
		if correctionSignal(req.Delta) {
			interval = 350 * time.Millisecond
		} else if meaningfulCount(req.Delta) < 6 {
			continue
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
		oldSpan, newSpan, revised := detectLiveRevision(req.PrevDraft, text, req.Delta)
		c.mu.Lock()
		if c.rec == rec && !rec.stopping && ctx.Err() == nil && live.draft == req.PrevDraft && strings.HasPrefix(rec.partial.Text, raw) {
			live.appliedRaw, live.draft = raw, text
			if revised {
				live.seq++
				c.snapshot.Capsule.LiveRevision = &domain.LiveRevision{Revision: live.seq, OldText: oldSpan, NewText: newSpan}
			}
			c.applyPartialLocked(rec)
			c.publishLocked()
		}
		c.mu.Unlock()
	}
}

func correctionSignal(delta string) bool {
	delta = strings.ToLower(delta)
	for _, cue := range []string{"不对", "不是", "改成", "换成", "算了", "重说", "错了", "改为", "rather", "actually", "scratch that", "change to", "instead"} {
		if strings.Contains(delta, cue) {
			return true
		}
	}
	return false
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
		return !truncatedDraft(req.Delta, next, req.Delta)
	}
	if correctionSignal(req.Delta) {
		return !correctionSignal(strings.TrimPrefix(next, req.PrevDraft))
	}
	return strings.HasPrefix(next, req.PrevDraft)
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
	prev, next := []rune(strings.TrimSpace(prevDraft)), []rune(strings.TrimSpace(nextDraft))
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
