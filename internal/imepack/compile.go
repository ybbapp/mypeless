package imepack

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

var errEmptyDomainPack = errors.New("no valid words to compile into domain pack")

// WordInput represents a single candidate dictionary entry for MPY1 domain compilation.
type WordInput struct {
	Text      string
	Syllables []string
	Freq      int
}

// CompiledStats summarizes a compiled MPY1 domain dictionary pack.
type CompiledStats struct {
	Words     int
	Truncated int
	Bytes     int
	SHA256    string
}

// CompileDomainPack compiles inputs into deterministic MPY1 domain pack bytes
// strictly bounded by MaxDomain (8 MiB).
func CompileDomainPack(inputs []WordInput) ([]byte, CompiledStats, error) {
	return CompileDomainPackWithLimit(inputs, MaxDomain)
}

// CompileDomainPackWithLimit compiles inputs into deterministic MPY1 domain pack bytes
// strictly bounded by byteLimit (capped at MaxDomain).
func CompileDomainPackWithLimit(inputs []WordInput, byteLimit int) ([]byte, CompiledStats, error) {
	if byteLimit <= 0 || byteLimit > MaxDomain {
		byteLimit = MaxDomain
	}
	if byteLimit <= Header {
		return nil, CompiledStats{}, invalid
	}

	type acc struct {
		freq     int
		readings map[Reading]struct{}
	}
	byText := make(map[string]*acc, min(len(inputs), 4096))

	for _, in := range inputs {
		text := strings.TrimSpace(norm.NFC.String(in.Text))
		if len(text) == 0 || len(text) > 144 || !utf8.ValidString(text) || !norm.NFC.IsNormalString(text) {
			continue
		}
		reading, err := Syllables(in.Syllables)
		if err != nil {
			continue
		}
		// Pure-ASCII phrases must not receive short keys that hijack Chinese pinyin syllables.
		if !containsHan(text) {
			reading.Short = reading.Full
		}
		freq := max(1, min(2147483647, in.Freq))
		entry, ok := byText[text]
		if !ok {
			entry = &acc{
				freq:     freq,
				readings: map[Reading]struct{}{reading: {}},
			}
			byText[text] = entry
		} else {
			if freq > entry.freq {
				entry.freq = freq
			}
			entry.readings[reading] = struct{}{}
		}
	}

	if len(byText) == 0 {
		return nil, CompiledStats{}, errEmptyDomainPack
	}

	words := make([]Word, 0, len(byText))
	for text, entry := range byText {
		readings := make([]Reading, 0, len(entry.readings))
		for r := range entry.readings {
			readings = append(readings, r)
		}
		slices.SortFunc(readings, func(a, b Reading) int {
			return cmp.Or(strings.Compare(a.Full, b.Full), strings.Compare(a.Short, b.Short))
		})
		words = append(words, Word{
			Text:     text,
			Freq:     entry.freq,
			Readings: readings,
		})
	}

	// Rank highest-frequency words first with deterministic tie-breaking.
	slices.SortFunc(words, func(a, b Word) int {
		return cmp.Or(cmp.Compare(b.Freq, a.Freq), strings.Compare(a.Text, b.Text))
	})

	remaining := byteLimit - Header
	ids := make(map[string]int, len(words))
	truncated := 0
	selected := words
	for i, w := range words {
		cost := 24 + len(w.Text)
		for _, r := range w.Readings {
			cost += 32 + len(r.Full) + len(r.Short)
		}
		if cost > remaining {
			truncated = len(words) - i
			selected = words[:i]
			break
		}
		remaining -= cost
		ids[w.Text] = i
	}
	if len(selected) == 0 {
		return nil, CompiledStats{}, errEmptyDomainPack
	}

	// Generate internal compound-split edges within the remaining byte budget.
	if remaining >= 8 && len(selected) >= 2 {
		counts := make([]map[string]int64, len(selected))
		for _, w := range selected {
			for j := range w.Text {
				if j == 0 {
					continue
				}
				leftID, ok := ids[w.Text[:j]]
				if !ok {
					continue
				}
				right := w.Text[j:]
				if _, exists := ids[right]; !exists {
					continue
				}
				if counts[leftID] == nil {
					counts[leftID] = map[string]int64{}
				}
				counts[leftID][right] += int64(w.Freq)
			}
		}

		type link struct {
			id int
			Edge
		}
		compareLink := func(a, b link) int {
			return cmp.Or(
				cmp.Compare(b.Weight, a.Weight),
				strings.Compare(selected[a.id].Text, selected[b.id].Text),
				strings.Compare(a.Target, b.Target),
			)
		}
		var links []link
		for i, m := range counts {
			if len(m) == 0 {
				continue
			}
			var peak int64
			for _, n := range m {
				peak = max(peak, n)
			}
			local := make([]link, 0, len(m))
			for target, n := range m {
				weight := 1 + int(1023*n/peak)
				local = append(local, link{id: i, Edge: Edge{Target: target, Weight: weight}})
			}
			slices.SortFunc(local, compareLink)
			links = append(links, local[:min(16, len(local))]...)
		}
		slices.SortFunc(links, compareLink)
		maxEdges := remaining / 8
		for _, l := range links[:min(len(links), maxEdges)] {
			selected[l.id].Edges = append(selected[l.id].Edges, l.Edge)
		}
	}

	data, err := Encode(false, 1, selected)
	if err != nil {
		return nil, CompiledStats{}, err
	}
	if len(data) > byteLimit {
		return nil, CompiledStats{}, invalid
	}
	sum := sha256.Sum256(data)
	stats := CompiledStats{
		Words:     len(selected),
		Truncated: truncated,
		Bytes:     len(data),
		SHA256:    hex.EncodeToString(sum[:]),
	}
	return data, stats, nil
}
