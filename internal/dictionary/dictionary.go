// Package dictionary implements phrase correction and dictionary import/export.
package dictionary

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/ybbapp/mypeless/internal/domain"
)

// MaxImportBytes bounds dictionary import inputs to 1 MiB.
const MaxImportBytes = 1 << 20

var csvHeader = []string{
	"type",
	"word",
	"pronunciation",
	"wrong_phrase",
	"correct_phrase",
	"enabled",
	"category",
	"weight",
	"aliases",
}

// ImportResult holds validated dictionary items and import diagnostics.
type ImportResult struct {
	File   domain.DictionaryFile
	Report domain.DictionaryImportReport
}

type compiledRule struct {
	pattern     []rune
	replacement string
	order       int
}

// ApplyCorrections applies enabled correction rules in a single left-to-right
// pass, preferring longer patterns first to avoid cascading replacements while
// respecting word boundaries for spaced scripts and case-insensitive matching.
func ApplyCorrections(text string, rules []domain.CorrectionRule) string {
	if text == "" || len(rules) == 0 {
		return text
	}

	compiled := make([]compiledRule, 0, len(rules))
	for i, r := range rules {
		if !r.Enabled || strings.TrimSpace(r.Pattern) == "" {
			continue
		}
		compiled = append(compiled, compiledRule{
			pattern:     []rune(r.Pattern),
			replacement: r.Replacement,
			order:       i,
		})
	}
	if len(compiled) == 0 {
		return text
	}

	sort.SliceStable(compiled, func(i, j int) bool {
		if len(compiled[i].pattern) != len(compiled[j].pattern) {
			return len(compiled[i].pattern) > len(compiled[j].pattern)
		}
		return compiled[i].order < compiled[j].order
	})

	runes := []rune(text)
	var out strings.Builder
	out.Grow(len(text))

	for i := 0; i < len(runes); {
		matched, rule := matchRuleAt(runes, i, compiled)
		if matched {
			out.WriteString(rule.replacement)
			i += len(rule.pattern)
			continue
		}
		out.WriteRune(runes[i])
		i++
	}
	return out.String()
}

func matchRuleAt(runes []rune, pos int, rules []compiledRule) (bool, compiledRule) {
	var foldMatch *compiledRule
	foldLen := -1

	for idx := range rules {
		rule := &rules[idx]
		patLen := len(rule.pattern)
		if foldMatch != nil && patLen < foldLen {
			// All longer rules have been checked; return the best fold match.
			return true, *foldMatch
		}
		if pos+patLen > len(runes) {
			continue
		}
		if !hasWordBoundaries(runes, pos, patLen, rule.pattern) {
			continue
		}
		exact, fold := matchRunes(runes[pos:pos+patLen], rule.pattern)
		if exact {
			return true, *rule
		}
		if fold && foldMatch == nil {
			foldMatch = rule
			foldLen = patLen
		}
	}

	if foldMatch != nil {
		return true, *foldMatch
	}
	return false, compiledRule{}
}

func matchRunes(slice, pattern []rune) (exact bool, fold bool) {
	exact = true
	for i := range pattern {
		a, b := slice[i], pattern[i]
		if a == b {
			continue
		}
		exact = false
		if unicode.ToLower(a) != unicode.ToLower(b) && unicode.ToUpper(a) != unicode.ToUpper(b) {
			return false, false
		}
	}
	return exact, true
}

func hasWordBoundaries(runes []rune, pos, patLen int, pattern []rune) bool {
	if isBoundaryWordRune(pattern[0]) && pos > 0 && isBoundaryWordRune(runes[pos-1]) {
		return false
	}
	end := pos + patLen
	if isBoundaryWordRune(pattern[patLen-1]) && end < len(runes) && isBoundaryWordRune(runes[end]) {
		return false
	}
	return true
}

func isBoundaryWordRune(r rune) bool {
	if r == '_' || unicode.IsDigit(r) {
		return true
	}
	if !unicode.IsLetter(r) {
		return false
	}
	return !unicode.Is(unicode.Han, r) &&
		!unicode.Is(unicode.Hiragana, r) &&
		!unicode.Is(unicode.Katakana, r) &&
		!unicode.Is(unicode.Thai, r)
}

// Import parses and validates a dictionary payload in JSON, CSV, or TXT format.
func Import(format domain.DictionaryFormat, r io.Reader) (ImportResult, error) {
	return ImportAgainst(format, r, domain.DictionaryFile{})
}

// ImportAgainst parses and validates a dictionary payload while deduplicating
// against existing entries as well as duplicates inside the payload itself.
func ImportAgainst(format domain.DictionaryFormat, r io.Reader, existing domain.DictionaryFile) (ImportResult, error) {
	if r == nil {
		return ImportResult{}, fmt.Errorf("%w: nil reader", domain.ErrInvalidConfig)
	}

	data, err := io.ReadAll(io.LimitReader(r, MaxImportBytes+1))
	if err != nil {
		return ImportResult{}, err
	}
	if len(data) > MaxImportBytes {
		return ImportResult{}, fmt.Errorf("%w: dictionary import exceeds 1 MiB", domain.ErrInvalidConfig)
	}
	data = bytes.TrimPrefix(data, []byte("\xEF\xBB\xBF"))

	dedup := newDeduplicator(existing)

	switch format {
	case domain.DictionaryJSON:
		return importJSON(data, dedup)
	case domain.DictionaryCSV:
		return importCSV(data, dedup)
	case domain.DictionaryTXT:
		return importTXT(data, dedup)
	default:
		return ImportResult{}, fmt.Errorf("%w: unsupported dictionary format %q", domain.ErrInvalidConfig, format)
	}
}

// Export writes a dictionary payload in JSON or CSV format. TXT export is not supported.
func Export(format domain.DictionaryFormat, file domain.DictionaryFile, w io.Writer) error {
	if w == nil {
		return fmt.Errorf("%w: nil writer", domain.ErrInvalidConfig)
	}

	switch format {
	case domain.DictionaryJSON:
		return exportJSON(file, w)
	case domain.DictionaryCSV:
		return exportCSV(file, w)
	case domain.DictionaryTXT:
		return fmt.Errorf("%w: txt format is import-only", domain.ErrInvalidConfig)
	default:
		return fmt.Errorf("%w: unsupported dictionary format %q", domain.ErrInvalidConfig, format)
	}
}

func exportJSON(file domain.DictionaryFile, w io.Writer) error {
	out := domain.DictionaryFile{
		Version:     file.Version,
		Words:       make([]domain.DictionaryEntry, len(file.Words)),
		Corrections: make([]domain.CorrectionRule, len(file.Corrections)),
	}
	if out.Version == 0 {
		out.Version = 1
	}
	for i, word := range file.Words {
		word.ID = 0
		if len(word.Aliases) > 0 {
			aliases := make([]string, len(word.Aliases))
			copy(aliases, word.Aliases)
			word.Aliases = aliases
		}
		out.Words[i] = word
	}
	for i, corr := range file.Corrections {
		corr.ID = 0
		out.Corrections[i] = corr
	}

	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

func exportCSV(file domain.DictionaryFile, w io.Writer) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(csvHeader); err != nil {
		return err
	}

	for _, entry := range file.Words {
		aliasesJSON, err := encodeAliasesCell(entry.Aliases)
		if err != nil {
			return err
		}
		weight := ""
		if entry.Weight != 0 {
			weight = strconv.FormatFloat(entry.Weight, 'f', -1, 64)
		}
		row := []string{
			string(domain.DictionaryWordRow),
			entry.Word,
			entry.Pronunciation,
			"",
			"",
			"",
			entry.Category,
			weight,
			aliasesJSON,
		}
		if err := cw.Write(row); err != nil {
			return err
		}
	}

	for _, rule := range file.Corrections {
		row := []string{
			string(domain.DictionaryCorrectionRow),
			"",
			"",
			rule.Pattern,
			rule.Replacement,
			strconv.FormatBool(rule.Enabled),
			"",
			"",
			"",
		}
		if err := cw.Write(row); err != nil {
			return err
		}
	}

	cw.Flush()
	return cw.Error()
}

func encodeAliasesCell(aliases []string) (string, error) {
	if len(aliases) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(aliases)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func importJSON(data []byte, dedup *deduplicator) (ImportResult, error) {
	var raw domain.DictionaryFile
	if err := json.Unmarshal(data, &raw); err != nil {
		return ImportResult{}, fmt.Errorf("%w: invalid JSON dictionary: %v", domain.ErrInvalidConfig, err)
	}
	if raw.Version < 0 {
		return ImportResult{}, fmt.Errorf("%w: invalid dictionary version %d", domain.ErrInvalidConfig, raw.Version)
	}

	res := newImportResult()
	itemIndex := 0

	for _, word := range raw.Words {
		itemIndex++
		normalized, errReason := normalizeWord(word)
		if errReason != "" {
			addRowError(&res.Report, itemIndex, errReason)
			continue
		}
		if !dedup.acceptWord(normalized.Word) {
			res.Report.SkippedDuplicates++
			continue
		}
		res.File.Words = append(res.File.Words, normalized)
		res.Report.Accepted++
	}

	for _, corr := range raw.Corrections {
		itemIndex++
		normalized, errReason := normalizeCorrection(corr)
		if errReason != "" {
			addRowError(&res.Report, itemIndex, errReason)
			continue
		}
		if !dedup.acceptCorrection(normalized.Pattern, normalized.Replacement) {
			res.Report.SkippedDuplicates++
			continue
		}
		res.File.Corrections = append(res.File.Corrections, normalized)
		res.Report.Accepted++
	}

	return res, nil
}

func importCSV(data []byte, dedup *deduplicator) (ImportResult, error) {
	cr := csv.NewReader(bytes.NewReader(data))
	cr.FieldsPerRecord = -1

	res := newImportResult()
	rowNum := 0

	for {
		record, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		rowNum++
		if err != nil {
			addRowError(&res.Report, rowNum, err.Error())
			continue
		}
		if rowNum == 1 && isCSVHeaderRow(record) {
			continue
		}
		if isBlankCSVRecord(record) {
			continue
		}
		if len(record) != len(csvHeader) {
			addRowError(&res.Report, rowNum, fmt.Sprintf("expected %d columns, got %d", len(csvHeader), len(record)))
			continue
		}

		rowType := domain.DictionaryRowType(strings.ToLower(strings.TrimSpace(record[0])))
		switch rowType {
		case domain.DictionaryWordRow:
			entry, errReason := parseCSVWordRow(record)
			if errReason != "" {
				addRowError(&res.Report, rowNum, errReason)
				continue
			}
			if !dedup.acceptWord(entry.Word) {
				res.Report.SkippedDuplicates++
				continue
			}
			res.File.Words = append(res.File.Words, entry)
			res.Report.Accepted++

		case domain.DictionaryCorrectionRow:
			corr, errReason := parseCSVCorrectionRow(record)
			if errReason != "" {
				addRowError(&res.Report, rowNum, errReason)
				continue
			}
			if !dedup.acceptCorrection(corr.Pattern, corr.Replacement) {
				res.Report.SkippedDuplicates++
				continue
			}
			res.File.Corrections = append(res.File.Corrections, corr)
			res.Report.Accepted++

		default:
			addRowError(&res.Report, rowNum, fmt.Sprintf("unknown row type %q", strings.TrimSpace(record[0])))
		}
	}

	return res, nil
}

func parseCSVWordRow(record []string) (domain.DictionaryEntry, string) {
	var weight float64
	if rawWeight := strings.TrimSpace(record[7]); rawWeight != "" {
		v, err := strconv.ParseFloat(rawWeight, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return domain.DictionaryEntry{}, fmt.Sprintf("invalid weight %q", rawWeight)
		}
		weight = v
	}

	var aliases []string
	if rawAliases := strings.TrimSpace(record[8]); rawAliases != "" {
		if err := json.Unmarshal([]byte(rawAliases), &aliases); err != nil {
			return domain.DictionaryEntry{}, fmt.Sprintf("invalid aliases JSON: %v", err)
		}
	}

	return normalizeWord(domain.DictionaryEntry{
		Word:          record[1],
		Pronunciation: record[2],
		Category:      record[6],
		Weight:        weight,
		Aliases:       aliases,
	})
}

func parseCSVCorrectionRow(record []string) (domain.CorrectionRule, string) {
	enabled := true
	if rawEnabled := strings.TrimSpace(record[5]); rawEnabled != "" {
		parsed, err := parseFlexibleBool(rawEnabled)
		if err != nil {
			return domain.CorrectionRule{}, fmt.Sprintf("invalid enabled value %q", rawEnabled)
		}
		enabled = parsed
	}

	return normalizeCorrection(domain.CorrectionRule{
		Pattern:     record[3],
		Replacement: record[4],
		Enabled:     enabled,
	})
}

func importTXT(data []byte, dedup *deduplicator) (ImportResult, error) {
	res := newImportResult()
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), MaxImportBytes)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		if !dedup.acceptWord(line) {
			res.Report.SkippedDuplicates++
			continue
		}
		res.File.Words = append(res.File.Words, domain.DictionaryEntry{Word: line})
		res.Report.Accepted++
	}
	if err := scanner.Err(); err != nil {
		return ImportResult{}, err
	}
	return res, nil
}

func newImportResult() ImportResult {
	return ImportResult{
		File: domain.DictionaryFile{
			Version:     1,
			Words:       []domain.DictionaryEntry{},
			Corrections: []domain.CorrectionRule{},
		},
	}
}

func normalizeWord(entry domain.DictionaryEntry) (domain.DictionaryEntry, string) {
	entry.ID = 0
	entry.Word = strings.TrimSpace(entry.Word)
	entry.Category = strings.TrimSpace(entry.Category)
	entry.Pronunciation = strings.TrimSpace(entry.Pronunciation)
	if entry.Word == "" {
		return domain.DictionaryEntry{}, "word must not be empty"
	}
	if math.IsNaN(entry.Weight) || math.IsInf(entry.Weight, 0) || entry.Weight < 0 {
		return domain.DictionaryEntry{}, "weight must be non-negative"
	}

	if len(entry.Aliases) > 0 {
		seen := make(map[string]struct{}, len(entry.Aliases))
		clean := make([]string, 0, len(entry.Aliases))
		for _, a := range entry.Aliases {
			trimmed := strings.TrimSpace(a)
			if trimmed == "" {
				continue
			}
			key := strings.ToLower(trimmed)
			if _, exists := seen[key]; exists {
				continue
			}
			seen[key] = struct{}{}
			clean = append(clean, trimmed)
		}
		entry.Aliases = clean
	}
	return entry, ""
}

func normalizeCorrection(rule domain.CorrectionRule) (domain.CorrectionRule, string) {
	rule.ID = 0
	rule.Pattern = strings.TrimSpace(rule.Pattern)
	rule.Replacement = strings.TrimSpace(rule.Replacement)
	if rule.Pattern == "" {
		return domain.CorrectionRule{}, "pattern must not be empty"
	}
	if rule.Replacement == "" {
		return domain.CorrectionRule{}, "replacement must not be empty"
	}
	return rule, ""
}

func addRowError(report *domain.DictionaryImportReport, row int, reason string) {
	report.SkippedInvalid++
	report.Errors = append(report.Errors, domain.DictionaryImportRowError{
		Row: row,
		Message: domain.Message{
			Key:  "dictionary.importRowError",
			Args: []any{row, reason},
		},
	})
}

func isCSVHeaderRow(record []string) bool {
	if len(record) == 0 {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(record[0]), "type")
}

func isBlankCSVRecord(record []string) bool {
	for _, cell := range record {
		if strings.TrimSpace(cell) != "" {
			return false
		}
	}
	return true
}

func parseFlexibleBool(s string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "1", "yes":
		return true, nil
	case "false", "0", "no":
		return false, nil
	default:
		return false, strconv.ErrSyntax
	}
}

type deduplicator struct {
	words       map[string]struct{}
	corrections map[string]struct{}
}

func newDeduplicator(existing domain.DictionaryFile) *deduplicator {
	d := &deduplicator{
		words:       make(map[string]struct{}, len(existing.Words)),
		corrections: make(map[string]struct{}, len(existing.Corrections)),
	}
	for _, w := range existing.Words {
		d.acceptWord(w.Word)
	}
	for _, c := range existing.Corrections {
		d.acceptCorrection(c.Pattern, c.Replacement)
	}
	return d
}

func (d *deduplicator) acceptWord(word string) bool {
	key := strings.ToLower(strings.TrimSpace(word))
	if key == "" {
		return false
	}
	if _, exists := d.words[key]; exists {
		return false
	}
	d.words[key] = struct{}{}
	return true
}

func (d *deduplicator) acceptCorrection(pattern, replacement string) bool {
	key := strings.ToLower(strings.TrimSpace(pattern)) + "\x00" + strings.TrimSpace(replacement)
	if _, exists := d.corrections[key]; exists {
		return false
	}
	d.corrections[key] = struct{}{}
	return true
}
