package importer

import (
	"bytes"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/imepack"
	"golang.org/x/text/unicode/norm"
)

const (
	rimeDefaultFreq = 5000
	rimeMaxHeader   = 200
)

var errInvalidRime = errors.New("invalid RIME .dict.yaml dictionary")

func parseRime(data []byte, readings *imepack.ReadingTable) (parsedDict, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if !utf8.Valid(data) {
		return parsedDict{}, errInvalidRime
	}

	lines := strings.Split(string(data), "\n")
	startIdx := 0
	var dictName string

	// Locate optional YAML header terminator "..." within the first 200 lines.
	headerEnd := -1
	sawYAMLStart := false
	sawNonComment := false
	limit := min(len(lines), rimeMaxHeader)
	for i := 0; i < limit; i++ {
		trimmed := strings.TrimSpace(strings.TrimSuffix(lines[i], "\r"))
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if trimmed == "---" && !sawNonComment {
			sawYAMLStart = true
		}
		sawNonComment = true
		if trimmed == "..." {
			headerEnd = i
			break
		}
	}
	if headerEnd >= 0 {
		for i := 0; i < headerEnd; i++ {
			line := strings.TrimSpace(strings.TrimSuffix(lines[i], "\r"))
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if val, ok := strings.CutPrefix(line, "name:"); ok {
				dictName = parseYAMLHeaderValue(val)
			}
		}
		startIdx = headerEnd + 1
	} else if sawYAMLStart {
		return parsedDict{}, errInvalidRime
	}

	var entries []imepack.WordInput
	skipped := 0
	rawCount := 0

	for i := startIdx; i < len(lines); i++ {
		line := strings.TrimSuffix(lines[i], "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		rawCount++
		if rawCount > MaxRawEntries {
			return parsedDict{}, ErrTooManyEntries
		}

		cols := strings.Split(line, "\t")
		word := strings.TrimSpace(norm.NFC.String(cols[0]))
		if word == "" || len(word) > 144 || !utf8.ValidString(word) {
			skipped++
			continue
		}

		var pinyinCol, freqCol string
		switch {
		case len(cols) >= 3:
			pinyinCol = strings.TrimSpace(cols[1])
			freqCol = strings.TrimSpace(cols[2])
		case len(cols) == 2:
			c1 := strings.TrimSpace(cols[1])
			if isWeightField(c1) {
				freqCol = c1
			} else {
				pinyinCol = c1
			}
		}

		freq, _ := parseWeightField(freqCol, rimeDefaultFreq)

		if pinyinCol != "" {
			parts := splitPinyinField(pinyinCol)
			if len(parts) == 0 {
				skipped++
				continue
			}
			if _, err := imepack.Syllables(parts); err != nil {
				skipped++
				continue
			}
			entries = append(entries, imepack.WordInput{
				Text:      word,
				Syllables: parts,
				Freq:      freq,
			})
			continue
		}

		// Bare word without pinyin: resolve via shared ReadingTable.
		prons, ok := readings.Pronounce(word)
		if !ok || len(prons) == 0 {
			skipped++
			continue
		}
		added := 0
		for _, parts := range prons {
			if _, err := imepack.Syllables(parts); err == nil {
				entries = append(entries, imepack.WordInput{
					Text:      word,
					Syllables: parts,
					Freq:      freq,
				})
				added++
			}
		}
		if added == 0 {
			skipped++
		}
	}

	return parsedDict{
		name:    dictName,
		entries: entries,
		skipped: skipped,
	}, nil
}

func parseYAMLHeaderValue(val string) string {
	s := strings.TrimSpace(val)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return strings.TrimSpace(s[1 : len(s)-1])
	}
	if idx := strings.Index(s, " #"); idx >= 0 {
		s = s[:idx]
	}
	return strings.TrimSpace(s)
}
