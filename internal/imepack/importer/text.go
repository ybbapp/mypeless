package importer

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/imepack"
	"golang.org/x/text/unicode/norm"
)

const (
	textBareDefaultFreq     = 50000
	textExplicitDefaultFreq = 5000
)

var errInvalidText = errors.New("invalid text dictionary encoding")

func decodeTextBytes(data []byte) (string, error) {
	if len(data) >= 2 && data[0] == 0xFF && data[1] == 0xFE {
		return decodeUTF16Text(data[2:], binary.LittleEndian)
	}
	if len(data) >= 2 && data[0] == 0xFE && data[1] == 0xFF {
		return decodeUTF16Text(data[2:], binary.BigEndian)
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if !utf8.Valid(data) {
		return "", errInvalidText
	}
	return string(data), nil
}

func decodeUTF16Text(payload []byte, order binary.ByteOrder) (string, error) {
	if len(payload)%2 != 0 {
		return "", errInvalidText
	}
	units := make([]uint16, len(payload)/2)
	for i := range units {
		units[i] = order.Uint16(payload[2*i:])
	}
	s := string(utf16.Decode(units))
	if !utf8.ValidString(s) || strings.ContainsRune(s, utf8.RuneError) {
		return "", errInvalidText
	}
	return s, nil
}

func parseText(data []byte, readings *imepack.ReadingTable) (parsedDict, error) {
	content, err := decodeTextBytes(data)
	if err != nil {
		return parsedDict{}, err
	}

	var entries []imepack.WordInput
	skipped := 0
	rawCount := 0

	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSuffix(rawLine, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") {
			continue
		}

		rawCount++
		if rawCount > MaxRawEntries {
			return parsedDict{}, ErrTooManyEntries
		}

		word, pinyinCol, freq, hasExplicitPinyin, ok := splitTextLine(line, trimmed)
		if !ok {
			skipped++
			continue
		}

		word = strings.TrimSpace(norm.NFC.String(word))
		if word == "" || len(word) > 144 || !utf8.ValidString(word) {
			skipped++
			continue
		}

		if hasExplicitPinyin {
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

		prons, found := readings.Pronounce(word)
		if !found || len(prons) == 0 {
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
		entries: entries,
		skipped: skipped,
	}, nil
}

func splitTextLine(line, trimmed string) (word, pinyinCol string, freq int, hasExplicitPinyin, ok bool) {
	// 1. Tab-separated: word\tpinyin[\tfreq] or word\tfreq.
	if strings.ContainsRune(line, '\t') {
		cols := strings.Split(line, "\t")
		return parseDelimitedCols(cols)
	}
	// 2. Comma-separated: word,pinyin[,freq] or word,freq.
	if strings.ContainsRune(trimmed, ',') {
		cols := strings.Split(trimmed, ",")
		if len(cols) == 2 || len(cols) == 3 {
			return parseDelimitedCols(cols)
		}
	}
	// 3. Space-separated Han word + explicit pinyin [+ optional freq], e.g. "张伟 zhang wei 500".
	// Keep phrases like "Apple TV", "Agent Loop", "AI 驱动" as bare words.
	fields := strings.Fields(trimmed)
	if len(fields) >= 2 && containsHanRune(fields[0]) && !containsHanRune(strings.Join(fields[1:], " ")) {
		tail := fields[1:]
		parsedFreq := textExplicitDefaultFreq
		if len(tail) >= 2 && isWeightField(tail[len(tail)-1]) {
			parsedFreq, _ = parseWeightField(tail[len(tail)-1], textExplicitDefaultFreq)
			tail = tail[:len(tail)-1]
		}
		candidatePy := strings.Join(tail, " ")
		if parts := splitPinyinField(candidatePy); len(parts) > 0 {
			return fields[0], candidatePy, parsedFreq, true, true
		}
	}
	// 4. Bare word or phrase line (e.g. "王喆", "Qwen3-ASR", "Apple TV").
	return trimmed, "", textBareDefaultFreq, false, true
}

func parseDelimitedCols(cols []string) (word, pinyinCol string, freq int, hasExplicitPinyin, ok bool) {
	word = strings.TrimSpace(cols[0])
	if word == "" {
		return "", "", 0, false, false
	}
	if len(cols) >= 3 {
		py := strings.TrimSpace(cols[1])
		fCol := strings.TrimSpace(cols[2])
		if py == "" {
			f, valid := parseWeightField(fCol, textBareDefaultFreq)
			if !valid {
				return "", "", 0, false, false
			}
			return word, "", f, false, true
		}
		f, valid := parseWeightField(fCol, textExplicitDefaultFreq)
		if !valid {
			return "", "", 0, false, false
		}
		return word, py, f, true, true
	}
	if len(cols) == 2 {
		c1 := strings.TrimSpace(cols[1])
		if c1 == "" {
			return word, "", textBareDefaultFreq, false, true
		}
		if isWeightField(c1) {
			f, valid := parseWeightField(c1, textBareDefaultFreq)
			if !valid {
				return "", "", 0, false, false
			}
			return word, "", f, false, true
		}
		return word, c1, textExplicitDefaultFreq, true, true
	}
	return word, "", textBareDefaultFreq, false, true
}
