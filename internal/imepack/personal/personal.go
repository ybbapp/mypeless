// Package personal is desktop-only. The wire codec has no STT dependency.
package personal

import (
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
	"strings"
	"sync"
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

func project(s stt.VocabularySnapshot, tbl *imepack.ReadingTable, over map[string][]string) ([]imepack.Word, Report, error) {
	var report Report
	if s.Version != 2 || s.Terms == nil || s.Corrections == nil {
		return nil, report, unavailable
	}
	for text, parts := range over {
		if !imepack.ValidReading(text, parts) || !norm.NFC.IsNormalString(text) {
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
		u := imepack.Units(text)
		if len(u) == 0 {
			continue
		}
		parts, ok := over[text]
		if !ok {
			if prons, found := tbl.Pronounce(text); found && len(prons) > 0 {
				parts = prons[0]
			}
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
		if !imepack.HasHan(u) {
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
	m, err := imepack.LoadReadingTable(raw)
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
