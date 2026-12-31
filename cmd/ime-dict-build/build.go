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
	return dictionaryWithCap(entries, limit, 0)
}

func dictionaryWithCap(entries []entry, limit, maxWords int) []imepack.Word {
	return dictionaryWithBudget(entries, limit, nil, maxWords, 0, 0, false)
}

func dictionaryWithLM(entries []entry, limit int, lm *languageModel) []imepack.Word {
	return dictionaryWithBudget(entries, limit, lm, 0, 0, 900000, true)
}

func dictionaryWithBudget(entries []entry, limit int, lm *languageModel, maxMultiWords, edgeReserve, maxEdgesCap int, preserveFull bool) []imepack.Word {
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
	ids := make(map[string]int, len(words))
	remaining := limit - imepack.Header
	wordBudget := remaining
	if !preserveFull && edgeReserve > 0 {
		wordBudget = max(0, remaining-edgeReserve)
	}
	multiCount := 0
	for i, w := range words {
		isSingle := utf8.RuneCountInString(w.Text) == 1
		if maxMultiWords > 0 && !isSingle && multiCount >= maxMultiWords {
			words = words[:i]
			break
		}
		cost := 24 + len(w.Text)
		for _, r := range w.Readings {
			cost += 32 + len(r.Full) + len(r.Short)
		}
		if preserveFull {
			remaining -= cost
			if remaining < 0 {
				words = words[:i]
				remaining = 0
				break
			}
		} else {
			budget := wordBudget
			if isSingle {
				budget = remaining
			}
			if cost > budget {
				words = words[:i]
				break
			}
			remaining -= cost
			wordBudget -= cost
		}
		if !isSingle {
			multiCount++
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
	weights := make([]map[string]int, len(words))
	for i, m := range counts {
		if len(m) == 0 {
			continue
		}
		var peak int64
		for _, n := range m {
			peak = max(peak, n)
		}
		weights[i] = make(map[string]int, len(m))
		for target, n := range m {
			weights[i][target] = 1 + int(1023*n/peak)
		}
	}
	// Fuse libime-lm 2-gram transition probabilities into base-zh.pack Viterbi edges.
	if lm != nil {
		lmToWord := make([]int, len(lm.tokens))
		for i, tok := range lm.tokens {
			if wid, ok := ids[tok]; ok && han(tok) {
				lmToWord[i] = wid
			} else {
				lmToWord[i] = -1
			}
		}
		for _, b := range lm.bigrams {
			from := lmToWord[b.from]
			to := lmToWord[b.to]
			if from < 0 || to < 0 || from == to {
				continue
			}
			if b.prob < -3.6 {
				continue
			}
			// Keep general LM transition weights in 1..512 (< splitPenalty 768) so they
			// guide whole-sentence disambiguation without incentivizing spurious splits.
			w := int(math.Round((float64(b.prob) + 3.8) / 3.4 * 512))
			w = max(1, min(512, w))
			target := words[to].Text
			if weights[from] == nil {
				weights[from] = map[string]int{target: w}
			} else if w > weights[from][target] {
				weights[from][target] = w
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
	for i, m := range weights {
		if len(m) == 0 {
			continue
		}
		local := make([]link, 0, len(m))
		for target, w := range m {
			local = append(local, link{i, imepack.Edge{Target: target, Weight: w}})
		}
		slices.SortFunc(local, compare)
		links = append(links, local[:min(16, len(local))]...)
	}
	slices.SortFunc(links, compare)
	maxEdges := remaining / 8
	if lm != nil {
		capEdges := maxEdgesCap
		if capEdges <= 0 {
			capEdges = 900000
		}
		maxEdges = min(maxEdges, capEdges)
	}
	for _, l := range links[:min(len(links), maxEdges)] {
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
