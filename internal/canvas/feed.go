package canvas

import (
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
)

// FeedConfig configures segmentation thresholds for FeedPolicy.
type FeedConfig struct {
	PauseTimeout       time.Duration // 0 uses adaptive 700ms (CJK) / 800ms (Latin) / 750ms default
	PauseTimeoutCJK    time.Duration // default 700ms
	PauseTimeoutLatin  time.Duration // default 800ms
	PunctTimeout       time.Duration // default 250ms
	MaxSegmentDuration time.Duration // default 4500ms
	MaxSegmentRunes    int           // default 45
	MinTailBufferRunes int           // default 8
}

func (c FeedConfig) withDefaults() FeedConfig {
	if c.PauseTimeoutCJK <= 0 {
		c.PauseTimeoutCJK = 700 * time.Millisecond
	}
	if c.PauseTimeoutLatin <= 0 {
		c.PauseTimeoutLatin = 800 * time.Millisecond
	}
	if c.PunctTimeout <= 0 {
		c.PunctTimeout = 250 * time.Millisecond
	}
	if c.MaxSegmentDuration <= 0 {
		c.MaxSegmentDuration = 4500 * time.Millisecond
	}
	if c.MaxSegmentRunes <= 0 {
		c.MaxSegmentRunes = 45
	}
	if c.MinTailBufferRunes <= 0 {
		c.MinTailBufferRunes = 8
	}
	return c
}

// FeedPolicy converts cumulative streaming STT partial transcripts into sealed
// SubtitleDocument segments with frozen-anchor deduplication, pause/punctuation
// sealing, abbreviation protection, and long-clause splitting.
type FeedPolicy struct {
	cfg          FeedConfig
	doc          *SubtitleDocument
	onSeal       func(domain.SubtitleSegment)
	frozenText   string
	frozenRunes  []rune
	liveSegID    string
	liveText     string
	segStartedAt time.Time
	lastChangeAt time.Time
}

// NewFeedPolicy creates a FeedPolicy writing into doc and optionally notifying
// onSeal whenever a segment transitions from listening to draft.
func NewFeedPolicy(doc *SubtitleDocument, cfg FeedConfig, onSeal func(domain.SubtitleSegment)) *FeedPolicy {
	return &FeedPolicy{
		cfg:    cfg.withDefaults(),
		doc:    doc,
		onSeal: onSeal,
	}
}

// Reset clears internal anchor state (call after SubtitleDocument.Reset).
func (f *FeedPolicy) Reset() {
	f.frozenText = ""
	f.frozenRunes = nil
	f.liveSegID = ""
	f.liveText = ""
	f.segStartedAt = time.Time{}
	f.lastChangeAt = time.Time{}
}

// OnPartial processes a cumulative partial transcript from a streaming STT engine.
// Returns any segments sealed immediately by the long-clause safety valve.
func (f *FeedPolicy) OnPartial(fullText string, now time.Time) []domain.SubtitleSegment {
	tail := f.sliceAfterFrozenAnchor(fullText)
	tail = strings.TrimLeftFunc(tail, unicode.IsSpace)

	if tail == "" {
		// Wait if STT briefly rolled back; don't delete an existing live segment until new text arrives.
		return nil
	}

	if f.liveSegID == "" {
		seg := f.doc.AppendListening(tail)
		f.liveSegID = seg.ID
		f.liveText = tail
		f.segStartedAt = now
		f.lastChangeAt = now
	} else if tail != f.liveText {
		if _, err := f.doc.UpdateListening(f.liveSegID, tail); err == nil {
			f.liveText = tail
			f.lastChangeAt = now
		}
	}

	// Check long-clause safety valve (>= 4.5s or >= 45 runes).
	var sealed []domain.SubtitleSegment
	for f.shouldSplitLongClause(f.liveText, now) {
		prefix, rest, ok := splitAtClauseBoundary(f.liveText, f.cfg.MinTailBufferRunes)
		if !ok {
			break
		}
		seg, err := f.sealCurrentWithText(prefix, rest, true, now)
		if err != nil {
			break
		}
		sealed = append(sealed, seg)
	}
	return sealed
}

// Tick evaluates time-based sealing rules (punctuation fast-trigger and pause seal).
// Returns the newly sealed segment, if any.
func (f *FeedPolicy) Tick(now time.Time) (domain.SubtitleSegment, bool) {
	if f.liveSegID == "" {
		return domain.SubtitleSegment{}, false
	}
	trimmed := strings.TrimSpace(f.liveText)
	if trimmed == "" {
		return domain.SubtitleSegment{}, false
	}

	// Filter tiny non-correction noise fragments until more speech arrives.
	if isNoiseFragment(trimmed) {
		return domain.SubtitleSegment{}, false
	}

	idle := now.Sub(f.lastChangeAt)

	// 1. Safe sentence-ending punctuation fast trigger (250ms).
	if idle >= f.cfg.PunctTimeout && endsWithSafeSentencePunct(trimmed) {
		seg, err := f.sealCurrent(false)
		if err == nil {
			return seg, true
		}
	}

	// 2. Adaptive pause seal (700ms CJK / 800ms Latin / explicit PauseTimeout).
	pauseLimit := f.effectivePauseTimeout(trimmed)
	if idle >= pauseLimit {
		seg, err := f.sealCurrent(false)
		if err == nil {
			return seg, true
		}
	}

	// 3. Long-clause safety valve triggered purely by elapsed duration.
	if f.shouldSplitLongClause(f.liveText, now) {
		if prefix, rest, ok := splitAtClauseBoundary(f.liveText, f.cfg.MinTailBufferRunes); ok {
			seg, err := f.sealCurrentWithText(prefix, rest, true, now)
			if err == nil {
				return seg, true
			}
		}
	}

	return domain.SubtitleSegment{}, false
}

// Flush seals any remaining non-empty listening segment at the end of dictation.
func (f *FeedPolicy) Flush() (domain.SubtitleSegment, bool) {
	if f.liveSegID == "" || strings.TrimSpace(f.liveText) == "" {
		return domain.SubtitleSegment{}, false
	}
	seg, err := f.sealCurrent(false)
	if err != nil {
		return domain.SubtitleSegment{}, false
	}
	return seg, true
}

func (f *FeedPolicy) sealCurrent(provisional bool) (domain.SubtitleSegment, error) {
	segID := f.liveSegID
	text := f.liveText
	seg, err := f.doc.SealDraft(segID, provisional)
	if err != nil {
		return domain.SubtitleSegment{}, err
	}
	f.advanceFrozenAnchor(text)
	f.liveSegID = ""
	f.liveText = ""
	f.segStartedAt = time.Time{}
	f.lastChangeAt = time.Time{}
	if f.onSeal != nil {
		f.onSeal(seg)
	}
	return seg, nil
}

func (f *FeedPolicy) sealCurrentWithText(prefix, rest string, provisional bool, now time.Time) (domain.SubtitleSegment, error) {
	segID := f.liveSegID
	if _, err := f.doc.UpdateListening(segID, prefix); err != nil {
		return domain.SubtitleSegment{}, err
	}
	seg, err := f.doc.SealDraft(segID, provisional)
	if err != nil {
		return domain.SubtitleSegment{}, err
	}
	f.advanceFrozenAnchor(prefix)

	rest = strings.TrimLeftFunc(rest, unicode.IsSpace)
	if rest != "" {
		nextSeg := f.doc.AppendListening(rest)
		f.liveSegID = nextSeg.ID
		f.liveText = rest
		f.segStartedAt = now
		f.lastChangeAt = now
	} else {
		f.liveSegID = ""
		f.liveText = ""
		f.segStartedAt = time.Time{}
		f.lastChangeAt = time.Time{}
	}

	if f.onSeal != nil {
		f.onSeal(seg)
	}
	return seg, nil
}

func (f *FeedPolicy) advanceFrozenAnchor(sealed string) {
	f.frozenText += sealed
	f.frozenRunes = []rune(f.frozenText)
}

func (f *FeedPolicy) sliceAfterFrozenAnchor(fullText string) string {
	if len(f.frozenRunes) == 0 {
		return fullText
	}
	fullRunes := []rune(fullText)
	flen := len(f.frozenRunes)

	// 1. Exact rune prefix match (fast path).
	if len(fullRunes) >= flen && slices.Equal(fullRunes[:flen], f.frozenRunes) {
		cut := skipTrailingClausePunct(fullRunes, flen)
		return string(fullRunes[cut:])
	}

	// 2. Normalized non-punctuation/space prefix mapping (handles STT punctuation jitter).
	if cut, ok := matchNormalizedAnchor(f.frozenRunes, fullRunes); ok {
		return string(fullRunes[cut:])
	}

	// 3. Sliding tail-window anchor match (handles small edits inside earlier prefix).
	anchorLen := min(8, flen)
	anchor := f.frozenRunes[flen-anchorLen:]
	winStart := max(0, flen-anchorLen-12)
	winEnd := min(len(fullRunes), flen+12)
	for i := winStart; i+anchorLen <= winEnd; i++ {
		if slices.Equal(fullRunes[i:i+anchorLen], anchor) {
			cut := skipTrailingClausePunct(fullRunes, i+anchorLen)
			return string(fullRunes[cut:])
		}
	}

	// 4. Guard against STT rollback/truncation inside already-sealed prefix.
	lcp := 0
	for lcp < flen && lcp < len(fullRunes) && fullRunes[lcp] == f.frozenRunes[lcp] {
		lcp++
	}
	if len(fullRunes) <= flen || lcp >= flen-2 {
		return ""
	}
	return string(fullRunes[lcp:])
}

func skipTrailingClausePunct(runes []rune, idx int) int {
	for idx < len(runes) {
		r := runes[idx]
		if unicode.IsSpace(r) || strings.ContainsRune("，。！？；：、,.!?;:…", r) {
			idx++
			continue
		}
		break
	}
	return idx
}

func isAnchorIgnorable(r rune) bool {
	return unicode.IsSpace(r) || unicode.IsPunct(r)
}

func matchNormalizedAnchor(frozen, full []rune) (int, bool) {
	var fNorm []rune
	for _, r := range frozen {
		if !isAnchorIgnorable(r) {
			fNorm = append(fNorm, unicode.ToLower(r))
		}
	}
	if len(fNorm) == 0 {
		return 0, false
	}
	matched := 0
	for i, r := range full {
		if isAnchorIgnorable(r) {
			continue
		}
		if unicode.ToLower(r) != fNorm[matched] {
			return 0, false
		}
		matched++
		if matched == len(fNorm) {
			cut := i + 1
			// Consume trailing punctuation/space that immediately belongs to the sealed sentence.
			for cut < len(full) && isAnchorIgnorable(full[cut]) {
				cut++
			}
			return cut, true
		}
	}
	// Full text is still a subset of frozen text (rollback/truncation): emit nothing.
	return len(full), true
}

func (f *FeedPolicy) effectivePauseTimeout(text string) time.Duration {
	if f.cfg.PauseTimeout > 0 {
		return f.cfg.PauseTimeout
	}
	var cjk, latin int
	for _, r := range text {
		switch {
		case unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r):
			cjk++
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			latin++
		}
	}
	if cjk > 0 && cjk*2 >= latin {
		return f.cfg.PauseTimeoutCJK
	}
	if latin > 0 && cjk == 0 {
		return f.cfg.PauseTimeoutLatin
	}
	return 750 * time.Millisecond
}

func (f *FeedPolicy) shouldSplitLongClause(text string, now time.Time) bool {
	trimmed := strings.TrimSpace(text)
	runeCount := utf8.RuneCountInString(trimmed)
	if runeCount < f.cfg.MinTailBufferRunes+4 {
		return false
	}
	if runeCount >= f.cfg.MaxSegmentRunes {
		return true
	}
	if !f.segStartedAt.IsZero() && now.Sub(f.segStartedAt) >= f.cfg.MaxSegmentDuration {
		return true
	}
	return false
}

func splitAtClauseBoundary(text string, minTailRunes int) (prefix, rest string, ok bool) {
	runes := []rune(text)
	n := len(runes)
	if n <= minTailRunes {
		return "", "", false
	}
	limit := n - minTailRunes
	for i := limit - 1; i >= 0; i-- {
		if isClauseDelimiter(runes[i]) {
			candPrefix := string(runes[:i+1])
			candRest := strings.TrimLeftFunc(string(runes[i+1:]), unicode.IsSpace)
			if meaningfulCount(candPrefix) >= 2 && utf8.RuneCountInString(candRest) >= minTailRunes {
				return candPrefix, candRest, true
			}
		}
	}
	return "", "", false
}

func isClauseDelimiter(r rune) bool {
	switch r {
	case '，', ',', ';', '；', '、', ' ':
		return true
	}
	return false
}

func meaningfulCount(text string) int {
	n := 0
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			n++
		}
	}
	return n
}

var shortCorrectionWords = []string{
	"不是", "不对", "改口", "重写", "重说", "算了", "删掉", "去掉", "no", "wait",
}

func isNoiseFragment(trimmed string) bool {
	if meaningfulCount(trimmed) >= 2 {
		return false
	}
	lower := strings.ToLower(trimmed)
	for _, w := range shortCorrectionWords {
		if lower == w {
			return false
		}
	}
	return true
}

// protectedAbbreviations are matched case-insensitively at the end of a clause.
var protectedAbbreviations = map[string]bool{
	"dr.":   true,
	"mr.":   true,
	"mrs.":  true,
	"ms.":   true,
	"prof.": true,
	"u.s.":  true,
	"u.k.":  true,
	"e.g.":  true,
	"i.e.":  true,
	"vs.":   true,
	"etc.":  true,
	"no.":   true,
}

func endsWithSafeSentencePunct(trimmed string) bool {
	if trimmed == "" {
		return false
	}
	last, _ := utf8.DecodeLastRuneInString(trimmed)
	switch last {
	case '。', '！', '？', '!', '?':
		return true
	case '.':
		// Reject ellipsis "..."
		if strings.HasSuffix(trimmed, "..") {
			return false
		}
		// Extract the trailing non-whitespace token (strip leading quote/paren).
		token := trimmed
		if idx := strings.LastIndexFunc(trimmed, unicode.IsSpace); idx >= 0 {
			token = trimmed[idx+1:]
		}
		token = strings.TrimLeft(token, `"'(（“‘[`)
		lowerTok := strings.ToLower(token)

		// Reject known abbreviations.
		if protectedAbbreviations[lowerTok] {
			return false
		}
		// Reject numeric decimals, versions (3.5, 0.3.001), or numbered prefixes (1.).
		if looksLikeNumericOrVersionToken(token) {
			return false
		}
		// Reject dotted acronyms like "a.b." or "U.S.A."
		if looksLikeDottedAbbrev(token) {
			return false
		}
		return true
	default:
		return false
	}
}

func looksLikeNumericOrVersionToken(token string) bool {
	core := strings.TrimSuffix(token, ".")
	if core == "" {
		return true
	}
	hasDigit := false
	for _, r := range core {
		if unicode.IsDigit(r) {
			hasDigit = true
		} else if r != '.' {
			return false
		}
	}
	return hasDigit
}

func looksLikeDottedAbbrev(token string) bool {
	// Matches patterns like "U.S.", "U.K.", "e.g.", "i.e." (single ASCII letter segments separated by dots).
	parts := strings.Split(strings.TrimSuffix(token, "."), ".")
	if len(parts) < 2 {
		return false
	}
	for _, p := range parts {
		if len(p) != 1 {
			return false
		}
		c := p[0]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return true
}
