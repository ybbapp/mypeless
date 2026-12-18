package stt

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	omniEchoListMarks    = ",，、;；/ \t\n　"
	omniEchoSentenceEnds = "。.!！?？\n…"
)

var omniEchoFillers = map[string]bool{
	"嗯": true, "呃": true, "啊": true, "额": true, "唔": true, "哦": true, "噢": true, "呣": true,
	"um": true, "uh": true, "hmm": true, "mm": true, "ah": true, "er": true, "eh": true,
}

// omniEchoTail finds dictionary terms that Qwen3-ASR may have echoed as one or
// more standalone trailing sentences after the spoken text.
// Speech that naturally ends with a term inside a sentence ("我们用 Omni。")
// does not match. cut < 0 means no echo tail was detected.
// certain is true when at least two distinct terms appear in prompt order.
func omniEchoTail(text string, terms []string, cutOff bool) (cut int, found []string, certain bool) {
	if strings.TrimSpace(text) == "" || len(terms) == 0 {
		return -1, nil, false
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
	validCut, validCount := -1, 0
	for {
		best, bestStart := -1, 0
		for i, k := range keys {
			if s, ok := omniMatchBack(folded, pos, k); ok && (best < 0 || len(k) > len(keys[best])) {
				best, bestStart = i, s
			}
		}
		if best < 0 {
			break
		}
		idx = append(idx, best)
		c := omniSkipBack(rs, bestStart, " \t　")
		if c == 0 || strings.ContainsRune(omniEchoSentenceEnds, rs[c-1]) {
			validCut, validCount = c, len(idx)
		}
		next := omniSkipBack(rs, bestStart, sepMarks)
		if next == bestStart {
			break
		}
		pos = next
	}
	if validCount == 0 {
		return -1, nil, false
	}
	idx = idx[:validCount]
	certain = len(idx) >= 2
	found = make([]string, len(idx))
	for i, f := range idx {
		found[len(idx)-1-i] = terms[f]
		if i > 0 && f >= idx[i-1] {
			certain = false
		}
	}
	if validCut == 0 {
		return 0, found, certain
	}
	return len(string(rs[:validCut])), found, certain
}

// trimOmniEcho performs evidence-based dictionary echo trimming.
// Normal text without a standalone trailing term sentence returns immediately
// with zero extra requests.
func trimOmniEcho(ctx context.Context, text string, cutOff bool, terms []string, recheck func(context.Context) (string, error)) string {
	cut, found, certain := omniEchoTail(text, terms, cutOff)
	if cut < 0 {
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
		kept := strings.TrimSpace(text[:cut])
		drop := certain
		heard := err == nil && omniHeardAgain(plain, kept, found)
		switch {
		case err != nil:
		case heard:
			drop = false
		case !certain:
			said := 0
			for _, f := range found {
				said += omniSpokenTokens(f)
			}
			drop = 2*omniSpokenTokens(plain) < 2*omniSpokenTokens(kept)+said
		}
		if drop {
			return kept
		}
		if !heard {
			return text
		}
		next := omniNextSentence(text, cut)
		if next <= cut || next >= len(text) {
			return text
		}
		relCut, relFound, relCertain := omniEchoTail(text[next:], terms, cutOff)
		if relCut < 0 {
			return text
		}
		cut, found, certain = next+relCut, relFound, relCertain
	}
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
