// Package personal is desktop-only. The wire codec has no STT dependency.
package personal

import (
	"bufio"
	"bytes"
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/imepack"
	"github.com/ybbapp/mypeless/internal/stt"
	"golang.org/x/text/unicode/norm"
)

var unavailable = errors.New("ime unavailable")

const maxPersonalWords = 2000

type Report struct {
	RecommendedPacks []imepack.Recommendation
	Missing          []string
	Truncated        int
}

type Compiler struct {
	Recommend  func(stt.VocabularySnapshot) []imepack.Recommendation
	Dir, Table string
	Export     func() stt.VocabularySnapshot
	mu         sync.Mutex
}

type pronunciation struct {
	parts []string
	freq  int
}

type charEntry struct {
	py         string
	freq       int
	standalone bool
}

type readingTable struct {
	words map[string]pronunciation
	chars map[rune]charEntry
}

// Verified fallback readings for rare name, onomatopoeia, chemical-element,
// and Traditional-variant Han characters that are often omitted from base readings.tsv.
var fallbackCharReadings = map[rune]string{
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

func english(c rune) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func hasHan(units []string) bool {
	for _, u := range units {
		if !english(rune(u[0])) {
			return true
		}
	}
	return false
}
func units(text string) []string {
	var out []string
	for len(text) > 0 {
		c, size := utf8.DecodeRuneInString(text)
		if english(c) {
			for size < len(text) && english(rune(text[size])) {
				size++
			}
			out = append(out, text[:size])
		} else if unicode.Is(unicode.Han, c) {
			out = append(out, text[:size])
		} else if c == ' ' || c == '-' || (c >= '0' && c <= '9') {
			// Skip spaces, hyphens, and digits so phrases like "Agent Loop",
			// "Apple TV", and "Qwen3-ASR" get valid MPY1 keys while keeping
			// the original text verbatim for display/commit.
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

func valid(text string, parts []string) bool {
	u := units(text)
	if len(u) == 0 || len(u) != len(parts) {
		return false
	}
	for i, s := range parts {
		if !imepack.Letters(s) || english(rune(u[i][0])) && strings.ToLower(u[i]) != s {
			return false
		}
	}
	return true
}

func table(data []byte) (readingTable, error) {
	tbl := readingTable{
		words: map[string]pronunciation{},
		chars: map[rune]charEntry{},
	}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		f := strings.Split(scanner.Text(), "\t")
		if len(f) != 3 {
			return readingTable{}, unavailable
		}
		n, err := strconv.Atoi(f[2])
		parts := strings.Split(f[1], " ")
		if err != nil || n < 1 || !utf8.ValidString(f[0]) || len(parts) != utf8.RuneCountInString(f[0]) {
			return readingTable{}, unavailable
		}
		if _, err := imepack.Syllables(parts); err != nil {
			return readingTable{}, unavailable
		}
		if n > tbl.words[f[0]].freq {
			tbl.words[f[0]] = pronunciation{parts, n}
		}
		standalone := len(parts) == 1
		i := 0
		for _, r := range f[0] {
			if unicode.Is(unicode.Han, r) {
				prev, ok := tbl.chars[r]
				if !ok || (standalone && !prev.standalone) || (standalone == prev.standalone && n > prev.freq) {
					tbl.chars[r] = charEntry{py: parts[i], freq: n, standalone: standalone}
				}
			}
			i++
		}
	}
	if len(tbl.words) == 0 || scanner.Err() != nil {
		return readingTable{}, unavailable
	}
	return tbl, nil
}

func pronounce(u []string, tbl readingTable) []string {
	var parts []string
	for len(u) > 0 {
		if english(rune(u[0][0])) {
			parts = append(parts, strings.ToLower(u[0]))
			u = u[1:]
			continue
		}
		end := 0
		for end < len(u) && !english(rune(u[end][0])) {
			end++
		}
		for end > 0 {
			if x, ok := tbl.words[strings.Join(u[:end], "")]; ok {
				parts = append(parts, x.parts...)
				break
			}
			end--
		}
		if end == 0 {
			// Fall back to derived single-char readings from multi-char entries,
			// then the compact verified fallback map.
			r, _ := utf8.DecodeRuneInString(u[0])
			if ce, ok := tbl.chars[r]; ok {
				parts = append(parts, ce.py)
				end = 1
			} else if py, ok := fallbackCharReadings[r]; ok {
				parts = append(parts, py)
				end = 1
			} else {
				return nil
			}
		}
		u = u[end:]
	}
	return parts
}

func project(s stt.VocabularySnapshot, tbl readingTable, over map[string][]string) ([]imepack.Word, Report, error) {
	var report Report
	if s.Version != 2 || s.Terms == nil || s.Corrections == nil {
		return nil, report, unavailable
	}
	for text, parts := range over {
		if !valid(text, parts) || !norm.NFC.IsNormalString(text) {
			return nil, report, unavailable
		}
	}
	key := func(s string) string { return strings.ToLower(norm.NFC.String(s)) }
	deny := map[string]bool{}
	for _, x := range s.Corrections {
		deny[key(x.From)] = true
	}
	for _, x := range s.Terms {
		if x.Blocked || x.Flagged || x.RejectedBy != "" {
			deny[key(x.Text)] = true
		}
	}
	var words []imepack.Word
	for _, x := range s.Terms {
		text := norm.NFC.String(x.Text)
		if deny[key(text)] || len(text) > 144 || utf8.RuneCountInString(text) > 48 {
			continue
		}
		u := units(text)
		if len(u) == 0 {
			continue
		}
		parts, ok := over[text]
		if !ok {
			parts = pronounce(u, tbl)
		}
		if len(parts) == 0 {
			report.Missing = append(report.Missing, text)
			continue
		}
		reading, err := imepack.Syllables(parts)
		if err != nil {
			if ok {
				return nil, report, unavailable
			}
			continue
		}
		// Pure-ASCII phrases (e.g. "Agent Loop", "Apple TV", "Qwen3-ASR") must not
		// get 2-letter short keys that hijack Chinese pinyin syllables.
		if !hasHan(u) {
			reading.Short = reading.Full
		}
		words = append(words, imepack.Word{Text: text, Freq: x.Count, Pinned: x.Pinned, Readings: []imepack.Reading{reading}})
	}
	slices.Sort(report.Missing)
	slices.SortFunc(words, func(a, b imepack.Word) int {
		if a.Pinned != b.Pinned {
			if a.Pinned {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(b.Freq, a.Freq), strings.Compare(a.Text, b.Text))
	})
	size := imepack.Header
	seen := map[string]bool{}
	selected := words[:0]
	for _, w := range words {
		if seen[w.Text] {
			continue
		}
		seen[w.Text] = true
		r := w.Readings[0]
		size += 56 + len(w.Text) + len(r.Full) + len(r.Short)
		if len(selected) >= maxPersonalWords || size > imepack.MaxPersonal {
			report.Truncated++
			continue
		}
		w.Freq = max(1, min(2147483647, w.Freq))
		selected = append(selected, w)
	}
	return selected, report, nil
}

// The envelope is the single commit point. The raw pack is a recoverable export.
type state struct {
	Source   string
	Base     uint32
	Revision uint64
	Hash     [32]byte
	Pack     []byte
}

func payloadHash(data []byte) [32]byte {
	canonical := bytes.Clone(data)
	clear(canonical[16:24])
	clear(canonical[64:96])
	return sha256.Sum256(canonical)
}

func write(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".ime-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (c *Compiler) Snapshot() (string, []byte, Report, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var report Report
	raw, err := os.ReadFile(c.Table)
	if err != nil {
		return "", nil, report, unavailable
	}
	m, err := table(raw)
	if err != nil {
		return "", nil, report, unavailable
	}
	over := map[string][]string{}
	raw, err = os.ReadFile(filepath.Join(c.Dir, "ime-readings.json"))
	if err == nil {
		if !utf8.Valid(raw) || json.Unmarshal(raw, &over) != nil || over == nil {
			return "", nil, report, unavailable
		}
	} else if !os.IsNotExist(err) {
		return "", nil, report, unavailable
	}
	snapshot := c.Export()
	words, report, err := project(snapshot, m, over)
	if err != nil {
		return "", nil, report, err
	}
	if c.Recommend != nil {
		report.RecommendedPacks = c.Recommend(snapshot)
	}
	data, err := imepack.Encode(true, 1, words)
	if err != nil {
		return "", nil, report, err
	}
	// Include the header counts as well as the table bytes. The header
	// revision and its dependent SHA must never trigger a new revision.
	hash := payloadHash(data)
	var st state
	path := filepath.Join(c.Dir, "personal-ime.json")
	raw, err = os.ReadFile(path)
	if os.IsNotExist(err) {
		var id [16]byte
		rand.Read(id[:])
		st.Source = hex.EncodeToString(id[:])
	} else if err != nil || json.Unmarshal(raw, &st) != nil || !imepack.Hex(st.Source, 16) || st.Revision == 0 {
		return "", nil, report, unavailable
	} else if p, e := imepack.Parse(st.Pack); e != nil || !p.Personal || p.Revision != st.Revision || payloadHash(st.Pack) != st.Hash {
		return "", nil, report, unavailable
	}
	if st.Base != imepack.BaseVersion || st.Hash != hash {
		st.Base = imepack.BaseVersion
		st.Hash = hash
		st.Revision++
		st.Pack, err = imepack.Encode(true, st.Revision, words)
		if err != nil {
			return "", nil, report, err
		}
		raw, err = json.Marshal(st)
		if err != nil || write(path, raw) != nil {
			return "", nil, report, unavailable
		}
	}
	export := filepath.Join(c.Dir, "personal-ime.pack")
	if b, e := os.ReadFile(export); e != nil || !bytes.Equal(b, st.Pack) {
		if write(export, st.Pack) != nil {
			return "", nil, report, unavailable
		}
	}
	return st.Source, st.Pack, report, nil
}
