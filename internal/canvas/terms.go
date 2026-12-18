// Package canvas implements the live editable subtitle canvas kernel,
// feed segmentation policy, single-flight coalesced orchestrator, and
// dual agent drivers (Codex app-server and OpenAI-compatible tool-calling API).
package canvas

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
)

// MaxLearnableTerms caps the number of inferred terms/corrections extracted per
// dictation session to prevent accidental vocabulary pollution.
const MaxLearnableTerms = 6

type vocabEntry struct {
	text    string
	lower   string
	isASCII bool
}

// VocabMatcher matches text against an immutable snapshot of personal vocabulary
// words so prompt prefixes and live highlighting stay fast and deterministic.
type VocabMatcher struct {
	entries []vocabEntry
	words   []string // sorted deterministically for prompt instructions
}

// NewVocabMatcher builds a matcher from domain.VocabularyWord items.
func NewVocabMatcher(words []domain.VocabularyWord) *VocabMatcher {
	raw := make([]string, 0, len(words))
	for _, w := range words {
		if t := strings.TrimSpace(w.Text); t != "" {
			raw = append(raw, t)
		}
	}
	return NewVocabMatcherStrings(raw)
}

// NewVocabMatcherStrings builds a matcher from plain vocabulary term strings.
func NewVocabMatcherStrings(words []string) *VocabMatcher {
	seen := make(map[string]bool, len(words))
	entries := make([]vocabEntry, 0, len(words))
	promptWords := make([]string, 0, len(words))

	for _, w := range words {
		w = strings.TrimSpace(w)
		if w == "" || utf8.RuneCountInString(w) < 2 {
			continue
		}
		lower := strings.ToLower(w)
		if seen[lower] {
			continue
		}
		seen[lower] = true
		entries = append(entries, vocabEntry{
			text:    w,
			lower:   lower,
			isASCII: isASCIIWord(w),
		})
		promptWords = append(promptWords, w)
	}

	// Deterministic order for prompt caching: canonical lowercase then original.
	slices.SortFunc(promptWords, func(a, b string) int {
		if c := strings.Compare(strings.ToLower(a), strings.ToLower(b)); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})

	// Match longest terms first so compound names win over substrings.
	slices.SortFunc(entries, func(a, b vocabEntry) int {
		la, lb := utf8.RuneCountInString(a.text), utf8.RuneCountInString(b.text)
		if la != lb {
			return lb - la
		}
		return strings.Compare(a.lower, b.lower)
	})

	return &VocabMatcher{
		entries: entries,
		words:   promptWords,
	}
}

// Words returns a deterministic sorted copy of vocabulary terms for prompts.
func (m *VocabMatcher) Words() []string {
	if m == nil || len(m.words) == 0 {
		return nil
	}
	out := make([]string, len(m.words))
	copy(out, m.words)
	return out
}

// Match returns vocab-sourced term annotations found inside text.
func (m *VocabMatcher) Match(text string) []domain.CanvasTermAnnotation {
	if m == nil || len(m.entries) == 0 || text == "" {
		return nil
	}
	lowerText := strings.ToLower(text)
	var out []domain.CanvasTermAnnotation
	seen := make(map[string]bool)

	for _, entry := range m.entries {
		if seen[entry.lower] {
			continue
		}
		if findTermSpan(text, lowerText, entry.lower, entry.isASCII) {
			seen[entry.lower] = true
			out = append(out, domain.CanvasTermAnnotation{
				Text:   entry.text,
				Kind:   domain.TermKindProperNoun,
				Source: domain.TermSourceVocab,
			})
		}
	}
	return out
}

func isASCIIWord(s string) bool {
	for _, r := range s {
		if r >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func isASCIITokenChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func findTermSpan(orig, lowerOrig, lowerTerm string, ascii bool) bool {
	if !ascii {
		return strings.Contains(orig, lowerTerm) || strings.Contains(lowerOrig, lowerTerm)
	}
	start := 0
	for {
		idx := strings.Index(lowerOrig[start:], lowerTerm)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(lowerTerm)
		leftOK := pos == 0 || !isASCIITokenChar(lowerOrig[pos-1])
		rightOK := end == len(lowerOrig) || !isASCIITokenChar(lowerOrig[end])
		if leftOK && rightOK {
			return true
		}
		start = pos + len(lowerTerm)
	}
}

// FindAllTermRanges returns non-overlapping byte ranges [start, end) in text
// where term appears. ASCII terms enforce token boundaries.
func FindAllTermRanges(text, term string) [][2]int {
	if text == "" || term == "" {
		return nil
	}
	ascii := isASCIIWord(term)
	lowerText := strings.ToLower(text)
	lowerTerm := strings.ToLower(term)
	if len(lowerText) != len(text) {
		// Fall back to exact case match if lowercasing changed byte length.
		var exact [][2]int
		pos := 0
		for {
			idx := strings.Index(text[pos:], term)
			if idx < 0 {
				break
			}
			s := pos + idx
			e := s + len(term)
			if !ascii || ((s == 0 || !isASCIITokenChar(text[s-1])) && (e == len(text) || !isASCIITokenChar(text[e]))) {
				exact = append(exact, [2]int{s, e})
				pos = e
			} else {
				pos = s + 1
			}
		}
		return exact
	}
	var ranges [][2]int
	pos := 0
	for pos <= len(lowerText)-len(lowerTerm) {
		idx := strings.Index(lowerText[pos:], lowerTerm)
		if idx < 0 {
			break
		}
		s := pos + idx
		e := s + len(lowerTerm)
		leftOK := !ascii || s == 0 || !isASCIITokenChar(lowerText[s-1])
		rightOK := !ascii || e == len(lowerText) || !isASCIITokenChar(lowerText[e])
		if leftOK && rightOK {
			ranges = append(ranges, [2]int{s, e})
			pos = e
		} else {
			pos = s + 1
		}
	}
	return ranges
}

var fillerCorrectionWords = map[string]bool{
	"呃": true, "嗯": true, "啊": true, "哦": true, "哎": true, "额": true,
	"那个": true, "就是": true, "然后": true, "对吧": true, "这个": true,
	"um": true, "uh": true, "er": true, "ah": true, "like": true, "well": true,
}

func isValidLearnableWord(word string) bool {
	word = strings.TrimSpace(word)
	n := utf8.RuneCountInString(word)
	if n < 2 || n > 32 {
		return false
	}
	if fillerCorrectionWords[strings.ToLower(word)] {
		return false
	}
	hasMeaningful := false
	for _, r := range word {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			hasMeaningful = true
		}
		if unicode.IsControl(r) || r == '\n' || r == '\r' {
			return false
		}
	}
	return hasMeaningful
}

// ExtractLearnable extracts safe inferred terms and correction pairs from final
// edited/committed segments for asynchronous vocabulary feedback.
// It ignores vocab-sourced hits, deleted/listening segments, missing words,
// filler words, and caps the total returned items at MaxLearnableTerms (6).
func ExtractLearnable(segments []domain.SubtitleSegment) (terms []string, corrections map[string]string) {
	seenTerms := make(map[string]bool)
	seenCorr := make(map[string]bool)
	total := 0

	for _, seg := range segments {
		if seg.State != domain.SegmentEdited && seg.State != domain.SegmentCommitted {
			continue
		}
		if seg.DisplayText == "" {
			continue
		}
		for _, ann := range seg.Terms {
			if total >= MaxLearnableTerms {
				return terms, corrections
			}
			if ann.Source != domain.TermSourceInferred {
				continue
			}
			text := strings.TrimSpace(ann.Text)
			if !isValidLearnableWord(text) {
				continue
			}
			if len(FindAllTermRanges(seg.DisplayText, text)) == 0 {
				continue
			}
			lowerText := strings.ToLower(text)

			if ann.Kind == domain.TermKindCorrection {
				orig := strings.TrimSpace(ann.Original)
				if orig == "" || orig == text || strings.EqualFold(orig, text) || !isValidLearnableWord(orig) {
					continue
				}
				key := strings.ToLower(orig) + "\x00" + lowerText
				if seenCorr[key] {
					continue
				}
				if corrections == nil {
					corrections = make(map[string]string)
				}
				corrections[orig] = text
				seenCorr[key] = true
				total++
				continue
			}

			if ann.Kind == domain.TermKindProperNoun {
				if seenTerms[lowerText] {
					continue
				}
				seenTerms[lowerText] = true
				terms = append(terms, text)
				total++
			}
		}
	}
	return terms, corrections
}
