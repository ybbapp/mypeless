// Package importer provides pure-Go external dictionary importers (.scel, .dict.yaml, .txt)
// and atomic persistence for user-installed MPY1 domain packs.
package importer

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/imepack"
	"golang.org/x/text/unicode/norm"
)

const (
	MaxInputBytes = 32 << 20
	MaxRawEntries = 250_000
	MaxPackBytes  = imepack.MaxDomain
	MaxUserPacks  = imepack.MaxDomains
)

var (
	ErrEmptyInput      = errors.New("empty dictionary input")
	ErrFileTooLarge    = errors.New("dictionary file exceeds 32 MiB limit")
	ErrTooManyEntries  = errors.New("dictionary exceeds 250,000 raw entries limit")
	ErrNoValidEntries  = errors.New("dictionary contains no valid entries")
	ErrUnsupportedFmt  = errors.New("unsupported dictionary format")
	ErrMaxPacksReached = errors.New("maximum of 4 user domain packs reached")
	ErrInvalidPackID   = errors.New("invalid user domain pack id")
	ErrPackNotFound    = errors.New("user domain pack not found")
)

// Format identifies the external dictionary format.
type Format string

const (
	FormatAuto Format = ""
	FormatSCEL Format = "scel"
	FormatRime Format = "rime"
	FormatText Format = "txt"
)

// ImportResult summarizes a compiled external dictionary import.
type ImportResult struct {
	ID        string `json:"id,omitempty"`
	Name      string `json:"name"`
	Format    Format `json:"format"`
	Words     int    `json:"words"`
	Skipped   int    `json:"skipped"`
	Truncated int    `json:"truncated"`
	PackBytes int    `json:"packBytes"`
	SHA256    string `json:"sha256"`
	Pack      []byte `json:"-"`
}

type parsedDict struct {
	name    string
	entries []imepack.WordInput
	skipped int
}

// ImportFile reads a dictionary file from disk, auto-detects its format, and
// compiles it into a deterministic MPY1 domain pack bounded by 8 MiB.
func ImportFile(path string, readings *imepack.ReadingTable) (ImportResult, error) {
	f, err := os.Open(path)
	if err != nil {
		return ImportResult{}, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return ImportResult{}, err
	}
	if !info.Mode().IsRegular() {
		return ImportResult{}, fmt.Errorf("dictionary path is not a regular file")
	}
	if info.Size() == 0 {
		return ImportResult{}, ErrEmptyInput
	}
	if info.Size() > MaxInputBytes {
		return ImportResult{}, ErrFileTooLarge
	}

	data, err := io.ReadAll(io.LimitReader(f, MaxInputBytes+1))
	if err != nil {
		return ImportResult{}, err
	}
	if len(data) == 0 {
		return ImportResult{}, ErrEmptyInput
	}
	if len(data) > MaxInputBytes {
		return ImportResult{}, ErrFileTooLarge
	}

	base := filepath.Base(path)
	return ImportBytes(base, FormatAuto, data, readings)
}

// ImportBytes parses and compiles raw dictionary bytes into a deterministic
// MPY1 domain pack bounded by 8 MiB.
func ImportBytes(name string, format Format, data []byte, readings *imepack.ReadingTable) (ImportResult, error) {
	if len(data) == 0 {
		return ImportResult{}, ErrEmptyInput
	}
	if len(data) > MaxInputBytes {
		return ImportResult{}, ErrFileTooLarge
	}

	detected := format
	if detected == FormatAuto {
		detected = detectFormat(name, data)
	}

	var parsed parsedDict
	var err error
	switch detected {
	case FormatSCEL:
		parsed, err = parseSCEL(data)
	case FormatRime:
		parsed, err = parseRime(data, readings)
	case FormatText:
		parsed, err = parseText(data, readings)
	default:
		return ImportResult{}, fmt.Errorf("%w: %q", ErrUnsupportedFmt, detected)
	}
	if err != nil {
		return ImportResult{}, err
	}
	if len(parsed.entries) == 0 {
		return ImportResult{}, ErrNoValidEntries
	}

	pack, stats, err := imepack.CompileDomainPack(parsed.entries)
	if err != nil {
		return ImportResult{}, err
	}

	displayName := strings.TrimSpace(parsed.name)
	if displayName == "" {
		displayName = stripKnownExt(filepath.Base(strings.TrimSpace(name)))
	}
	if displayName == "" {
		displayName = "Imported Dictionary"
	}

	return ImportResult{
		Name:      displayName,
		Format:    detected,
		Words:     stats.Words,
		Skipped:   parsed.skipped,
		Truncated: stats.Truncated,
		PackBytes: stats.Bytes,
		SHA256:    stats.SHA256,
		Pack:      pack,
	}, nil
}

func detectFormat(name string, data []byte) Format {
	if hasSCELMagic(data) {
		return FormatSCEL
	}
	lower := strings.ToLower(strings.TrimSpace(name))
	switch {
	case strings.HasSuffix(lower, ".scel"):
		return FormatSCEL
	case strings.HasSuffix(lower, ".dict.yaml"), strings.HasSuffix(lower, ".yaml"), strings.HasSuffix(lower, ".yml"):
		return FormatRime
	case strings.HasSuffix(lower, ".txt"), strings.HasSuffix(lower, ".tsv"), strings.HasSuffix(lower, ".csv"):
		return FormatText
	}
	if looksLikeRimeYAML(data) {
		return FormatRime
	}
	return FormatText
}

func looksLikeRimeYAML(data []byte) bool {
	head := data
	if len(head) > 8192 {
		head = head[:8192]
	}
	head = bytes.TrimPrefix(head, []byte{0xEF, 0xBB, 0xBF})
	if !utf8.Valid(head) {
		return false
	}
	lines := strings.Split(string(head), "\n")
	hasHeaderKey := false
	for i, line := range lines {
		if i >= 120 {
			break
		}
		trimmed := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if trimmed == "..." && hasHeaderKey {
			return true
		}
		if strings.HasPrefix(trimmed, "name:") || strings.HasPrefix(trimmed, "version:") || strings.HasPrefix(trimmed, "sort:") || trimmed == "---" {
			hasHeaderKey = true
		}
	}
	return false
}

func stripKnownExt(name string) string {
	if name == "" || name == "." || name == string(filepath.Separator) {
		return ""
	}
	lower := strings.ToLower(name)
	for _, ext := range []string{".dict.yaml", ".scel", ".yaml", ".yml", ".txt", ".tsv", ".csv"} {
		if strings.HasSuffix(lower, ext) {
			return strings.TrimSpace(name[:len(name)-len(ext)])
		}
	}
	return strings.TrimSpace(name)
}

func normalizePinyinSyllable(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Strip Wanxiang / RIME auxiliary codes (e.g. "ni;xx", "hao[ab").
	if idx := strings.IndexAny(s, ";["); idx >= 0 {
		s = s[:idx]
	}
	s = strings.ToLower(norm.NFC.String(strings.TrimSpace(s)))
	if s == "" {
		return ""
	}

	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case 'ü', 'ǖ', 'ǘ', 'ǚ', 'ǜ':
			b.WriteByte('v')
			continue
		case '0', '1', '2', '3', '4', '5', '\'', '-', ' ':
			continue
		}
		if r >= 'a' && r <= 'z' {
			b.WriteByte(byte(r))
			continue
		}
		// Strip tone diacritics on Latin vowels via NFD decomposition.
		decomposed := norm.NFD.String(string(r))
		wroteLetter := false
		for _, dr := range decomposed {
			if dr >= 'a' && dr <= 'z' {
				b.WriteByte(byte(dr))
				wroteLetter = true
			} else if unicode.Is(unicode.Mn, dr) {
				continue
			} else {
				return ""
			}
		}
		if !wroteLetter {
			return ""
		}
	}
	out := b.String()
	if !imepack.Letters(out) {
		return ""
	}
	return out
}

func splitPinyinField(field string) []string {
	rawTokens := strings.FieldsFunc(field, func(r rune) bool {
		return unicode.IsSpace(r) || r == '\''
	})
	if len(rawTokens) == 0 {
		return nil
	}
	parts := make([]string, 0, len(rawTokens))
	for _, tok := range rawTokens {
		syl := normalizePinyinSyllable(tok)
		if syl == "" {
			return nil
		}
		parts = append(parts, syl)
	}
	return parts
}

func parseWeightField(raw string, defaultFreq int) (int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return defaultFreq, true
	}
	if strings.HasSuffix(s, "%") {
		numStr := strings.TrimSpace(strings.TrimSuffix(s, "%"))
		v, err := strconv.ParseFloat(numStr, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return defaultFreq, false
		}
		scaled := math.Round(v * 100)
		if scaled > 2147483647 {
			return 2147483647, true
		}
		return max(1, int(scaled)), true
	}
	if v, err := strconv.Atoi(s); err == nil {
		if v < 0 {
			return defaultFreq, false
		}
		return max(1, min(2147483647, v)), true
	}
	if v, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 {
		rounded := math.Round(v)
		if rounded > 2147483647 {
			return 2147483647, true
		}
		return max(1, int(rounded)), true
	}
	return defaultFreq, false
}

func isWeightField(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	if strings.HasSuffix(s, "%") {
		numStr := strings.TrimSpace(strings.TrimSuffix(s, "%"))
		v, err := strconv.ParseFloat(numStr, 64)
		return err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func containsHanRune(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0
}
