package stt

import (
	"context"
	"log"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	omniEchoListPunct    = ",，、;；/"
	omniEchoListMarks    = omniEchoListPunct + " \t\n　"
	omniEchoSentenceEnds = "。.!！?？\n…"
	omniEchoMaxSkips     = 2
)

var omniEchoFillers = map[string]bool{
	"嗯": true, "呃": true, "啊": true, "额": true, "唔": true, "哦": true, "噢": true, "呣": true,
	"um": true, "uh": true, "hmm": true, "mm": true, "ah": true, "er": true, "eh": true,
}

var omniEchoClauseMarkers = []string{
	"我们", "你们", "他们", "今天", "明天", "昨天", "现在", "刚才",
	"比如", "包括", "测试", "一下", "这个", "那个", "就是", "的是",
	"所以", "但是", "因为", "如果", "然后", "可以", "需要", "应该",
	"使用", "打开", "帮我", "请问", "这里", "那里", "还有", "以及", "或者",
}

type omniEchoMatch struct {
	cut     int
	sentCut int
	lead    string
	found   []string
	certain bool
}

// omniEchoTail finds dictionary terms that Qwen3-ASR may have echoed as one or
// more standalone trailing sentences after the spoken text.
// Speech that naturally ends with a term inside a sentence ("我们用 Omni。")
// does not match. cut < 0 means no echo tail was detected.
// certain is true when at least two distinct terms appear in prompt order.
func omniEchoTail(text string, terms []string, cutOff bool) (cut int, found []string, certain bool) {
	m := omniEchoTailMatch(text, terms, cutOff)
	return m.cut, m.found, m.certain
}

func omniEchoTailMatch(text string, terms []string, cutOff bool) omniEchoMatch {
	if strings.TrimSpace(text) == "" || len(terms) == 0 {
		return omniEchoMatch{cut: -1, sentCut: -1}
	}
	rs := []rune(text)
	folded := make([]rune, len(rs))
	for i, r := range rs {
		folded[i] = omniFoldRune(r)
	}
	keys := make([][]rune, len(terms))
	for i, t := range terms {
		for _, r := range t {
			if !unicode.IsSpace(r) {
				keys[i] = append(keys[i], omniFoldRune(r))
			}
		}
	}
	sepMarks := omniEchoListMarks + omniEchoSentenceEnds
	pos := omniSkipBack(rs, len(rs), sepMarks)
	if cutOff {
		from := pos
		for from > 0 && !strings.ContainsRune(sepMarks, rs[from-1]) {
			from--
		}
		part := string(folded[from:pos])
		for _, k := range keys {
			ks := string(k)
			if from > 0 && part != "" && len(part) < len(ks) && strings.HasPrefix(ks, part) {
				pos = omniSkipBack(rs, from, sepMarks)
				break
			}
		}
	}
	var idx []int
	var starts []int
	var sepHasListPunct []bool
	validCut, validCount := -1, 0
	skipped := 0
	matchedSkipped := 0
	prevHadListPunct := false
	for {
		best, bestStart := -1, 0
		for i, k := range keys {
			if s, ok := omniMatchBack(folded, pos, k); ok && (best < 0 || len(k) > len(keys[best])) {
				best, bestStart = i, s
			}
		}
		if best < 0 {
			if len(idx) == 0 || !prevHadListPunct || skipped >= omniEchoMaxSkips {
				break
			}
			itemStart := pos
			for itemStart > 0 && !strings.ContainsRune(omniEchoListPunct+omniEchoSentenceEnds, rs[itemStart-1]) {
				itemStart--
			}
			segStart := omniSkipForward(rs, itemStart, pos, " \t　")
			if !omniIsShortListItem(rs[segStart:pos]) {
				break
			}
			next := omniSkipBack(rs, itemStart, sepMarks)
			hasListPunct, hasSentenceEnd := omniAnalyzeSep(rs[next:itemStart])
			if !hasListPunct || hasSentenceEnd || next == itemStart {
				break
			}
			skipped++
			prevHadListPunct = true
			pos = next
			continue
		}
		idx = append(idx, best)
		starts = append(starts, bestStart)
		matchedSkipped = skipped
		c := omniSkipBack(rs, bestStart, " \t　")
		if c == 0 || strings.ContainsRune(omniEchoSentenceEnds, rs[c-1]) {
			if skipped == 0 || (len(idx) >= 3 && omniStrictPromptOrder(idx)) {
				validCut, validCount = c, len(idx)
			}
		}
		next := omniSkipBack(rs, bestStart, sepMarks)
		hasListPunct, hasSentenceEnd := omniAnalyzeSep(rs[next:bestStart])
		sepHasListPunct = append(sepHasListPunct, hasListPunct && !hasSentenceEnd)
		if next == bestStart {
			break
		}
		prevHadListPunct = hasListPunct && !hasSentenceEnd
		pos = next
	}
	if validCount == 0 {
		if len(idx) < 3 || !omniStrictPromptOrder(idx) || matchedSkipped > omniEchoMaxSkips {
			return omniEchoMatch{cut: -1, sentCut: -1}
		}
		// Require explicit list punctuation right before the earliest matched
		// term and across the matched run so normal prose like
		// "我们用 Mypeless, Qwen3-ASR, PureGo。" never false-triggers.
		if !sepHasListPunct[len(idx)-1] {
			return omniEchoMatch{cut: -1, sentCut: -1}
		}
		listPunctCount := 0
		for _, ok := range sepHasListPunct {
			if ok {
				listPunctCount++
			}
		}
		if listPunctCount < len(idx)-1 {
			return omniEchoMatch{cut: -1, sentCut: -1}
		}
		earliestStart := starts[len(starts)-1]
		beforeSep := omniSkipBack(rs, earliestStart, sepMarks)
		leadEnd := beforeSep
		leadStart := leadEnd
		for leadStart > 0 && !strings.ContainsRune(omniEchoListPunct+omniEchoSentenceEnds, rs[leadStart-1]) {
			leadStart--
		}
		segStart := omniSkipForward(rs, leadStart, leadEnd, " \t　")
		leadRunes := rs[segStart:leadEnd]
		sentStart := omniSkipBack(rs, leadStart, " \t　")
		atSentenceStart := sentStart == 0 || strings.ContainsRune(omniEchoSentenceEnds, rs[sentStart-1])

		found := make([]string, len(idx))
		for i, f := range idx {
			found[len(idx)-1-i] = terms[f]
		}
		if atSentenceStart && len(leadRunes) > 0 {
			firstTermIdx := idx[len(idx)-1]
			priorKeys := keys[max(0, firstTermIdx-3):firstTermIdx]
			if omniLooksLikeMutatedTerm(omniFoldNoSpace(leadRunes), priorKeys) ||
				(len(idx) >= 5 && omniLooksLikeSingleTerm(leadRunes)) {
				return omniEchoMatch{
					cut:     omniRuneByteOffset(rs, sentStart),
					sentCut: -1,
					found:   found,
					certain: true,
				}
			}
		}
		sentCut := -1
		leadStr := ""
		if atSentenceStart && len(leadRunes) > 0 && omniLooksLikeSingleTerm(leadRunes) {
			sentCut = omniRuneByteOffset(rs, sentStart)
			leadStr = string(leadRunes)
		}
		return omniEchoMatch{
			cut:     omniRuneByteOffset(rs, beforeSep),
			sentCut: sentCut,
			lead:    leadStr,
			found:   found,
			certain: len(idx) >= 4,
		}
	}
	idx = idx[:validCount]
	certain := len(idx) >= 2 && omniStrictPromptOrder(idx)
	found := make([]string, len(idx))
	for i, f := range idx {
		found[len(idx)-1-i] = terms[f]
	}
	return omniEchoMatch{
		cut:     omniRuneByteOffset(rs, validCut),
		sentCut: -1,
		found:   found,
		certain: certain,
	}
}

// trimOmniEcho performs evidence-based dictionary echo trimming.
// Normal text without a standalone trailing term sentence returns immediately
// with zero extra requests.
func trimOmniEcho(ctx context.Context, text string, cutOff bool, terms []string, recheck func(context.Context) (string, error)) string {
	m := omniEchoTailMatch(text, terms, cutOff)
	if m.cut < 0 {
		return text
	}
	var plain string
	var err error
	if recheck != nil {
		plain, err = recheck(ctx)
	} else {
		err = context.Canceled
	}
	for {
		kept := strings.TrimSpace(text[:m.cut])
		drop := m.certain
		heard := err == nil && omniHeardAgain(plain, kept, m.found)
		switch {
		case err != nil:
		case heard:
			drop = false
		case !m.certain:
			said := 0
			for _, f := range m.found {
				said += omniSpokenTokens(f)
			}
			drop = 2*omniSpokenTokens(plain) < 2*omniSpokenTokens(kept)+said
		}
		if drop {
			if m.sentCut >= 0 && err == nil && m.lead != "" {
				sentKept := strings.TrimSpace(text[:m.sentCut])
				if !omniHeardAgain(plain, sentKept, []string{m.lead}) {
					kept = sentKept
				}
			}
			log.Printf("sglang-omni echo trimmed: terms=%d certain=%v before_runes=%d after_runes=%d",
				len(m.found), m.certain, utf8.RuneCountInString(text), utf8.RuneCountInString(kept))
			return kept
		}
		if !heard {
			return text
		}
		next := omniNextSentence(text, m.cut)
		if next <= m.cut || next >= len(text) {
			return text
		}
		rel := omniEchoTailMatch(text[next:], terms, cutOff)
		if rel.cut < 0 {
			return text
		}
		rel.cut += next
		if rel.sentCut >= 0 {
			rel.sentCut += next
		}
		m = rel
	}
}

func omniStrictPromptOrder(idx []int) bool {
	if len(idx) < 2 {
		return false
	}
	for i := 1; i < len(idx); i++ {
		if idx[i] >= idx[i-1] {
			return false
		}
	}
	return true
}

func omniAnalyzeSep(sep []rune) (hasListPunct, hasSentenceEnd bool) {
	for _, r := range sep {
		if strings.ContainsRune(omniEchoSentenceEnds, r) {
			hasSentenceEnd = true
		}
		if strings.ContainsRune(omniEchoListPunct, r) {
			hasListPunct = true
		}
	}
	return hasListPunct, hasSentenceEnd
}

func omniSkipForward(rs []rune, i, end int, set string) int {
	for i < end && strings.ContainsRune(set, rs[i]) {
		i++
	}
	return i
}

func omniRuneByteOffset(rs []rune, runeIdx int) int {
	if runeIdx <= 0 {
		return 0
	}
	return len(string(rs[:runeIdx]))
}

func omniFoldNoSpace(rs []rune) []rune {
	out := make([]rune, 0, len(rs))
	for _, r := range rs {
		if !unicode.IsSpace(r) {
			out = append(out, omniFoldRune(r))
		}
	}
	return out
}

func omniIsShortListItem(seg []rune) bool {
	if len(seg) == 0 || len(seg) > 16 {
		return false
	}
	spaces := 0
	inSpace := false
	for _, r := range seg {
		if unicode.IsSpace(r) {
			if !inSpace {
				spaces++
				inSpace = true
			}
		} else {
			inSpace = false
		}
	}
	return spaces <= 1
}

func omniLooksLikeSingleTerm(seg []rune) bool {
	if len(seg) == 0 || len(seg) > 12 {
		return false
	}
	for _, r := range seg {
		if unicode.IsSpace(r) {
			return false
		}
	}
	s := string(seg)
	for _, marker := range omniEchoClauseMarkers {
		if strings.Contains(s, marker) {
			return false
		}
	}
	return true
}

func omniLooksLikeMutatedTerm(segFolded []rune, priorKeys [][]rune) bool {
	if len(segFolded) < 2 || len(segFolded) > 20 {
		return false
	}
	for _, k := range priorKeys {
		if len(k) < 2 || len(segFolded) > len(k)*2+4 {
			continue
		}
		lcp := 0
		for lcp < len(segFolded) && lcp < len(k) && segFolded[lcp] == k[lcp] {
			lcp++
		}
		lcsuf := 0
		for lcsuf < len(segFolded)-lcp && lcsuf < len(k)-lcp &&
			segFolded[len(segFolded)-1-lcsuf] == k[len(k)-1-lcsuf] {
			lcsuf++
		}
		shared := lcp + lcsuf
		if shared < 2 {
			continue
		}
		hasNonLatin := false
		for i := 0; i < lcp; i++ {
			if !omniLatinWord(k[i]) {
				hasNonLatin = true
				break
			}
		}
		for i := 0; !hasNonLatin && i < lcsuf; i++ {
			if !omniLatinWord(k[len(k)-1-i]) {
				hasNonLatin = true
				break
			}
		}
		if hasNonLatin {
			if shared*2 >= len(k) && shared*3 >= len(segFolded) {
				return true
			}
		} else if shared >= 3 && shared*2 >= max(len(segFolded), len(k)) {
			return true
		}
	}
	return false
}

func omniSpokenTokens(text string) int {
	n := 0
	var word []rune
	flush := func() {
		if len(word) > 0 && !omniEchoFillers[strings.ToLower(string(word))] {
			n++
		}
		word = word[:0]
	}
	for _, r := range text {
		switch {
		case !omniLatinWord(r) && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			flush()
			if !omniEchoFillers[string(r)] {
				n++
			}
		case omniLatinWord(r):
			word = append(word, r)
		default:
			flush()
		}
	}
	flush()
	return n
}

func omniFoldRune(r rune) rune {
	if r >= 0xFF01 && r <= 0xFF5E {
		r -= 0xFEE0
	}
	return unicode.ToLower(r)
}

func omniSkipBack(rs []rune, i int, set string) int {
	for i > 0 && strings.ContainsRune(set, rs[i-1]) {
		i--
	}
	return i
}

func omniMatchBack(folded []rune, end int, key []rune) (int, bool) {
	if len(key) == 0 {
		return 0, false
	}
	i := end
	for k := len(key) - 1; k >= 0; k-- {
		for i > 0 && unicode.IsSpace(folded[i-1]) && k < len(key)-1 {
			i--
		}
		if i == 0 || folded[i-1] != key[k] {
			return 0, false
		}
		i--
	}
	if i > 0 && omniLatinWord(key[0]) && omniLatinWord(folded[i-1]) {
		return 0, false
	}
	return i, true
}

func omniLatinWord(r rune) bool {
	return r < 0x2E80 && (unicode.IsLetter(r) || unicode.IsDigit(r))
}

func omniHeardAgain(plain, kept string, terms []string) bool {
	fold := func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) {
				return -1
			}
			return omniFoldRune(r)
		}, s)
	}
	p, k := fold(plain), fold(kept)
	for _, t := range terms {
		if f := fold(t); f != "" && strings.Count(p, f) > strings.Count(k, f) {
			return true
		}
	}
	return false
}

func omniNextSentence(text string, from int) int {
	rest := text[from:]
	offset := from
	for len(rest) > 0 {
		r, size := utf8.DecodeRuneInString(rest)
		if !strings.ContainsRune(omniEchoSentenceEnds+" \t　", r) {
			break
		}
		rest = rest[size:]
		offset += size
	}
	for len(rest) > 0 {
		r, size := utf8.DecodeRuneInString(rest)
		rest = rest[size:]
		offset += size
		if r == '.' && len(rest) > 0 {
			nextR, _ := utf8.DecodeRuneInString(rest)
			if omniLatinWord(nextR) {
				continue
			}
		}
		if strings.ContainsRune(omniEchoSentenceEnds, r) {
			for len(rest) > 0 {
				r, size = utf8.DecodeRuneInString(rest)
				if !strings.ContainsRune(omniEchoSentenceEnds, r) {
					break
				}
				rest = rest[size:]
				offset += size
			}
			return offset
		}
	}
	return len(text)
}
