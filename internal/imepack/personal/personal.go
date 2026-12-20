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

func english(c rune) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func units(text string) []string {
	var out []string
	for len(text) > 0 {
		c, size := utf8.DecodeRuneInString(text)
		if english(c) {
			for size < len(text) && english(rune(text[size])) {
				size++
			}
		} else if !unicode.Is(unicode.Han, c) {
			return nil
		}
		out = append(out, text[:size])
		text = text[size:]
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

func table(data []byte) (map[string]pronunciation, error) {
	m := map[string]pronunciation{}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		f := strings.Split(scanner.Text(), "\t")
		if len(f) != 3 {
			return nil, unavailable
		}
		n, err := strconv.Atoi(f[2])
		parts := strings.Split(f[1], " ")
		if err != nil || n < 1 || !utf8.ValidString(f[0]) || len(parts) != utf8.RuneCountInString(f[0]) {
			return nil, unavailable
		}
		if _, err := imepack.Syllables(parts); err != nil {
			return nil, unavailable
		}
		if n > m[f[0]].freq {
			m[f[0]] = pronunciation{parts, n}
		}
	}
	if len(m) == 0 || scanner.Err() != nil {
		return nil, unavailable
	}
	return m, nil
}

func pronounce(u []string, m map[string]pronunciation) []string {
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
			if x, ok := m[strings.Join(u[:end], "")]; ok {
				parts = append(parts, x.parts...)
				break
			}
			end--
		}
		if end == 0 {
			return nil
		}
		u = u[end:]
	}
	return parts
}

func project(s stt.VocabularySnapshot, m map[string]pronunciation, over map[string][]string) ([]imepack.Word, Report, error) {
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
			parts = pronounce(u, m)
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
		if len(selected) >= 500 || size > imepack.MaxPersonal {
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
