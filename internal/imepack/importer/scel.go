package importer

import (
	"bytes"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/imepack"
	"golang.org/x/text/unicode/norm"
)

const (
	scelMetaNameStart = 0x0130
	scelMetaNameEnd   = 0x0338
	scelPyTableStart  = 0x1540
	scelPyDataStart   = 0x1544
	scelWordStart     = 0x2628
)

var (
	scelMagicHeader = []byte{0x40, 0x15, 0x00, 0x00}
	scelVersion1    = []byte{0x44, 0x43, 0x53, 0x01}
	scelVersion2    = []byte{0x45, 0x43, 0x53, 0x01}
	scelHeaderTail  = []byte{0x01, 0x00, 0x00, 0x00}
	scelPyMagic     = []byte{0x9D, 0x01, 0x00, 0x00}

	errInvalidSCEL = errors.New("invalid Sogou .scel dictionary")
)

func hasSCELMagic(data []byte) bool {
	if len(data) < 12 {
		return false
	}
	if !bytes.Equal(data[0:4], scelMagicHeader) {
		return false
	}
	if !bytes.Equal(data[4:8], scelVersion1) && !bytes.Equal(data[4:8], scelVersion2) {
		return false
	}
	return bytes.Equal(data[8:12], scelHeaderTail)
}

func decodeUTF16LE(b []byte) (string, bool) {
	if len(b)%2 != 0 {
		return "", false
	}
	units := make([]uint16, 0, len(b)/2)
	for i := 0; i < len(b); i += 2 {
		units = append(units, binary.LittleEndian.Uint16(b[i:]))
	}
	s := string(utf16.Decode(units))
	if !utf8.ValidString(s) || strings.ContainsRune(s, utf8.RuneError) {
		return "", false
	}
	return s, true
}

func decodeUTF16LENul(b []byte) string {
	n := len(b) - len(b)%2
	units := make([]uint16, 0, n/2)
	for i := 0; i < n; i += 2 {
		u := binary.LittleEndian.Uint16(b[i:])
		if u == 0 {
			break
		}
		units = append(units, u)
	}
	if len(units) == 0 {
		return ""
	}
	s := string(utf16.Decode(units))
	if !utf8.ValidString(s) {
		return ""
	}
	return strings.TrimSpace(norm.NFC.String(s))
}

func parseSCEL(data []byte) (parsedDict, error) {
	if len(data) < scelWordStart || !hasSCELMagic(data) {
		return parsedDict{}, errInvalidSCEL
	}
	if !bytes.Equal(data[scelPyTableStart:scelPyDataStart], scelPyMagic) {
		return parsedDict{}, errInvalidSCEL
	}

	name := decodeUTF16LENul(data[scelMetaNameStart:scelMetaNameEnd])

	// Parse pinyin table in [0x1544 .. 0x2628).
	pyTable := make(map[int]string, 420)
	pos := scelPyDataStart
	for pos < scelWordStart {
		if pos+4 > scelWordStart {
			if allZero(data[pos:scelWordStart]) && len(pyTable) > 0 {
				break
			}
			return parsedDict{}, errInvalidSCEL
		}
		idx := int(binary.LittleEndian.Uint16(data[pos:]))
		byteLen := int(binary.LittleEndian.Uint16(data[pos+2:]))
		if idx == 0 && byteLen == 0 {
			if len(pyTable) == 0 {
				return parsedDict{}, errInvalidSCEL
			}
			break
		}
		if byteLen == 0 || byteLen%2 != 0 || pos+4+byteLen > scelWordStart {
			return parsedDict{}, errInvalidSCEL
		}
		rawPy, ok := decodeUTF16LE(data[pos+4 : pos+4+byteLen])
		if !ok {
			return parsedDict{}, errInvalidSCEL
		}
		py := normalizePinyinSyllable(rawPy)
		if py != "" {
			pyTable[idx] = py
		}
		pos += 4 + byteLen
	}
	if len(pyTable) == 0 {
		return parsedDict{}, errInvalidSCEL
	}

	// Parse word table in [0x2628 .. EOF).
	var entries []imepack.WordInput
	skipped := 0
	rawCount := 0
	pos = scelWordStart

	for pos < len(data) {
		if pos+4 > len(data) {
			return parsedDict{}, errInvalidSCEL
		}
		sameCount := int(binary.LittleEndian.Uint16(data[pos:]))
		pyIdxBytes := int(binary.LittleEndian.Uint16(data[pos+2:]))
		pos += 4

		if sameCount == 0 || pyIdxBytes == 0 || pyIdxBytes%2 != 0 || pos+pyIdxBytes > len(data) {
			return parsedDict{}, errInvalidSCEL
		}

		numSyl := pyIdxBytes / 2
		syllables := make([]string, 0, min(numSyl, 64))
		validGroup := numSyl <= 64
		for i := 0; i < numSyl; i++ {
			idx := int(binary.LittleEndian.Uint16(data[pos+2*i:]))
			if validGroup {
				py, ok := pyTable[idx]
				if !ok || py == "" {
					validGroup = false
				} else {
					syllables = append(syllables, py)
				}
			}
		}
		pos += pyIdxBytes

		if validGroup {
			if _, err := imepack.Syllables(syllables); err != nil {
				validGroup = false
			}
		}

		for i := 0; i < sameCount; i++ {
			if pos+2 > len(data) {
				return parsedDict{}, errInvalidSCEL
			}
			wordBytes := int(binary.LittleEndian.Uint16(data[pos:]))
			pos += 2
			if wordBytes%2 != 0 || pos+wordBytes+2 > len(data) {
				return parsedDict{}, errInvalidSCEL
			}
			wordRaw, wordOK := decodeUTF16LE(data[pos : pos+wordBytes])
			pos += wordBytes

			// Dynamic extLen bounds check — NEVER assume fixed 12 bytes.
			extLen := int(binary.LittleEndian.Uint16(data[pos:]))
			pos += 2
			if pos+extLen > len(data) {
				return parsedDict{}, errInvalidSCEL
			}
			freq := 1000
			if extLen >= 2 {
				if f := int(binary.LittleEndian.Uint16(data[pos:])); f > 0 {
					freq = f
				}
			}
			pos += extLen

			rawCount++
			if rawCount > MaxRawEntries {
				return parsedDict{}, ErrTooManyEntries
			}

			if !validGroup || !wordOK {
				skipped++
				continue
			}
			word := strings.TrimSpace(norm.NFC.String(wordRaw))
			if word == "" || len(word) > 144 || !utf8.ValidString(word) {
				skipped++
				continue
			}
			entries = append(entries, imepack.WordInput{
				Text:      word,
				Syllables: slices.Clone(syllables),
				Freq:      freq,
			})
		}
	}

	return parsedDict{
		name:    name,
		entries: entries,
		skipped: skipped,
	}, nil
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}
