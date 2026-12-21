package domain

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"
)

// LivePaperEditController defines optional commands for editing the upper
// typewriter paper sheet during live dictation without splitting the unified
// document passed to the agent.
//
// Implementations replace the single underlying live document (such as
// SubtitleDocument or the active partial transcript) with editedFullText while
// preserving the edited prefix against subsequent streaming STT frames.
type LivePaperEditController interface {
	ApplyLivePaperEdit(ctx context.Context, editedFullText string) error
}

const (
	// DefaultTypewriterCarriageLines is the fixed number of bottom live lines
	// displayed in the typewriter carriage before earlier lines feed upward
	// into the paper sheet.
	DefaultTypewriterCarriageLines = 3
	// DefaultTypewriterMaxCols is the visual column width (CJK=2, ASCII=1)
	// matching the floating capsule transcript viewport.
	DefaultTypewriterMaxCols = 60
)

// TypewriterLine describes a single wrapped visual line in the unified live
// document together with its exact byte range [StartByte, EndByte) inside the
// newline-normalized FullText.
type TypewriterLine struct {
	Text      string
	StartByte int
	EndByte   int
}

// TypewriterDocumentView is the pure view-layer partition of one continuous
// document into an optional upper Paper Sheet and a bottom Live Carriage.
//
// When PaperActive is false (TotalLines <= CarriageLimit), PaperLines is empty
// and the capsule stays in compact mode. When PaperActive is true,
// PaperText + JoinSeparator + CarriageText losslessly equals FullText.
type TypewriterDocumentView struct {
	FullText      string
	PaperActive   bool
	TotalLines    int
	CarriageLimit int

	PaperText     string
	JoinSeparator string
	CarriageText  string

	PaperLines    []TypewriterLine
	CarriageLines []TypewriterLine
	SplitByte     int
}

// TypewriterRuneWidth returns the visual column width of r (1 for ASCII/Latin
// and narrow punctuation, 2 for CJK and other wide runes).
func TypewriterRuneWidth(r rune) int {
	switch {
	case r <= 0x7F:
		return 1
	case r >= 0x0080 && r <= 0x024F:
		return 1
	case r == '‘' || r == '’' || r == '“' || r == '”' || r == '·' || r == '–':
		return 1
	default:
		return 2
	}
}

// NormalizeTypewriterText normalizes CRLF and CR line endings to LF.
func NormalizeTypewriterText(raw string) string {
	if !strings.ContainsRune(raw, '\r') {
		return raw
	}
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

// WrapTypewriterLines wraps raw into deterministic visual lines while keeping
// exact byte offsets into NormalizeTypewriterText(raw).
func WrapTypewriterLines(raw string, maxCols int) []TypewriterLine {
	norm := NormalizeTypewriterText(raw)
	if norm == "" {
		return nil
	}

	var allLines []TypewriterLine
	offset := 0
	for offset <= len(norm) {
		relEnd := strings.IndexByte(norm[offset:], '\n')
		var para string
		var nextOffset int
		if relEnd < 0 {
			para = norm[offset:]
			nextOffset = len(norm) + 1
		} else {
			para = norm[offset : offset+relEnd]
			nextOffset = offset + relEnd + 1
		}
		allLines = append(allLines, wrapTypewriterParagraph(para, offset, maxCols)...)
		offset = nextOffset
	}
	return allLines
}

type byteRune struct {
	r     rune
	start int
	end   int
}

func wrapTypewriterParagraph(para string, baseOffset, maxCols int) []TypewriterLine {
	if para == "" {
		return nil
	}

	// Collect runes with exact byte spans relative to the normalized document.
	runes := make([]byteRune, 0, len(para))
	for i := 0; i < len(para); {
		r, sz := utf8.DecodeRuneInString(para[i:])
		runes = append(runes, byteRune{r: r, start: baseOffset + i, end: baseOffset + i + sz})
		i += sz
	}

	start := 0
	for start < len(runes) && (runes[start].r == ' ' || runes[start].r == '\t') {
		start++
	}
	end := len(runes)
	for end > start && (runes[end-1].r == ' ' || runes[end-1].r == '\t') {
		end--
	}
	if start >= end {
		return nil
	}
	runes = runes[start:end]

	var lines []TypewriterLine
	var cur []rune
	curStart := -1
	curEnd := -1
	curCols := 0
	pendingSpace := false

	appendRune := func(br byteRune) {
		if curStart < 0 {
			curStart = br.start
		}
		cur = append(cur, br.r)
		curEnd = br.end
	}

	flush := func() {
		if len(cur) > 0 {
			lines = append(lines, TypewriterLine{
				Text:      string(cur),
				StartByte: curStart,
				EndByte:   curEnd,
			})
			cur = nil
		}
		curStart = -1
		curEnd = -1
		curCols = 0
		pendingSpace = false
	}

	for i := 0; i < len(runes); {
		br := runes[i]
		if br.r == ' ' || br.r == '\t' {
			for i < len(runes) && (runes[i].r == ' ' || runes[i].r == '\t') {
				i++
			}
			if curCols > 0 {
				pendingSpace = true
			}
			continue
		}

		w := TypewriterRuneWidth(br.r)
		if w > 1 {
			i++
			need := w
			if pendingSpace {
				need++
			}
			if maxCols > 0 && curCols > 0 && curCols+need > maxCols {
				flush()
			}
			if pendingSpace {
				cur = append(cur, ' ')
				curCols++
				pendingSpace = false
			}
			appendRune(br)
			curCols += w
			continue
		}

		// Keep contiguous narrow tokens (English words, numbers, identifiers)
		// intact across line wraps unless a single token exceeds maxCols.
		tokStart := i
		for i < len(runes) && runes[i].r != ' ' && runes[i].r != '\t' && TypewriterRuneWidth(runes[i].r) == 1 {
			i++
		}
		token := runes[tokStart:i]
		tokW := len(token)

		if maxCols <= 0 {
			if pendingSpace {
				cur = append(cur, ' ')
				curCols++
				pendingSpace = false
			}
			for _, tb := range token {
				appendRune(tb)
			}
			curCols += tokW
			continue
		}

		if tokW <= maxCols {
			spaceW := 0
			if pendingSpace {
				spaceW = 1
			}
			if curCols > 0 && curCols+spaceW+tokW > maxCols {
				flush()
			}
			if pendingSpace {
				cur = append(cur, ' ')
				curCols++
				pendingSpace = false
			}
			for _, tb := range token {
				appendRune(tb)
			}
			curCols += tokW
			continue
		}

		// Oversized token: start on a fresh line and split at maxCols boundaries.
		if curCols > 0 {
			flush()
		}
		for k := 0; k < tokW; k += maxCols {
			chunkEnd := min(k+maxCols, tokW)
			for _, tb := range token[k:chunkEnd] {
				appendRune(tb)
			}
			curCols = chunkEnd - k
			if chunkEnd < tokW {
				flush()
			}
		}
	}

	if len(cur) > 0 {
		flush()
	}
	return lines
}

// SplitTypewriterDocument partitions one continuous document into an optional
// upper Paper Sheet and a bottom Live Carriage of at most carriageLines lines.
func SplitTypewriterDocument(raw string, maxCols, carriageLines int) TypewriterDocumentView {
	if carriageLines <= 0 {
		carriageLines = DefaultTypewriterCarriageLines
	}
	if maxCols <= 0 {
		maxCols = DefaultTypewriterMaxCols
	}

	norm := NormalizeTypewriterText(raw)
	lines := WrapTypewriterLines(norm, maxCols)
	view := TypewriterDocumentView{
		FullText:      norm,
		TotalLines:    len(lines),
		CarriageLimit: carriageLines,
	}
	if len(lines) == 0 {
		return view
	}
	if len(lines) <= carriageLines {
		view.CarriageLines = lines
		view.CarriageText = norm
		return view
	}

	split := len(lines) - carriageLines
	lastPaper := lines[split-1]
	firstCarriage := lines[split]

	view.PaperActive = true
	view.PaperLines = lines[:split]
	view.CarriageLines = lines[split:]
	view.SplitByte = firstCarriage.StartByte
	view.PaperText = norm[:lastPaper.EndByte]
	view.JoinSeparator = norm[lastPaper.EndByte:firstCarriage.StartByte]
	view.CarriageText = norm[firstCarriage.StartByte:]
	return view
}

// ExtractLiveTailForPaperEdit derives the live speech tail (everything spoken
// after the user's edited paper prefix) from latestFullText while the user is
// editing the paper sheet or while a committed edit is in flight.
//
// It checks lastCommittedPaper first (for debounced edits already reflected in
// latestFullText), then basePaper (before backend reflects the edit), then a
// boundary anchor from baseCarriage (in case background calibration slightly
// adjusted the prefix), and finally falls back to the latest carriage split.
func ExtractLiveTailForPaperEdit(
	latestFullText string,
	basePaper string,
	lastCommittedPaper string,
	baseCarriage string,
	defaultSep string,
	maxCols int,
	carriageLines int,
) (liveTail string, sep string) {
	latest := NormalizeTypewriterText(latestFullText)
	if latest == "" {
		return "", defaultSep
	}

	if lastCommittedPaper != "" {
		committed := NormalizeTypewriterText(lastCommittedPaper)
		if committed != "" && strings.HasPrefix(latest, committed) {
			return splitLeadingSeparator(latest[len(committed):], defaultSep)
		}
	}

	if basePaper != "" {
		base := NormalizeTypewriterText(basePaper)
		if base != "" && strings.HasPrefix(latest, base) {
			return splitLeadingSeparator(latest[len(base):], defaultSep)
		}
	}

	if idx, ok := findCarriageAnchor(latest, NormalizeTypewriterText(baseCarriage), len(NormalizeTypewriterText(basePaper))); ok {
		sepStart := idx
		for sepStart > 0 && isSeparatorByte(latest[sepStart-1]) {
			sepStart--
		}
		sepFound := latest[sepStart:idx]
		if sepFound == "" {
			sepFound = defaultSep
		}
		return latest[idx:], sepFound
	}

	// Fallback when background AI substantially rewrote the prefix: preserve the
	// active bottom carriage tail from the latest document.
	view := SplitTypewriterDocument(latest, maxCols, carriageLines)
	if view.PaperActive {
		if view.JoinSeparator != "" {
			return view.CarriageText, view.JoinSeparator
		}
		return view.CarriageText, defaultSep
	}
	return view.CarriageText, defaultSep
}

func splitLeadingSeparator(rest, fallbackSep string) (tail, sep string) {
	i := 0
	for i < len(rest) && isSeparatorByte(rest[i]) {
		i++
	}
	if i == 0 {
		// Exact adjacency (e.g., CJK text with no space between paper & tail).
		return rest, ""
	}
	return rest[i:], rest[:i]
}

func isSeparatorByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n'
}

func findCarriageAnchor(latest, baseCarriage string, expectedOffset int) (int, bool) {
	trimmed := strings.TrimSpace(baseCarriage)
	if trimmed == "" {
		return 0, false
	}
	runes := []rune(trimmed)
	if len(runes) < 4 {
		return 0, false
	}
	anchorLen := min(len(runes), 16)
	anchor := string(runes[:anchorLen])

	bestIdx := -1
	bestDist := len(latest) + 1
	searchFrom := 0
	for searchFrom < len(latest) {
		rel := strings.Index(latest[searchFrom:], anchor)
		if rel < 0 {
			break
		}
		idx := searchFrom + rel
		dist := idx - expectedOffset
		if dist < 0 {
			dist = -dist
		}
		if dist < bestDist {
			bestDist = dist
			bestIdx = idx
		}
		searchFrom = idx + len(anchor)
	}
	if bestIdx < 0 {
		return 0, false
	}
	return bestIdx, true
}

// MergeLivePaperEdit reassembles the user's edited paper prefix and the live
// speech tail back into one unified continuous document.
func MergeLivePaperEdit(editedPaper, liveTail, sep string) string {
	paper := NormalizeTypewriterText(editedPaper)
	tail := NormalizeTypewriterText(liveTail)
	sep = NormalizeTypewriterText(sep)

	if strings.TrimSpace(paper) == "" {
		return strings.TrimLeft(tail, " \t\n")
	}
	if tail == "" {
		return paper
	}

	lastPaperRune, _ := utf8.DecodeLastRuneInString(paper)
	firstTailRune, _ := utf8.DecodeRuneInString(tail)

	// Respect explicit trailing whitespace/newline in edited paper without
	// duplicating spaces.
	if lastPaperRune == '\n' || lastPaperRune == ' ' || lastPaperRune == '\t' {
		return paper + strings.TrimLeft(tail, " \t")
	}
	if firstTailRune == '\n' || firstTailRune == ' ' || firstTailRune == '\t' {
		return paper + tail
	}

	if sep != "" {
		return paper + sep + tail
	}
	if needsWordBoundarySpace(lastPaperRune, firstTailRune) {
		return paper + " " + tail
	}
	return paper + tail
}

func needsWordBoundarySpace(left, right rune) bool {
	return isASCIIWordRune(left) && isASCIIWordRune(right)
}

func isASCIIWordRune(r rune) bool {
	return r <= 0x7F && (unicode.IsLetter(r) || unicode.IsDigit(r))
}
