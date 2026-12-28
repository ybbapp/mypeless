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
	PauseTimeout       time.Duration // 0 uses adaptive PauseTimeoutCJK/PauseTimeoutLatin/1000ms default
	PauseTimeoutCJK    time.Duration // default 1000ms
	PauseTimeoutLatin  time.Duration // default 1000ms
	ShortPauseTimeout  time.Duration // default 1800ms (for fragments shorter than MinPauseRunes)
	PunctTimeout       time.Duration // default 650ms
	MinPunctRunes      int           // default 12 meaningful runes for punctuation fast-seal
	MinPunctWords      int           // default 6 Latin words for English punctuation fast-seal
	MinPauseRunes      int           // default 8 meaningful runes for natural pause seal
	MaxSegmentDuration time.Duration // default 5500ms
	MaxSegmentRunes    int           // default 48
	MinTailBufferRunes int           // default 10
}

func (c FeedConfig) withDefaults() FeedConfig {
	if c.PauseTimeoutCJK <= 0 {
		c.PauseTimeoutCJK = 1000 * time.Millisecond
	}
	if c.PauseTimeoutLatin <= 0 {
		c.PauseTimeoutLatin = 1000 * time.Millisecond
	}
	if c.ShortPauseTimeout <= 0 {
		c.ShortPauseTimeout = 1800 * time.Millisecond
	}
	if c.PunctTimeout <= 0 {
		c.PunctTimeout = 650 * time.Millisecond
	}
	if c.MinPunctRunes <= 0 {
		c.MinPunctRunes = 12
	}
	if c.MinPunctWords <= 0 {
		c.MinPunctWords = 6
	}
	if c.MinPauseRunes <= 0 {
		c.MinPauseRunes = 8
	}
	if c.MaxSegmentDuration <= 0 {
		c.MaxSegmentDuration = 5500 * time.Millisecond
	}
	if c.MaxSegmentRunes <= 0 {
		c.MaxSegmentRunes = 48
	}
	if c.MinTailBufferRunes <= 0 {
		c.MinTailBufferRunes = 10
	}
	return c
}

// FeedPolicy converts cumulative streaming STT partial transcripts into sealed
// SubtitleDocument segments with normalized frozen-anchor deduplication,
// spoken-clause pause/punctuation sealing, abbreviation protection, and
// long-clause splitting.
type FeedPolicy struct {
	cfg             FeedConfig
	doc             *SubtitleDocument
	onSeal          func(domain.SubtitleSegment)
	canUpdateDraft  func(segID string) bool
	lastPartial     string
	prevFrozenText  string
	prevFrozenRunes []rune
	frozenText      string
	frozenRunes     []rune
	lastSealedSegID string
	lastSealedText  string
	liveSegID       string
	liveText        string
	segStartedAt    time.Time
	lastChangeAt    time.Time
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

// SetCanUpdateDraft registers a predicate checked before revising the most
// recently sealed draft segment in place (e.g., to skip segments already in flight).
func (f *FeedPolicy) SetCanUpdateDraft(fn func(segID string) bool) {
	f.canUpdateDraft = fn
}

// Reset clears internal anchor state (call after SubtitleDocument.Reset).
func (f *FeedPolicy) Reset() {
	f.lastPartial = ""
	f.prevFrozenText = ""
	f.prevFrozenRunes = nil
	f.frozenText = ""
	f.frozenRunes = nil
	f.lastSealedSegID = ""
	f.lastSealedText = ""
	f.liveSegID = ""
	f.liveText = ""
	f.segStartedAt = time.Time{}
	f.lastChangeAt = time.Time{}
}

// OnPartial processes a cumulative partial transcript from a streaming STT engine.
// Returns any segments sealed immediately by the long-clause safety valve.
func (f *FeedPolicy) OnPartial(fullText string, now time.Time) []domain.SubtitleSegment {
	tail := f.sliceAfterFrozenAnchor(fullText)
	// A reset may leave too little overlap to locate the frozen boundary.
	// Preserve the listening text and accept only proven growth on the next update.
	if tail == "" && f.lastPartial != "" && !strings.HasPrefix(f.frozenText, fullText) {
		if growth, ok := strings.CutPrefix(fullText, f.lastPartial); ok && growth != "" {
			tail = f.liveText + growth
		}
	}
	f.lastPartial = fullText
	tail = strings.TrimLeftFunc(tail, unicode.IsSpace)

	if tail == "" {
		// If STT only revised the just-sealed draft segment (not yet in flight),
		// update that draft segment in place instead of creating a duplicate.
		f.tryUpdateLastDraft(fullText)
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

	// Check long-clause safety valve (>= 5.5s or >= 48 runes).
	var sealed []domain.SubtitleSegment
	for f.shouldSplitLongClause(f.liveText, now) {
		prefix, rest, ok := splitAtClauseBoundary(f.liveText, f.cfg.MinTailBufferRunes, f.cfg.MinPauseRunes)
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

// OnFinal merges the final STT transcript at the end of dictation without ever
// re-appending an already frozen utterance when batch/final STT alters
// punctuation or homophones. Only net-new text aligned after the frozen anchor
// is appended or used to update the trailing listening segment.
func (f *FeedPolicy) OnFinal(fullText string, now time.Time) []domain.SubtitleSegment {
	if strings.TrimSpace(fullText) == "" {
		return nil
	}
	var tail string
	if len(f.frozenRunes) == 0 {
		tail = fullText
	} else {
		tail = sliceAfterAnchorMode(f.frozenRunes, []rune(fullText), true)
		if tail != "" && f.lastSealedText != "" && hasHighTailOverlap(f.lastSealedText, tail) {
			tail = sliceAfterAnchorMode([]rune(f.lastSealedText), []rune(tail), true)
		}
	}
	f.lastPartial = fullText
	tail = strings.TrimLeftFunc(tail, unicode.IsSpace)

	if tail == "" {
		return nil
	}

	if f.liveSegID == "" {
		seg := f.doc.AppendListening(tail)
		f.liveSegID = seg.ID
		f.liveText = tail
		f.segStartedAt = now
		f.lastChangeAt = now
		return nil
	}

	if tail != f.liveText && !isStrictNormalizedPrefix(tail, f.liveText) {
		if _, err := f.doc.UpdateListening(f.liveSegID, tail); err == nil {
			f.liveText = tail
			f.lastChangeAt = now
		}
	}
	return nil
}

// Tick evaluates time-based sealing rules (punctuation fast-trigger, natural
// pause seal, short-fragment guard, and long-clause duration valve).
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
	meaningful := meaningfulCount(trimmed)

	// 1. Safe sentence-ending punctuation fast trigger (>= 12 runes or >= 6 English words, stable >= 650ms).
	if idle >= f.cfg.PunctTimeout && endsWithSafeSentencePunct(trimmed) && f.meetsPunctThreshold(trimmed, meaningful) {
		seg, err := f.sealCurrent(false)
		if err == nil {
			return seg, true
		}
	}

	// 2. Natural pause seal (>= 8 runes, stable >= 1000ms / adaptive PauseTimeout).
	if meaningful >= f.cfg.MinPauseRunes {
		pauseLimit := f.effectivePauseTimeout(trimmed)
		if idle >= pauseLimit {
			seg, err := f.sealCurrent(false)
			if err == nil {
				return seg, true
			}
		}
	} else {
		// 3. Short-fragment protection (< 8 runes): stay open in listening tail
		// until prolonged silence (>= 1800ms) or final Flush.
		if idle >= f.cfg.ShortPauseTimeout {
			seg, err := f.sealCurrent(false)
			if err == nil {
				return seg, true
			}
		}
	}

	// 4. Long-clause safety valve triggered purely by elapsed duration (>= 5.5s).
	if f.shouldSplitLongClause(f.liveText, now) {
		if prefix, rest, ok := splitAtClauseBoundary(f.liveText, f.cfg.MinTailBufferRunes, f.cfg.MinPauseRunes); ok {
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

// InsertVisualMarker pins a locked visual marker segment (e.g. "[img_1]") at
// the exact speech position locked by anchorRawFull without ever polluting
// f.frozenText (which stays pure speech for future STT alignment).
func (f *FeedPolicy) InsertVisualMarker(seq int, marker, anchorRawFull string, now time.Time) string {
	if marker == "" {
		marker = domain.VisualMarker(seq)
	}
	if f.liveSegID == "" {
		seg := f.doc.AppendVisualMarker(seq, marker)
		return seg.ID
	}

	// Determine the pure-speech prefix inside f.liveText that belonged to the
	// moment MouseDown occurred, versus any trailing words spoken during drag.
	prefix := f.liveText
	rest := ""
	if strings.TrimSpace(anchorRawFull) != "" {
		anchorTail := f.sliceAfterFrozenAnchor(anchorRawFull)
		anchorTail = strings.TrimLeftFunc(anchorTail, unicode.IsSpace)
		if anchorTail == "" {
			prefix = ""
			rest = f.liveText
		} else {
			tailAfterAnchor := sliceAfterAnchor([]rune(anchorTail), []rune(f.liveText))
			if tailAfterAnchor != "" {
				// Find exact split boundary in f.liveText.
				if strings.HasSuffix(f.liveText, tailAfterAnchor) {
					prefix = strings.TrimRightFunc(strings.TrimSuffix(f.liveText, tailAfterAnchor), unicode.IsSpace)
					rest = strings.TrimLeftFunc(tailAfterAnchor, unicode.IsSpace)
				} else {
					prefix = anchorTail
					rest = strings.TrimLeftFunc(tailAfterAnchor, unicode.IsSpace)
				}
			}
		}
	}

	if strings.TrimSpace(prefix) == "" {
		seg := f.doc.InsertVisualMarkerBefore(f.liveSegID, seq, marker)
		return seg.ID
	}

	// Seal the pure-speech prefix (advancing f.frozenText with pure speech only),
	// append the locked visual marker segment, then recreate any trailing rest.
	if _, err := f.sealCurrentWithText(prefix, "", false, now); err != nil {
		seg := f.doc.AppendVisualMarker(seq, marker)
		return seg.ID
	}
	seg := f.doc.AppendVisualMarker(seq, marker)
	if strings.TrimSpace(rest) != "" {
		nextSeg := f.doc.AppendListening(rest)
		f.liveSegID = nextSeg.ID
		f.liveText = rest
		f.segStartedAt = now
		f.lastChangeAt = now
	}
	return seg.ID
}

// SliceAfterAnchor exposes FeedPolicy's normalized frozen-anchor slicing for
// stateless transcript marker projection.
func SliceAfterAnchor(frozenRunes, fullRunes []rune) string {
	return sliceAfterAnchor(frozenRunes, fullRunes)
}

// NormalizeForAnchor exposes FeedPolicy's punctuation/space-stripping normalizer
// and original rune position map.
func NormalizeForAnchor(runes []rune) ([]rune, []int) {
	nt := normalizeForAnchor(runes)
	return nt.norm, nt.origPos
}

func (f *FeedPolicy) sealCurrent(provisional bool) (domain.SubtitleSegment, error) {
	segID := f.liveSegID
	text := f.liveText
	seg, err := f.doc.SealDraft(segID, provisional)
	if err != nil {
		return domain.SubtitleSegment{}, err
	}
	f.advanceFrozenAnchor(seg.ID, text)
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
	f.advanceFrozenAnchor(seg.ID, prefix)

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

func (f *FeedPolicy) advanceFrozenAnchor(segID, sealed string) {
	f.prevFrozenText = f.frozenText
	f.prevFrozenRunes = f.frozenRunes
	f.frozenText += sealed
	f.frozenRunes = []rune(f.frozenText)
	f.lastSealedSegID = segID
	f.lastSealedText = sealed
}

func (f *FeedPolicy) tryUpdateLastDraft(fullText string) {
	if f.liveSegID != "" || f.lastSealedSegID == "" {
		return
	}
	if f.canUpdateDraft != nil && !f.canUpdateDraft(f.lastSealedSegID) {
		return
	}
	fullRunes := []rune(fullText)
	revised := sliceAfterAnchor(f.prevFrozenRunes, fullRunes)
	revised = strings.TrimLeftFunc(revised, unicode.IsSpace)
	if revised == "" || revised == f.lastSealedText {
		return
	}
	if !isDraftRevision(f.lastSealedText, revised) {
		return
	}
	if _, err := f.doc.UpdateDraft(f.lastSealedSegID, revised); err != nil {
		return
	}
	f.lastSealedText = revised
	f.frozenText = f.prevFrozenText + revised
	f.frozenRunes = []rune(f.frozenText)
}

func isDraftRevision(prev, next string) bool {
	pNorm := normalizeForAnchor([]rune(prev)).norm
	nNorm := normalizeForAnchor([]rune(next)).norm
	if len(pNorm) == 0 || len(nNorm) == 0 {
		return false
	}
	if slices.Equal(pNorm, nNorm) {
		return true
	}
	// Guard against accidentally overwriting a draft with a truncated rollback.
	if len(nNorm) < max(len(pNorm)-2, (len(pNorm)*3)/4) || len(nNorm) > len(pNorm)+4 {
		return false
	}
	maxLen := max(len(pNorm), len(nNorm))
	lcs := lcsLength(pNorm, nNorm)
	return lcs*10 >= maxLen*7
}

func (f *FeedPolicy) sliceAfterFrozenAnchor(fullText string) string {
	if len(f.frozenRunes) == 0 {
		return fullText
	}
	return sliceAfterAnchor(f.frozenRunes, []rune(fullText))
}

type normText struct {
	norm    []rune
	origPos []int
}

func normalizeForAnchor(runes []rune) normText {
	out := normText{
		norm:    make([]rune, 0, len(runes)),
		origPos: make([]int, 0, len(runes)),
	}
	for i, r := range runes {
		if !isAnchorIgnorable(r) {
			out.norm = append(out.norm, unicode.ToLower(r))
			out.origPos = append(out.origPos, i)
		}
	}
	return out
}

func cutAfterNormIdx(fullRunes []rune, tNorm normText, lastIdx int) string {
	if lastIdx < 0 {
		return string(fullRunes)
	}
	if lastIdx >= len(tNorm.norm)-1 {
		return ""
	}
	cut := tNorm.origPos[lastIdx] + 1
	for cut < len(fullRunes) && isAnchorIgnorable(fullRunes[cut]) {
		cut++
	}
	if cut >= len(fullRunes) {
		return ""
	}
	return string(fullRunes[cut:])
}

func sliceAfterAnchor(frozenRunes, fullRunes []rune) string {
	return sliceAfterAnchorMode(frozenRunes, fullRunes, false)
}

func sliceAfterAnchorMode(frozenRunes, fullRunes []rune, final bool) string {
	if len(frozenRunes) == 0 {
		return string(fullRunes)
	}
	flenRaw := len(frozenRunes)

	// 1. Exact rune prefix match (fast path).
	if len(fullRunes) >= flenRaw && slices.Equal(fullRunes[:flenRaw], frozenRunes) {
		cut := skipTrailingIgnorable(fullRunes, flenRaw)
		return string(fullRunes[cut:])
	}

	// Normalize away punctuation, whitespace, and case for resilient matching.
	fNorm := normalizeForAnchor(frozenRunes)
	tNorm := normalizeForAnchor(fullRunes)
	flen := len(fNorm.norm)
	tlen := len(tNorm.norm)
	if flen == 0 {
		return string(fullRunes)
	}
	if tlen == 0 {
		return ""
	}

	// 2. Exact normalized prefix match (handles all punctuation/space jitter).
	if tlen >= flen && slices.Equal(tNorm.norm[:flen], fNorm.norm) {
		return cutAfterNormIdx(fullRunes, tNorm, flen-1)
	}

	// 3. Pure rollback/truncation: fullText is a strict normalized prefix of frozen.
	if tlen < flen && slices.Equal(fNorm.norm[:tlen], tNorm.norm) {
		return ""
	}

	// 4. Normalized sliding tail-window suffix anchor match (handles edits/insertions/deletions earlier in prefix).
	minAnchor := min(4, flen)
	maxAnchor := min(16, flen)
	for k := maxAnchor; k >= minAnchor; k-- {
		anchor := fNorm.norm[flen-k:]
		back := 48
		fwd := 48
		if k < 6 {
			back = 16
			fwd = 16
		}
		winStart := max(0, flen-k-back)
		winEnd := min(tlen, flen+fwd)
		bestPos := -1
		bestDist := 0
		expected := flen - k
		for i := winStart; i+k <= winEnd; i++ {
			if slices.Equal(tNorm.norm[i:i+k], anchor) {
				dist := i - expected
				if dist < 0 {
					dist = -dist
				}
				if bestPos < 0 || dist < bestDist {
					bestPos = i
					bestDist = dist
				}
			}
		}
		if bestPos >= 0 {
			return cutAfterNormIdx(fullRunes, tNorm, bestPos+k-1)
		}
	}

	// 5. Bounded semi-global alignment (Needleman-Wunsch / LCS) on the tail of frozen.
	// Handles simultaneous deletions, insertions, and homophone substitutions right at the seam.
	m := min(48, flen)
	fTail := fNorm.norm[flen-m:]
	winStart := max(0, flen-m-20)
	winEnd := min(tlen, flen+40)
	if winEnd > winStart {
		if endIdx, score := alignFrozenTail(fTail, tNorm.norm[winStart:winEnd]); endIdx >= 0 && score >= max(4, (m*3)/4) {
			return cutAfterNormIdx(fullRunes, tNorm, winStart+endIdx)
		}
	}

	// 6. Sliding-window overlap match (handles STT dropping the start of the cumulative transcript).
	ovStart := max(0, flen-96)
	fRecent := fNorm.norm[ovStart:]
	// 6a. Exact suffix-of-frozen == prefix-of-full overlap.
	maxOv := min(len(fRecent), tlen)
	minOv := min(4, flen)
	for k := maxOv; k >= minOv; k-- {
		if slices.Equal(fRecent[len(fRecent)-k:], tNorm.norm[:k]) {
			return cutAfterNormIdx(fullRunes, tNorm, k-1)
		}
	}
	// 6b. Monotonic overlapping n-gram blocks (handles dropped prefix + mid-sentence edits).
	if ovEnd, remFrozen, matched := findMonotonicOverlapEnd(fRecent, tNorm.norm); matched {
		if remFrozen == 0 {
			return cutAfterNormIdx(fullRunes, tNorm, ovEnd)
		}
		if tlen-1-ovEnd <= remFrozen {
			return ""
		}
		if !final && remFrozen <= 3 {
			return cutAfterNormIdx(fullRunes, tNorm, ovEnd+remFrozen)
		}
	}

	// 7. Rollback/rewrite safety net: NEVER dump frozen text starting at an arbitrary LCP index,
	// and NEVER re-append a whole transcript that substantially overlaps the frozen prefix.
	lcp := 0
	for lcp < flen && lcp < tlen && fNorm.norm[lcp] == tNorm.norm[lcp] {
		lcp++
	}
	if tlen <= flen || lcp >= min(4, flen) {
		return ""
	}
	if ngramOverlapRatio(fNorm.norm, tNorm.norm, 3) >= 0.35 {
		return ""
	}
	if min(flen, tlen) >= 4 {
		if ngramOverlapRatio(fNorm.norm, tNorm.norm, 2) >= 0.30 || ngramOverlapRatio(tNorm.norm, fNorm.norm, 2) >= 0.30 {
			return ""
		}
		if lcsOverlapRatio(fNorm.norm, tNorm.norm) >= 0.45 {
			return ""
		}
	}
	// Completely disjoint transcript (likely a fresh STT buffer reset).
	return string(fullRunes)
}

func alignFrozenTail(fTail, tWin []rune) (lastIdx int, bestScore int) {
	m := len(fTail)
	n := len(tWin)
	if m == 0 || n == 0 {
		return -1, 0
	}
	prev := make([]int, n+1)
	curr := make([]int, n+1)
	// Free start gap in tWin: prev[j] = 0 for all j.
	for i := 1; i <= m; i++ {
		curr[0] = -2 * i
		fr := fTail[i-1]
		for j := 1; j <= n; j++ {
			diag := prev[j-1]
			if fr == tWin[j-1] {
				diag += 2
			} else {
				diag -= 1
			}
			up := prev[j] - 2
			left := curr[j-1] - 2
			best := diag
			if up > best {
				best = up
			}
			if left > best {
				best = left
			}
			curr[j] = best
		}
		prev, curr = curr, prev
	}

	bestScore = prev[1]
	bestJ := 1
	for j := 2; j <= n; j++ {
		if prev[j] >= bestScore {
			bestScore = prev[j]
			bestJ = j
		}
	}
	return bestJ - 1, bestScore
}

func findMonotonicOverlapEnd(fRecent, tNorm []rune) (endIdx int, remFrozen int, ok bool) {
	const minBlock = 6
	fl := len(fRecent)
	tl := len(tNorm)
	if fl < minBlock || tl < minBlock {
		return -1, fl, false
	}
	searchEnd := min(tl, fl+24)
	fCursor := 0
	lastEnd := -1
	matchedRunes := 0
	for j := 0; j+minBlock <= searchEnd; {
		bestLen := 0
		bestFI := -1
		for fi := fCursor; fi+minBlock <= fl; fi++ {
			if fRecent[fi] != tNorm[j] {
				continue
			}
			k := 0
			for fi+k < fl && j+k < searchEnd && fRecent[fi+k] == tNorm[j+k] {
				k++
			}
			if k >= minBlock && k > bestLen {
				bestLen = k
				bestFI = fi
			}
		}
		if bestLen >= minBlock {
			fCursor = bestFI + bestLen
			lastEnd = j + bestLen - 1
			matchedRunes += bestLen
			j += bestLen
			continue
		}
		j++
	}
	if lastEnd >= 0 && matchedRunes >= minBlock {
		return lastEnd, fl - fCursor, true
	}
	return -1, fl, false
}

func lcsOverlapRatio(a, b []rune) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	const maxLen = 256
	if len(a) > maxLen {
		a = a[len(a)-maxLen:]
	}
	if len(b) > maxLen {
		b = b[len(b)-maxLen:]
	}
	denom := min(len(a), len(b))
	if denom == 0 {
		return 0
	}
	return float64(lcsLength(a, b)) / float64(denom)
}

func hasHighTailOverlap(prev, tail string) bool {
	pNorm := normalizeForAnchor([]rune(prev)).norm
	tNorm := normalizeForAnchor([]rune(tail)).norm
	if len(pNorm) == 0 || len(tNorm) == 0 {
		return false
	}
	if slices.Equal(pNorm, tNorm) {
		return true
	}
	if min(len(pNorm), len(tNorm)) < 4 {
		return false
	}
	if ngramOverlapRatio(pNorm, tNorm, 2) >= 0.30 || ngramOverlapRatio(tNorm, pNorm, 2) >= 0.30 {
		return true
	}
	return lcsOverlapRatio(pNorm, tNorm) >= 0.45
}

func isStrictNormalizedPrefix(candidate, existing string) bool {
	cNorm := normalizeForAnchor([]rune(candidate)).norm
	eNorm := normalizeForAnchor([]rune(existing)).norm
	return len(cNorm) < len(eNorm) && slices.Equal(eNorm[:len(cNorm)], cNorm)
}

func ngramOverlapRatio(frozen, target []rune, n int) float64 {
	if len(frozen) < n || len(target) < n {
		return 0
	}
	set := make(map[string]struct{}, len(frozen)-n+1)
	for i := 0; i+n <= len(frozen); i++ {
		set[string(frozen[i:i+n])] = struct{}{}
	}
	total := len(target) - n + 1
	hits := 0
	for i := 0; i+n <= len(target); i++ {
		if _, exists := set[string(target[i:i+n])]; exists {
			hits++
		}
	}
	return float64(hits) / float64(total)
}

func lcsLength(a, b []rune) int {
	m := len(a)
	n := len(b)
	if m == 0 || n == 0 {
		return 0
	}
	prev := make([]int, n+1)
	curr := make([]int, n+1)
	for i := 1; i <= m; i++ {
		ar := a[i-1]
		for j := 1; j <= n; j++ {
			if ar == b[j-1] {
				curr[j] = prev[j-1] + 1
			} else if prev[j] >= curr[j-1] {
				curr[j] = prev[j]
			} else {
				curr[j] = curr[j-1]
			}
		}
		prev, curr = curr, prev
		clear(curr)
	}
	return prev[n]
}

func skipTrailingIgnorable(runes []rune, idx int) int {
	for idx < len(runes) && isAnchorIgnorable(runes[idx]) {
		idx++
	}
	return idx
}

func isAnchorIgnorable(r rune) bool {
	return unicode.IsSpace(r) || unicode.IsPunct(r)
}

func (f *FeedPolicy) meetsPunctThreshold(trimmed string, meaningful int) bool {
	if meaningful >= f.cfg.MinPunctRunes {
		return true
	}
	cjk, _ := scriptCounts(trimmed)
	if cjk == 0 && latinWordCount(trimmed) >= f.cfg.MinPunctWords {
		return true
	}
	return false
}

func scriptCounts(text string) (cjk, latin int) {
	for _, r := range text {
		switch {
		case unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r):
			cjk++
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			latin++
		}
	}
	return cjk, latin
}

func latinWordCount(text string) int {
	words := 0
	inWord := false
	for _, r := range text {
		isWord := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '\'' || r == '-'
		if isWord {
			if !inWord {
				words++
				inWord = true
			}
		} else {
			inWord = false
		}
	}
	return words
}

func (f *FeedPolicy) effectivePauseTimeout(text string) time.Duration {
	if f.cfg.PauseTimeout > 0 {
		return f.cfg.PauseTimeout
	}
	cjk, latin := scriptCounts(text)
	if cjk > 0 && cjk*2 >= latin {
		return f.cfg.PauseTimeoutCJK
	}
	if latin > 0 && cjk == 0 {
		return f.cfg.PauseTimeoutLatin
	}
	return f.cfg.PauseTimeoutCJK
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

func splitAtClauseBoundary(text string, minTailRunes, minPrefixRunes int) (prefix, rest string, ok bool) {
	runes := []rune(text)
	n := len(runes)
	if n <= minTailRunes {
		return "", "", false
	}
	if minPrefixRunes <= 0 {
		minPrefixRunes = 8
	}
	limit := n - minTailRunes
	// Prefer a clause boundary that avoids creating a tiny leading fragment.
	for _, minPre := range []int{minPrefixRunes, 2} {
		for i := limit - 1; i >= 0; i-- {
			if isClauseDelimiter(runes[i]) {
				candPrefix := string(runes[:i+1])
				candRest := strings.TrimLeftFunc(string(runes[i+1:]), unicode.IsSpace)
				if meaningfulCount(candPrefix) >= minPre && utf8.RuneCountInString(candRest) >= minTailRunes {
					return candPrefix, candRest, true
				}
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
