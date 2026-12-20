package main

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/imepack"
	"golang.org/x/text/unicode/norm"
)

type entry struct {
	text, spelling string
	freq           float64
	key            imepack.Reading
}

func rounded(f float64) int { return int(max(1, min(math.Round(f), 2147483647))) }
func parse(data []byte) ([]entry, error) {
	if len(data) < 4 || len(data)%2 != 0 || binary.LittleEndian.Uint16(data) != 0xfeff {
		return nil, errors.New("expected UTF-16LE BOM")
	}
	units := make([]uint16, len(data)/2-1)
	if _, err := binary.Decode(data[2:], binary.LittleEndian, units); err != nil {
		return nil, err
	}
	raw := string(utf16.Decode(units))
	if strings.ContainsRune(raw, utf8.RuneError) {
		return nil, errors.New("invalid UTF-16")
	}
	var entries []entry
	for i, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) < 4 {
			return nil, fmt.Errorf("invalid row %d", i+1)
		}
		f, err := strconv.ParseFloat(fields[1], 64)
		_, flagErr := strconv.Atoi(fields[2])
		if err != nil || flagErr != nil || !(f > 0) || math.IsInf(f, 0) {
			return nil, fmt.Errorf("invalid frequency/flag at %d", i+1)
		}
		for j, s := range fields[3:] {
			fields[j+3] = strings.Map(func(c rune) rune {
				switch c {
				case 'ü', 'ǖ', 'ǘ', 'ǚ', 'ǜ':
					return 'v'
				case '1', '2', '3', '4', '5':
					return -1
				}
				return []rune(norm.NFD.String(string(c)))[0]
			}, strings.ToLower(s))
		}
		key, err := imepack.Syllables(fields[3:])
		if err != nil {
			return nil, fmt.Errorf("invalid reading at %d: %v", i+1, fields[3:])
		}
		entries = append(entries, entry{norm.NFC.String(fields[0]), strings.Join(fields[3:], " "), f, key})
	}
	slices.SortFunc(entries, func(a, b entry) int {
		return cmp.Or(strings.Compare(a.text, b.text), cmp.Compare(b.freq, a.freq), strings.Compare(a.spelling, b.spelling))
	})
	return entries, nil
}

func dictionary(entries []entry, limit int) []imepack.Word {
	var words []imepack.Word
	for _, x := range entries {
		if len(words) == 0 || words[len(words)-1].Text != x.text {
			words = append(words, imepack.Word{Text: x.text, Freq: rounded(x.freq)})
		}
		w := &words[len(words)-1]
		if !slices.Contains(w.Readings, x.key) {
			w.Readings = append(w.Readings, x.key)
		}
	}
	slices.SortFunc(words, func(a, b imepack.Word) int {
		singleA, singleB := utf8.RuneCountInString(a.Text) == 1, utf8.RuneCountInString(b.Text) == 1
		if singleA != singleB {
			if singleA {
				return -1
			}
			return 1
		}
		return cmp.Or(b.Freq-a.Freq, strings.Compare(a.Text, b.Text))
	})
	ids := map[string]int{}
	remaining := limit - imepack.Header
	for i, w := range words {
		remaining -= 24 + len(w.Text)
		for _, r := range w.Readings {
			remaining -= 32 + len(r.Full) + len(r.Short)
		}
		if remaining < 0 {
			words = words[:i]
			remaining = 0
			break
		}
		ids[w.Text] = i
	}
	counts := make([]map[string]int64, len(words))
	for _, w := range words {
		for j := range w.Text {
			if j == 0 {
				continue
			}
			id, ok := ids[w.Text[:j]]
			right := w.Text[j:]
			_, exists := ids[right]
			if ok && exists {
				if counts[id] == nil {
					counts[id] = map[string]int64{}
				}
				counts[id][right] += int64(w.Freq)
			}
		}
	}
	type link struct {
		id int
		imepack.Edge
	}
	var links []link
	compare := func(a, b link) int {
		return cmp.Or(b.Weight-a.Weight, strings.Compare(words[a.id].Text, words[b.id].Text), strings.Compare(a.Target, b.Target))
	}
	for i, m := range counts {
		var peak int64
		for _, n := range m {
			peak = max(peak, n)
		}
		var local []link
		for target, n := range m {
			local = append(local, link{i, imepack.Edge{Target: target, Weight: 1 + int(1023*n/peak)}})
		}
		slices.SortFunc(local, compare)
		links = append(links, local[:min(16, len(local))]...)
	}
	slices.SortFunc(links, compare)
	for _, l := range links[:min(len(links), remaining/8)] {
		words[l.id].Edges = append(words[l.id].Edges, l.Edge)
	}
	return words
}

func compile(data []byte) (map[string][]byte, error) {
	entries, err := parse(data)
	if err != nil {
		return nil, err
	}
	words := dictionary(entries, imepack.MaxBase)
	pack, err := imepack.Encode(false, 1, words)
	if err != nil {
		return nil, err
	}
	var tsv bytes.Buffer
	for _, x := range entries {
		fmt.Fprintf(&tsv, "%s\t%s\t%d\n", x.text, x.spelling, rounded(x.freq))
	}
	manifest, _ := json.MarshalIndent(map[string]any{"format": 1, "baseVersion": 1, "bytes": len(pack), "sha256": digest(pack), "readingsSha256": digest(tsv.Bytes()), "rows": len(entries), "words": len(words)}, "", "  ")
	return map[string][]byte{"base-zh.pack": pack, "readings.tsv": tsv.Bytes(), "manifest.json": append(manifest, 10)}, nil
}
