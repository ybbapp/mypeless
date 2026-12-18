package canvas

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
)

var mixedTokenRe = regexp.MustCompile(`[A-Za-z0-9_.\-+]+|\s+|.`)

// TokenizeMixed splits text into ASCII identifiers/numbers/versions, whitespace
// runs, and individual runes (ideal for mixed Chinese/English subtitle diffs).
func TokenizeMixed(text string) []string {
	if text == "" {
		return nil
	}
	return mixedTokenRe.FindAllString(text, -1)
}

// TokenDiffOp describes one edit operation between two tokenized strings.
type TokenDiffOp struct {
	Type string // "equal" | "replace" | "delete" | "insert"
	Old  string
	New  string
}

// CorrectionHighlight records a token-level correction span with animation metadata.
type CorrectionHighlight struct {
	Text      string
	Original  string
	Source    domain.CanvasTermSource
	OpSeq     uint64
	CreatedMS int64
}

// ComputeTokenDiff computes token-level diff ops and newly changed correction
// highlights between oldText and newText.
func ComputeTokenDiff(oldText, newText string) ([]TokenDiffOp, []CorrectionHighlight) {
	if oldText == newText {
		if newText == "" {
			return nil, nil
		}
		return []TokenDiffOp{{Type: "equal", Old: oldText, New: newText}}, nil
	}
	a := TokenizeMixed(oldText)
	b := TokenizeMixed(newText)
	ops := diffTokens(a, b)

	var highlights []CorrectionHighlight
	for _, op := range ops {
		if op.Type != "replace" {
			continue
		}
		o := strings.TrimSpace(op.Old)
		n := strings.TrimSpace(op.New)
		if o != "" && n != "" && o != n {
			highlights = append(highlights, CorrectionHighlight{
				Text:     n,
				Original: o,
			})
		}
	}
	return ops, highlights
}

func diffTokens(a, b []string) []TokenDiffOp {
	// Trim common prefix and suffix to keep the LCS table small.
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	endA, endB := len(a), len(b)
	for endA > prefix && endB > prefix && a[endA-1] == b[endB-1] {
		endA--
		endB--
	}

	var ops []TokenDiffOp
	if prefix > 0 {
		s := strings.Join(a[:prefix], "")
		ops = append(ops, TokenDiffOp{Type: "equal", Old: s, New: s})
	}

	midA := a[prefix:endA]
	midB := b[prefix:endB]

	// Guard against pathological quadratic memory on huge segments.
	if len(midA)*len(midB) > 65536 {
		if len(midA) > 0 && len(midB) > 0 {
			ops = append(ops, TokenDiffOp{Type: "replace", Old: strings.Join(midA, ""), New: strings.Join(midB, "")})
		} else if len(midA) > 0 {
			ops = append(ops, TokenDiffOp{Type: "delete", Old: strings.Join(midA, "")})
		} else if len(midB) > 0 {
			ops = append(ops, TokenDiffOp{Type: "insert", New: strings.Join(midB, "")})
		}
	} else if len(midA) == 0 && len(midB) > 0 {
		ops = append(ops, TokenDiffOp{Type: "insert", New: strings.Join(midB, "")})
	} else if len(midB) == 0 && len(midA) > 0 {
		ops = append(ops, TokenDiffOp{Type: "delete", Old: strings.Join(midA, "")})
	} else if len(midA) > 0 && len(midB) > 0 {
		ops = append(ops, lcsDiffOps(midA, midB)...)
	}

	if endA < len(a) {
		s := strings.Join(a[endA:], "")
		ops = append(ops, TokenDiffOp{Type: "equal", Old: s, New: s})
	}
	return ops
}

func lcsDiffOps(a, b []string) []TokenDiffOp {
	m, n := len(a), len(b)
	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	var ops []TokenDiffOp
	var oldBuf, newBuf strings.Builder
	flush := func() {
		o, nw := oldBuf.String(), newBuf.String()
		oldBuf.Reset()
		newBuf.Reset()
		switch {
		case o != "" && nw != "":
			ops = append(ops, TokenDiffOp{Type: "replace", Old: o, New: nw})
		case o != "":
			ops = append(ops, TokenDiffOp{Type: "delete", Old: o})
		case nw != "":
			ops = append(ops, TokenDiffOp{Type: "insert", New: nw})
		}
	}

	i, j := 0, 0
	for i < m || j < n {
		if i < m && j < n && a[i] == b[j] {
			flush()
			var eq strings.Builder
			for i < m && j < n && a[i] == b[j] {
				eq.WriteString(a[i])
				i++
				j++
			}
			s := eq.String()
			ops = append(ops, TokenDiffOp{Type: "equal", Old: s, New: s})
			continue
		}
		if i < m && (j == n || dp[i+1][j] >= dp[i][j+1]) {
			oldBuf.WriteString(a[i])
			i++
		} else {
			newBuf.WriteString(b[j])
			j++
		}
	}
	flush()
	return ops
}

type spanStyle struct {
	kind      string
	priority  int
	source    domain.CanvasTermSource
	original  string
	opSeq     uint64
	createdMS int64
}

const (
	prioText       = 1
	prioTerm       = 2
	prioCorrection = 3
)

func (s spanStyle) equal(o spanStyle) bool {
	return s.kind == o.kind &&
		s.source == o.source &&
		s.original == o.original &&
		s.opSeq == o.opSeq &&
		s.createdMS == o.createdMS
}

// BuildSpans projects a segment's DisplayText into ordered rendering spans with
// strict priority: correction (with OpSeq/CreatedMS) > term (with Source) > raw > text.
func BuildSpans(seg domain.SubtitleSegment, vocab *VocabMatcher, corrHighlights []CorrectionHighlight) []domain.CanvasSpan {
	text := seg.DisplayText
	if text == "" {
		return nil
	}
	if seg.State == domain.SegmentListening {
		return []domain.CanvasSpan{{Text: text, Kind: "raw"}}
	}

	// Map each byte offset to rune index for exact range projection.
	byteToRune := make([]int, len(text)+1)
	runeCount := 0
	for i, r := range text {
		byteToRune[i] = runeCount
		w := utf8.RuneLen(r)
		for k := 1; k < w; k++ {
			byteToRune[i+k] = runeCount
		}
		runeCount++
	}
	byteToRune[len(text)] = runeCount

	styles := make([]spanStyle, runeCount)
	for i := range styles {
		styles[i] = spanStyle{kind: "text", priority: prioText}
	}

	apply := func(needle string, st spanStyle) {
		if needle == "" {
			return
		}
		for _, rng := range FindAllTermRanges(text, needle) {
			rs, re := byteToRune[rng[0]], byteToRune[rng[1]]
			for i := rs; i < re && i < len(styles); i++ {
				if st.priority > styles[i].priority {
					styles[i] = st
				} else if st.priority == styles[i].priority && st.priority == prioTerm && st.source == domain.TermSourceVocab {
					// Prefer explicit vocab source on ties.
					styles[i] = st
				}
			}
		}
	}

	// Priority 2a: vocab snapshot matches.
	if vocab != nil {
		for _, ann := range vocab.Match(text) {
			apply(ann.Text, spanStyle{
				kind:     "term",
				priority: prioTerm,
				source:   domain.TermSourceVocab,
			})
		}
	}

	// Priority 2b & 3a: segment term annotations.
	for _, ann := range seg.Terms {
		if ann.Kind == domain.TermKindCorrection {
			apply(ann.Text, spanStyle{
				kind:     "correction",
				priority: prioCorrection,
				source:   ann.Source,
				original: ann.Original,
			})
		} else {
			src := ann.Source
			if src == "" {
				src = domain.TermSourceInferred
			}
			apply(ann.Text, spanStyle{
				kind:     "term",
				priority: prioTerm,
				source:   src,
			})
		}
	}

	// Priority 3b: active diff correction highlights (carry OpSeq + CreatedMS).
	for _, ch := range corrHighlights {
		st := spanStyle{
			kind:      "correction",
			priority:  prioCorrection,
			source:    ch.Source,
			original:  ch.Original,
			opSeq:     ch.OpSeq,
			createdMS: ch.CreatedMS,
		}
		for _, rng := range FindAllTermRanges(text, ch.Text) {
			rs, re := byteToRune[rng[0]], byteToRune[rng[1]]
			for i := rs; i < re && i < len(styles); i++ {
				// Always let highlights with animation metadata upgrade un-sequenced corrections.
				if st.priority > styles[i].priority ||
					(st.priority == styles[i].priority && st.opSeq > styles[i].opSeq) {
					styles[i] = st
				}
			}
		}
	}

	runes := []rune(text)
	spans := make([]domain.CanvasSpan, 0, 4)
	curStart := 0
	curStyle := styles[0]
	for i := 1; i < runeCount; i++ {
		if !styles[i].equal(curStyle) {
			spans = append(spans, domain.CanvasSpan{
				Text:      string(runes[curStart:i]),
				Kind:      curStyle.kind,
				Source:    curStyle.source,
				Original:  curStyle.original,
				OpSeq:     curStyle.opSeq,
				CreatedMS: curStyle.createdMS,
			})
			curStart = i
			curStyle = styles[i]
		}
	}
	spans = append(spans, domain.CanvasSpan{
		Text:      string(runes[curStart:]),
		Kind:      curStyle.kind,
		Source:    curStyle.source,
		Original:  curStyle.original,
		OpSeq:     curStyle.opSeq,
		CreatedMS: curStyle.createdMS,
	})
	return spans
}

func truncateDiffPreview(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes])
}
