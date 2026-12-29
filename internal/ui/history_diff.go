package ui

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

type diffOp int

const (
	diffEqual diffOp = iota
	diffDelete
	diffInsert
)

type diffSegment struct {
	Op   diffOp
	Text string
}

// tokenizeForDiff splits mixed CJK/ASCII text into natural diff units:
// ASCII word/identifier tokens stay intact, whitespace runs stay together,
// and CJK characters and punctuation become individual tokens.
func tokenizeForDiff(s string) []string {
	if s == "" {
		return nil
	}
	var tokens []string
	var buf strings.Builder
	mode := 0 // 0=none, 1=ascii-word, 2=space
	flush := func() {
		if buf.Len() > 0 {
			tokens = append(tokens, buf.String())
			buf.Reset()
		}
		mode = 0
	}
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			if mode != 2 {
				flush()
				mode = 2
			}
			buf.WriteRune(r)
		case r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '\''):
			if mode != 1 {
				flush()
				mode = 1
			}
			buf.WriteRune(r)
		default:
			flush()
			tokens = append(tokens, string(r))
		}
	}
	flush()
	return tokens
}

// computeWordDiff computes a lightweight pure-Go LCS diff between raw and polished text.
func computeWordDiff(raw, polished string) []diffSegment {
	if raw == polished {
		if raw == "" {
			return nil
		}
		return []diffSegment{{Op: diffEqual, Text: raw}}
	}
	a := tokenizeForDiff(raw)
	b := tokenizeForDiff(polished)
	if len(a) == 0 {
		return []diffSegment{{Op: diffInsert, Text: polished}}
	}
	if len(b) == 0 {
		return []diffSegment{{Op: diffDelete, Text: raw}}
	}

	// Trim common prefix and suffix to keep the DP table tiny.
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}

	var segs []diffSegment
	appendSeg := func(op diffOp, text string) {
		if text == "" {
			return
		}
		if n := len(segs); n > 0 && segs[n-1].Op == op {
			segs[n-1].Text += text
			return
		}
		segs = append(segs, diffSegment{Op: op, Text: text})
	}

	if prefix > 0 {
		appendSeg(diffEqual, strings.Join(a[:prefix], ""))
	}

	midA := a[prefix : len(a)-suffix]
	midB := b[prefix : len(b)-suffix]

	if len(midA) == 0 {
		appendSeg(diffInsert, strings.Join(midB, ""))
	} else if len(midB) == 0 {
		appendSeg(diffDelete, strings.Join(midA, ""))
	} else if len(midA)*len(midB) > 250000 {
		// Guard against quadratic blowup on huge transcripts.
		appendSeg(diffDelete, strings.Join(midA, ""))
		appendSeg(diffInsert, strings.Join(midB, ""))
	} else {
		n, m := len(midA), len(midB)
		cols := m + 1
		dp := make([]int, (n+1)*cols)
		for i := n - 1; i >= 0; i-- {
			row := i * cols
			nextRow := (i + 1) * cols
			for j := m - 1; j >= 0; j-- {
				if midA[i] == midB[j] {
					dp[row+j] = dp[nextRow+j+1] + 1
				} else if dp[nextRow+j] >= dp[row+j+1] {
					dp[row+j] = dp[nextRow+j]
				} else {
					dp[row+j] = dp[row+j+1]
				}
			}
		}
		i, j := 0, 0
		for i < n && j < m {
			if midA[i] == midB[j] {
				appendSeg(diffEqual, midA[i])
				i++
				j++
			} else if dp[(i+1)*cols+j] >= dp[i*cols+j+1] {
				appendSeg(diffDelete, midA[i])
				i++
			} else {
				appendSeg(diffInsert, midB[j])
				j++
			}
		}
		for ; i < n; i++ {
			appendSeg(diffDelete, midA[i])
		}
		for ; j < m; j++ {
			appendSeg(diffInsert, midB[j])
		}
	}

	if suffix > 0 {
		appendSeg(diffEqual, strings.Join(a[len(a)-suffix:], ""))
	}
	return segs
}

func buildDiffSpans(segs []diffSegment) (rawSpans, polishedSpans []mygoui.Span, hasChanges bool) {
	delStyle := style.Of(
		style.TextColor(style.LightDark(lightTokens.Danger, darkTokens.Danger)),
		style.Background(style.LightDark(lightTokens.DangerSoft, darkTokens.DangerSoft)),
		style.Strikethrough(true),
		style.Padding(0, 2),
		style.Radius(3),
	)
	insStyle := style.Of(
		style.TextColor(style.LightDark(lightTokens.Success, darkTokens.Success)),
		style.Background(style.LightDark(lightTokens.SuccessSoft, darkTokens.SuccessSoft)),
		style.FontWeight(style.Medium),
		style.Padding(0, 2),
		style.Radius(3),
	)
	eqStyle := style.Of(style.TextColor(style.Palette.TextMuted))

	for _, seg := range segs {
		switch seg.Op {
		case diffEqual:
			rawSpans = append(rawSpans, mygoui.Span{Text: seg.Text, Style: eqStyle})
			polishedSpans = append(polishedSpans, mygoui.Span{Text: seg.Text, Style: eqStyle})
		case diffDelete:
			hasChanges = true
			rawSpans = append(rawSpans, mygoui.Span{Text: seg.Text, Style: delStyle})
		case diffInsert:
			hasChanges = true
			polishedSpans = append(polishedSpans, mygoui.Span{Text: seg.Text, Style: insStyle})
		}
	}
	return rawSpans, polishedSpans, hasChanges
}

func trimCorrectionEdge(s string) string {
	return strings.TrimFunc(strings.TrimSpace(s), func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r)
	})
}

func hasSubstantiveRune(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// suggestCorrectionPair extracts the first concise word/phrase substitution from
// a raw -> polished diff so the inline "Add correction" form prefills smartly
// while leaving heavy full-sentence rewrites blank for manual entry.
func suggestCorrectionPair(raw, polished string) (from, to string) {
	if strings.TrimSpace(raw) == "" || strings.TrimSpace(polished) == "" || strings.TrimSpace(raw) == strings.TrimSpace(polished) {
		return "", ""
	}
	segs := computeWordDiff(raw, polished)
	for i := 0; i < len(segs); i++ {
		if segs[i].Op != diffDelete {
			continue
		}
		var delBuf, insBuf strings.Builder
		j := i
		for j < len(segs) && segs[j].Op != diffEqual {
			switch segs[j].Op {
			case diffDelete:
				delBuf.WriteString(segs[j].Text)
			case diffInsert:
				insBuf.WriteString(segs[j].Text)
			}
			j++
		}
		i = j - 1
		candFrom := trimCorrectionEdge(delBuf.String())
		candTo := trimCorrectionEdge(insBuf.String())
		if candFrom == "" || candTo == "" || candFrom == candTo {
			continue
		}
		if !hasSubstantiveRune(candFrom) || !hasSubstantiveRune(candTo) {
			continue
		}
		if utf8.RuneCountInString(candFrom) > 20 || utf8.RuneCountInString(candTo) > 20 {
			continue
		}
		return candFrom, candTo
	}
	return "", ""
}

func historyDateGroupKey(at, now time.Time) string {
	if at.IsZero() {
		return "unknown"
	}
	if now.IsZero() {
		now = time.Now()
	}
	loc := now.Location()
	if loc == nil {
		loc = time.Local
	}
	return at.In(loc).Format(time.DateOnly)
}

func historyDateGroupLabel(tr *i18n.Translator, lang domain.Language, at, now time.Time) string {
	if at.IsZero() {
		return ""
	}
	if now.IsZero() {
		now = time.Now()
	}
	loc := now.Location()
	if loc == nil {
		loc = time.Local
	}
	localAt := at.In(loc)
	localNow := now.In(loc)

	y1, m1, d1 := localAt.Date()
	y2, m2, d2 := localNow.Date()
	if y1 == y2 && m1 == m2 && d1 == d2 {
		return t(tr, lang, "history.today")
	}
	yesterday := localNow.AddDate(0, 0, -1)
	yy, ym, yd := yesterday.Date()
	if y1 == yy && m1 == ym && d1 == yd {
		return t(tr, lang, "history.yesterday")
	}
	if y1 == y2 {
		return localAt.Format("01-02")
	}
	return localAt.Format("2006-01-02")
}
