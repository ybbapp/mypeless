package imepack

import (
	"bufio"
	"bytes"
	"cmp"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

var errInvalidReadingTable = errors.New("invalid reading table")

type wordPronunciation struct {
	parts []string
	freq  int
}

type charReading struct {
	py         string
	freq       int
	standalone bool
}

// ReadingTable maps Han words and characters to normalized pinyin syllables.
// A nil *ReadingTable is valid to query and still resolves ASCII tokens and
// FallbackCharReadings.
type ReadingTable struct {
	words map[string][]wordPronunciation
	chars map[rune]charReading
}

// FallbackCharReadings provides verified fallback readings for rare name,
// onomatopoeia, chemical-element, and Traditional-variant Han characters that
// are often omitted from base readings.tsv.
var FallbackCharReadings = map[rune]string{
	'堃': "kun", '喆': "zhe", '淼': "miao", '垚': "yao", '鑫': "xin", '焱': "yan",
	'犇': "ben", '骉': "biao", '猋': "biao", '麤': "cu", '晟': "sheng", '旻': "min",
	'昊': "hao", '曜': "yao", '睿': "rui", '祎': "yi", '祺': "qi", '翊': "yi",
	'珩': "heng", '璟': "jing", '玥': "yue", '萱': "xuan", '汐': "xi", '沐': "mu",
	'镓': "jia", '铟': "yin", '锗': "zhe", '硒': "xi", '碲': "di",
	'啰': "luo", '呗': "bei", '嗯': "en", '诶': "ei", '噢': "o", '喽': "lou",
	'哒': "da", '嘟': "du", '嚓': "ca", '咔': "ka", '咯': "ge", '喵': "miao",
	'咩': "mie", '啪': "pa", '噗': "pu", '嘎': "ga", '嘻': "xi", '咦': "yi",
	'哟': "yo", '咋': "za", '唔': "wu",
	'給': "gei", '誰': "shei", '麼': "me", '讓': "rang", '內': "nei", '丟': "diu",
	'倆': "lia", '準': "zhun", '別': "bie", '熱': "re", '軟': "ruan", '寬': "kuan",
	'賊': "zei", '湊': "cou", '曬': "shai", '潤': "run", '噴': "pen", '來': "lai",
	'區': "qu", '東': "dong", '車': "che", '門': "men", '風': "feng", '點': "dian",
	'國': "guo", '對': "dui", '錯': "cuo", '覺': "jue", '發': "fa", '開': "kai",
	'當': "dang", '買': "mai", '從': "cong", '論': "lun", '該': "gai", '裝': "zhuang",
	'評': "ping", '賣': "mai", '贊': "zan", '為': "wei", '會': "hui", '經': "jing",
	'業': "ye", '實': "shi", '見': "jian", '長': "chang", '問': "wen", '動': "dong",
	'進': "jin", '頭': "tou", '間': "jian", '樣': "yang", '種': "zhong", '關': "guan",
	'現': "xian", '後': "hou", '體': "ti", '與': "yu", '無': "wu", '產': "chan",
	'馬': "ma", '飛': "fei", '鳥': "niao", '魚': "yu", '龍': "long", '書': "shu",
	'畫': "hua", '語': "yu", '話': "hua", '詞': "ci", '認': "ren", '記': "ji",
	'試': "shi", '請': "qing", '謝': "xie", '變': "bian", '錢': "qian", '銀': "yin",
	'鐵': "tie", '銅': "tong", '鋼': "gang", '錄': "lu", '聞': "wen", '聽': "ting",
	'聲': "sheng", '職': "zhi", '聯': "lian", '聰': "cong", '興': "xing", '舉': "ju",
	'舊': "jiu", '葉': "ye", '號': "hao", '蟲': "chong", '術': "shu", '補': "bu",
	'製': "zhi", '裏': "li", '複': "fu", '觀': "guan",
}

func isASCIILetterRune(c rune) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// HasHan reports whether any unit returned by Units contains a Han character.
func HasHan(units []string) bool {
	for _, u := range units {
		if len(u) > 0 && !isASCIILetterRune(rune(u[0])) {
			return true
		}
	}
	return false
}

// Units splits text into pronounceable ASCII-word and single-Han units.
// Spaces, hyphens, and ASCII digits are ignored so phrases like "Agent Loop",
// "Apple TV", and "Qwen3-ASR" receive valid MPY1 keys while keeping the
// original display text intact. Any other character causes Units to return nil.
func Units(text string) []string {
	var out []string
	for len(text) > 0 {
		c, size := utf8.DecodeRuneInString(text)
		if isASCIILetterRune(c) {
			for size < len(text) && isASCIILetterRune(rune(text[size])) {
				size++
			}
			out = append(out, text[:size])
		} else if unicode.Is(unicode.Han, c) {
			out = append(out, text[:size])
		} else if c == ' ' || c == '-' || (c >= '0' && c <= '9') {
			// Skip spaces, hyphens, and digits.
		} else {
			return nil
		}
		text = text[size:]
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ValidReading reports whether parts is a valid syllable sequence matching text's units.
func ValidReading(text string, parts []string) bool {
	u := Units(text)
	if len(u) == 0 || len(u) != len(parts) {
		return false
	}
	for i, s := range parts {
		if !Letters(s) || isASCIILetterRune(rune(u[i][0])) && strings.ToLower(u[i]) != s {
			return false
		}
	}
	return true
}

// LoadReadingTable parses a tab-separated readings.tsv file (text\tsyllables\tfreq).
func LoadReadingTable(data []byte) (*ReadingTable, error) {
	tbl := &ReadingTable{
		words: map[string][]wordPronunciation{},
		chars: map[rune]charReading{},
	}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		f := strings.Split(scanner.Text(), "\t")
		if len(f) != 3 {
			return nil, errInvalidReadingTable
		}
		n, err := strconv.Atoi(f[2])
		parts := strings.Split(f[1], " ")
		if err != nil || n < 1 || !utf8.ValidString(f[0]) || len(parts) != utf8.RuneCountInString(f[0]) {
			return nil, errInvalidReadingTable
		}
		if _, err := Syllables(parts); err != nil {
			return nil, errInvalidReadingTable
		}
		list := tbl.words[f[0]]
		merged := false
		for i := range list {
			if slices.Equal(list[i].parts, parts) {
				if n > list[i].freq {
					list[i].freq = n
				}
				merged = true
				break
			}
		}
		if !merged {
			list = append(list, wordPronunciation{parts: parts, freq: n})
		}
		tbl.words[f[0]] = list

		standalone := len(parts) == 1
		i := 0
		for _, r := range f[0] {
			if unicode.Is(unicode.Han, r) {
				prev, ok := tbl.chars[r]
				if !ok || (standalone && !prev.standalone) || (standalone == prev.standalone && n > prev.freq) {
					tbl.chars[r] = charReading{py: parts[i], freq: n, standalone: standalone}
				}
			}
			i++
		}
	}
	if len(tbl.words) == 0 || scanner.Err() != nil {
		return nil, errInvalidReadingTable
	}
	for k, list := range tbl.words {
		if len(list) > 1 {
			slices.SortFunc(list, func(a, b wordPronunciation) int {
				return cmp.Or(cmp.Compare(b.freq, a.freq), strings.Compare(strings.Join(a.parts, " "), strings.Join(b.parts, " ")))
			})
			tbl.words[k] = list
		}
	}
	return tbl, nil
}

// LoadReadingTableFile reads and parses a readings.tsv file from disk.
func LoadReadingTableFile(path string) (*ReadingTable, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return LoadReadingTable(raw)
}

// Pronounce resolves text into one or more normalized syllable sequences.
// The first returned reading is always the highest-frequency primary reading.
// Returns (nil, false) when text cannot be decomposed or any Han character lacks a reading.
func (t *ReadingTable) Pronounce(text string) ([][]string, bool) {
	if !utf8.ValidString(text) {
		return nil, false
	}
	normalized := norm.NFC.String(text)
	u := Units(normalized)
	if len(u) == 0 {
		return nil, false
	}

	// Exact pure-Han table hit: return all known readings ranked by frequency.
	if t != nil && !hasASCIILetterUnit(u) {
		joined := strings.Join(u, "")
		if list := t.words[joined]; len(list) > 0 {
			out := make([][]string, 0, min(len(list), 4))
			for _, p := range list[:min(len(list), 4)] {
				out = append(out, slices.Clone(p.parts))
			}
			return out, true
		}
	}

	parts := t.pronounceUnits(u)
	if len(parts) == 0 {
		return nil, false
	}
	return [][]string{parts}, true
}

func hasASCIILetterUnit(u []string) bool {
	for _, s := range u {
		if len(s) > 0 && isASCIILetterRune(rune(s[0])) {
			return true
		}
	}
	return false
}

func (t *ReadingTable) pronounceUnits(u []string) []string {
	var parts []string
	for len(u) > 0 {
		if isASCIILetterRune(rune(u[0][0])) {
			parts = append(parts, strings.ToLower(u[0]))
			u = u[1:]
			continue
		}
		end := 0
		for end < len(u) && !isASCIILetterRune(rune(u[end][0])) {
			end++
		}
		if t != nil {
			for end > 0 {
				if list := t.words[strings.Join(u[:end], "")]; len(list) > 0 {
					parts = append(parts, list[0].parts...)
					break
				}
				end--
			}
		} else {
			end = 0
		}
		if end == 0 {
			// Fall back to derived single-char readings from multi-char entries,
			// then the compact verified fallback map.
			r, _ := utf8.DecodeRuneInString(u[0])
			if t != nil {
				if ce, ok := t.chars[r]; ok {
					parts = append(parts, ce.py)
					end = 1
				}
			}
			if end == 0 {
				if py, ok := FallbackCharReadings[r]; ok {
					parts = append(parts, py)
					end = 1
				} else {
					return nil
				}
			}
		}
		u = u[end:]
	}
	return parts
}
