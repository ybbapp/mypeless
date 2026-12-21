package pipeline

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/stt"
)

const (
	glossaryPrefix                      = "个人词库与纠错偏好："
	vocabGlossaryParseLimit             = 16384
	polishCoreTermsLimit                = 25
	polishCoreCorrectionsLimit          = 20
	polishExtraRecalledTermsLimit        = 20
	polishExtraRecalledCorrectionsLimit  = 15
	polishRecalledGlossaryRuneLimit      = 720
	polishExtraRecalledGlossaryRuneLimit = 480
	canvasCoreTermsLimit                 = 40
	canvasCoreCorrectionsLimit          = 25
	canvasCorrectionsRuneLimit          = 360
)

type vocabRule struct {
	from   string
	to     string
	pinned bool
}

type vocabTerm struct {
	text    string
	pinned  bool
	aliases []string
}

type vocabCatalog struct {
	corrections []vocabRule
	terms       []vocabTerm
}

func extractVocabCatalog(v domain.Vocabulary) vocabCatalog {
	if v == nil {
		return vocabCatalog{}
	}
	var snap stt.VocabularySnapshot
	hasSnap := false
	if exp, ok := v.(interface{ ExportSnapshot() stt.VocabularySnapshot }); ok {
		snap = exp.ExportSnapshot()
		hasSnap = snap.Terms != nil || snap.Corrections != nil
	}

	if pg, ok := v.(interface{ PromptGlossary(int) string }); ok {
		raw := strings.TrimSpace(pg.PromptGlossary(vocabGlossaryParseLimit))
		if raw == "" {
			return vocabCatalog{}
		}
		body := strings.TrimPrefix(raw, glossaryPrefix)
		var cat vocabCatalog
		for part := range strings.SplitSeq(body, "；") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if from, to, isCorr := strings.Cut(part, "→"); isCorr {
				from = strings.TrimSpace(from)
				to = strings.TrimSpace(to)
				if from == "" || to == "" {
					continue
				}
				pinned := false
				if hasSnap {
					if entry, exists := snap.Corrections[from]; exists {
						pinned = entry.Pinned
					}
				}
				cat.corrections = append(cat.corrections, vocabRule{from: from, to: to, pinned: pinned})
			} else {
				var aliases []string
				pinned := false
				if hasSnap {
					if item, exists := snap.Terms[strings.ToLower(part)]; exists {
						pinned = item.Pinned
						aliases = slices.Clone(item.Aliases)
					}
				}
				cat.terms = append(cat.terms, vocabTerm{text: part, pinned: pinned, aliases: aliases})
			}
		}
		return cat
	}

	// Fallback for mock Vocabulary implementations without PromptGlossary.
	words := v.Words()
	var terms []vocabTerm
	seen := make(map[string]bool, len(words))
	for _, w := range words {
		if w.Card != domain.VocabCardNone {
			continue
		}
		text := strings.TrimSpace(w.Text)
		if text == "" {
			continue
		}
		key := strings.ToLower(text)
		if seen[key] {
			continue
		}
		seen[key] = true
		terms = append(terms, vocabTerm{text: text, pinned: w.Pinned})
	}
	sortVocabTerms(terms)
	return vocabCatalog{terms: terms}
}

func sortVocabRules(rules []vocabRule) {
	slices.SortFunc(rules, func(a, b vocabRule) int {
		if a.pinned != b.pinned {
			if a.pinned {
				return -1
			}
			return 1
		}
		return cmp.Or(
			strings.Compare(strings.ToLower(a.from), strings.ToLower(b.from)),
			strings.Compare(a.from, b.from),
			strings.Compare(a.to, b.to),
		)
	})
}

func sortVocabTerms(terms []vocabTerm) {
	slices.SortFunc(terms, func(a, b vocabTerm) int {
		if a.pinned != b.pinned {
			if a.pinned {
				return -1
			}
			return 1
		}
		return cmp.Or(
			strings.Compare(strings.ToLower(a.text), strings.ToLower(b.text)),
			strings.Compare(a.text, b.text),
		)
	})
}

// StaticPolishGlossary builds a deterministic, snapshot-stable core glossary
// depending solely on v (never on per-utterance text). Keeping it in the system
// prompt preserves byte-identical prefixes and KV cache hits across utterances
// and between BuildPolishPrompt and BuildLivePolishPrompt.
func StaticPolishGlossary(v domain.Vocabulary) string {
	staticCore, _ := SplitPolishGlossary(v, "")
	return staticCore
}

// SplitPolishGlossary separates the vocabulary into:
//   - staticCore: snapshot-stable core glossary for the system prompt (identical
//     for every utterance under the same vocabulary snapshot), and
//   - dynamicExtra: only the per-utterance recalled corrections/terms matched by
//     rawText that are not already covered by staticCore, placed in the user
//     message's <recalled_vocabulary> block. Empty when nothing extra matched.
func SplitPolishGlossary(v domain.Vocabulary, rawText string) (staticCore, dynamicExtra string) {
	if v == nil {
		return "", ""
	}
	if pg, ok := v.(interface{ PromptGlossary(int) string }); ok {
		raw := strings.TrimSpace(pg.PromptGlossary(vocabGlossaryParseLimit))
		if raw != "" && !strings.HasPrefix(raw, glossaryPrefix) {
			if utf8.RuneCountInString(raw) <= polishRecalledGlossaryRuneLimit {
				return raw, ""
			}
			return string([]rune(raw)[:polishRecalledGlossaryRuneLimit]), ""
		}
	}
	cat := extractVocabCatalog(v)
	if len(cat.corrections) == 0 && len(cat.terms) == 0 {
		return "", ""
	}

	coreCorr := cat.corrections[:min(len(cat.corrections), polishCoreCorrectionsLimit)]
	coreTerms := cat.terms[:min(len(cat.terms), polishCoreTermsLimit)]
	_, _, coreRuleFrom, coreTargets, staticCore := selectBudgetedGlossary(
		nil, nil, coreCorr, coreTerms, polishRecalledGlossaryRuneLimit, glossaryPrefix,
	)

	rawLower := strings.ToLower(strings.TrimSpace(rawText))
	if rawLower == "" {
		return staticCore, ""
	}
	rawCompact := compactVocabKey(rawLower)

	var extraCorr []vocabRule
	for _, c := range cat.corrections {
		if len(extraCorr) >= polishExtraRecalledCorrectionsLimit {
			break
		}
		if coreRuleFrom[strings.ToLower(c.from)] {
			continue
		}
		if recallMatchesText(rawLower, rawCompact, c.from) || recallMatchesText(rawLower, rawCompact, c.to) {
			extraCorr = append(extraCorr, c)
		}
	}

	var extraTerms []vocabTerm
	for _, t := range cat.terms {
		if len(extraTerms) >= polishExtraRecalledTermsLimit {
			break
		}
		if coreTargets[strings.ToLower(t.text)] {
			continue
		}
		if termMatchesText(rawLower, rawCompact, t) {
			extraTerms = append(extraTerms, t)
		}
	}
	if len(extraCorr) == 0 && len(extraTerms) == 0 {
		return staticCore, ""
	}

	_, _, _, _, dynamicExtra = selectBudgetedGlossary(
		extraCorr, extraTerms, nil, nil, polishExtraRecalledGlossaryRuneLimit, "",
	)
	return staticCore, dynamicExtra
}

// RecallPolishGlossary builds a bounded, deterministic glossary string tailored
// to rawText: it guarantees any corrections, terms, aliases, or spaced acronyms
// (e.g. "s d k" -> "SDK") matching rawText are included first within budget,
// then fills remaining budget with a compact deterministic core floor (up to 20
// corrections and 25 core words) sorted canonically for prompt-cache stability.
func RecallPolishGlossary(v domain.Vocabulary, rawText string) string {
	if v == nil {
		return ""
	}
	if pg, ok := v.(interface{ PromptGlossary(int) string }); ok {
		raw := strings.TrimSpace(pg.PromptGlossary(vocabGlossaryParseLimit))
		if raw != "" && !strings.HasPrefix(raw, glossaryPrefix) {
			if utf8.RuneCountInString(raw) <= polishRecalledGlossaryRuneLimit {
				return raw
			}
			return string([]rune(raw)[:polishRecalledGlossaryRuneLimit])
		}
	}
	cat := extractVocabCatalog(v)
	if len(cat.corrections) == 0 && len(cat.terms) == 0 {
		return ""
	}

	rawLower := strings.ToLower(strings.TrimSpace(rawText))
	rawCompact := compactVocabKey(rawLower)

	var matchedCorr, coreCorr []vocabRule
	for i, c := range cat.corrections {
		if rawLower != "" && len(matchedCorr) < polishExtraRecalledCorrectionsLimit &&
			(recallMatchesText(rawLower, rawCompact, c.from) || recallMatchesText(rawLower, rawCompact, c.to)) {
			matchedCorr = append(matchedCorr, c)
			continue
		}
		if i < polishCoreCorrectionsLimit {
			coreCorr = append(coreCorr, c)
		}
	}

	var matchedTerms, coreTerms []vocabTerm
	for i, t := range cat.terms {
		if rawLower != "" && len(matchedTerms) < polishExtraRecalledTermsLimit && termMatchesText(rawLower, rawCompact, t) {
			matchedTerms = append(matchedTerms, t)
			continue
		}
		if i < polishCoreTermsLimit {
			coreTerms = append(coreTerms, t)
		}
	}

	_, _, _, _, formatted := selectBudgetedGlossary(matchedCorr, matchedTerms, coreCorr, coreTerms, polishRecalledGlossaryRuneLimit, glossaryPrefix)
	return formatted
}

func selectBudgetedGlossary(matchedRules []vocabRule, matchedTerms []vocabTerm, coreRules []vocabRule, coreTerms []vocabTerm, runeLimit int, prefix string) ([]vocabRule, []vocabTerm, map[string]bool, map[string]bool, string) {
	remaining := runeLimit - utf8.RuneCountInString(prefix)
	if remaining <= 0 {
		return nil, nil, nil, nil, ""
	}

	var chosenRules []vocabRule
	var chosenTerms []vocabTerm
	seenTargets := make(map[string]bool, len(matchedRules)+len(coreRules)+len(matchedTerms)+len(coreTerms))
	seenRuleFrom := make(map[string]bool, len(matchedRules)+len(coreRules))

	tryAddRule := func(r vocabRule) {
		key := strings.ToLower(r.from)
		if seenRuleFrom[key] {
			return
		}
		n := utf8.RuneCountInString(r.from) + 1 + utf8.RuneCountInString(r.to)
		if n > remaining {
			return
		}
		seenRuleFrom[key] = true
		seenTargets[strings.ToLower(r.to)] = true
		chosenRules = append(chosenRules, r)
		remaining -= n + 1
	}
	tryAddTerm := func(t vocabTerm) {
		key := strings.ToLower(t.text)
		if seenTargets[key] {
			return
		}
		n := utf8.RuneCountInString(t.text)
		if n > remaining {
			return
		}
		seenTargets[key] = true
		chosenTerms = append(chosenTerms, t)
		remaining -= n + 1
	}

	// 1. Guarantee matched/recalled entries fit first.
	for _, r := range matchedRules {
		tryAddRule(r)
	}
	for _, t := range matchedTerms {
		tryAddTerm(t)
	}
	// 2. Fill remaining budget with deterministic core floor.
	for _, r := range coreRules {
		tryAddRule(r)
	}
	for _, t := range coreTerms {
		tryAddTerm(t)
	}

	if len(chosenRules) == 0 && len(chosenTerms) == 0 {
		return nil, nil, seenRuleFrom, seenTargets, ""
	}
	sortVocabRules(chosenRules)
	sortVocabTerms(chosenTerms)

	parts := make([]string, 0, len(chosenRules)+len(chosenTerms))
	for _, r := range chosenRules {
		parts = append(parts, r.from+"→"+r.to)
	}
	for _, t := range chosenTerms {
		parts = append(parts, t.text)
	}
	return chosenRules, chosenTerms, seenRuleFrom, seenTargets, prefix + strings.Join(parts, "；")
}

// CanvasVocabPrompt selects bounded, non-overlapping corrections and core words
// for Live Canvas / Buffer developer instructions so terms are never duplicated
// between ScenePrompt and Personal Vocabulary Snapshot.
func CanvasVocabPrompt(v domain.Vocabulary) (correctionsNote string, vocabWords []string) {
	cat := extractVocabCatalog(v)
	if len(cat.corrections) == 0 && len(cat.terms) == 0 {
		return "", nil
	}

	corrCount := min(len(cat.corrections), canvasCoreCorrectionsLimit)
	selectedCorr := slices.Clone(cat.corrections[:corrCount])
	sortVocabRules(selectedCorr)

	coveredTargets := make(map[string]bool, len(selectedCorr))
	var corrParts []string
	remaining := canvasCorrectionsRuneLimit - utf8.RuneCountInString(glossaryPrefix)
	for _, c := range selectedCorr {
		part := c.from + "→" + c.to
		n := utf8.RuneCountInString(part)
		if n > remaining {
			continue
		}
		corrParts = append(corrParts, part)
		remaining -= n + 1
		coveredTargets[strings.ToLower(c.to)] = true
	}
	if len(corrParts) > 0 {
		correctionsNote = glossaryPrefix + strings.Join(corrParts, "；")
	}

	seenWord := make(map[string]bool, canvasCoreTermsLimit)
	for _, t := range cat.terms {
		key := strings.ToLower(t.text)
		if coveredTargets[key] || seenWord[key] {
			continue
		}
		seenWord[key] = true
		vocabWords = append(vocabWords, t.text)
		if len(vocabWords) >= canvasCoreTermsLimit {
			break
		}
	}
	return correctionsNote, vocabWords
}

func termMatchesText(rawLower, rawCompact string, t vocabTerm) bool {
	if recallMatchesText(rawLower, rawCompact, t.text) {
		return true
	}
	for _, alias := range t.aliases {
		if recallMatchesText(rawLower, rawCompact, alias) {
			return true
		}
	}
	return false
}

func recallMatchesText(rawLower, rawCompact, needle string) bool {
	needle = strings.ToLower(strings.TrimSpace(needle))
	if needle == "" || rawLower == "" {
		return false
	}
	if isASCIIOnly(needle) {
		if containsASCIIToken(rawLower, needle) {
			return true
		}
		compactNeedle := compactVocabKey(needle)
		if len(compactNeedle) >= 2 && matchSpacedASCIIToken(rawLower, compactNeedle) {
			return true
		}
		if len(compactNeedle) >= 4 && strings.Contains(rawCompact, compactNeedle) {
			return true
		}
		return false
	}
	if strings.Contains(rawLower, needle) {
		return true
	}
	compactNeedle := compactVocabKey(needle)
	if utf8.RuneCountInString(compactNeedle) >= 2 && strings.Contains(rawCompact, compactNeedle) {
		return true
	}
	// Multi-char CJK terms (e.g. "空中云汇", "合养宠物"): recall if any 2-rune CJK
	// bigram overlaps so single-character homophone misses still pull in the term.
	runes := []rune(compactNeedle)
	if len(runes) >= 3 {
		for i := 0; i+1 < len(runes); i++ {
			if isHanRune(runes[i]) && isHanRune(runes[i+1]) {
				if strings.Contains(rawCompact, string(runes[i:i+2])) {
					return true
				}
			}
		}
	}
	return false
}

func compactVocabKey(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

func isASCIIOnly(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func isASCIIWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_'
}

func isHanRune(r rune) bool {
	return unicode.Is(unicode.Han, r)
}

func containsASCIIToken(lowerText, lowerTerm string) bool {
	if len(lowerTerm) == 0 || len(lowerTerm) > len(lowerText) {
		return false
	}
	start := 0
	for {
		idx := strings.Index(lowerText[start:], lowerTerm)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(lowerTerm)
		leftOK := pos == 0 || !isASCIIWordByte(lowerText[pos-1])
		rightOK := end == len(lowerText) || !isASCIIWordByte(lowerText[end])
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
}

// matchSpacedASCIIToken matches spaced/dotted/hyphenated spellings such as
// "s d k" or "a.p.i" against compact ASCII acronyms like "sdk" or "api"
// while enforcing ASCII word boundaries so "said" never matches "ai".
func matchSpacedASCIIToken(lowerText, compactNeedle string) bool {
	if len(compactNeedle) < 2 || len(compactNeedle) > 12 {
		return false
	}
	n := len(lowerText)
	first := compactNeedle[0]
	for i := 0; i < n; i++ {
		if lowerText[i] != first {
			continue
		}
		if i > 0 && isASCIIWordByte(lowerText[i-1]) {
			continue
		}
		j := i + 1
		k := 1
		for k < len(compactNeedle) && j < n {
			for j < n && (lowerText[j] == ' ' || lowerText[j] == '.' || lowerText[j] == '-' || lowerText[j] == '_') {
				j++
			}
			if j >= n || lowerText[j] != compactNeedle[k] {
				break
			}
			j++
			k++
		}
		if k == len(compactNeedle) && (j == n || !isASCIIWordByte(lowerText[j])) {
			return true
		}
	}
	return false
}
