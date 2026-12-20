package imepack

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"maps"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

var invalidAssoc = errors.New("invalid MPA1 sidecar")

const MaxAssoc = 16 << 20

// Assoc uses the sorted tables directly. Keep the input immutable.
type Assoc struct{ sources, edges, pool []byte }

func assocHash(data []byte) []byte {
	h := sha256.New()
	h.Write(data[:32])
	h.Write(make([]byte, 32))
	h.Write(data[64:])
	return h.Sum(nil)
}

func EncodeAssoc(rows map[string][]Edge) ([]byte, error) {
	var sources, edges, pool []byte
	offsets := map[string]uint32{}
	ref := func(dst []byte, s string) []byte {
		off, ok := offsets[s]
		if !ok {
			off = uint32(len(pool))
			offsets[s] = off
			pool = append(pool, s...)
		}
		return le.AppendUint16(le.AppendUint32(dst, off), uint16(len(s)))
	}
	valid := func(s string) bool { return len(s) > 0 && len(s) <= 65535 && utf8.ValidString(s) }
	for _, s := range slices.Sorted(maps.Keys(rows)) {
		links := rows[s]
		if !valid(s) || len(links) == 0 || len(links) > 16 {
			return nil, invalidAssoc
		}
		sources = ref(sources, s)
		sources = le.AppendUint32(sources, uint32(len(edges)/8))
		sources = le.AppendUint16(sources, uint16(len(links)))
		links = slices.Clone(links)
		slices.SortFunc(links, lessEdge)
		seen := map[string]bool{}
		for _, e := range links {
			if !valid(e.Target) || seen[e.Target] || e.Weight < 1 || e.Weight > 65535 {
				return nil, invalidAssoc
			}
			seen[e.Target] = true
			edges = le.AppendUint16(ref(edges, e.Target), uint16(e.Weight))
		}
		if 64+len(sources)+len(edges)+len(pool) > MaxAssoc {
			return nil, invalidAssoc
		}
	}
	b := make([]byte, 64, 64+len(sources)+len(edges)+len(pool))
	copy(b, "MPA1")
	le.PutUint16(b[4:], 1)
	le.PutUint32(b[8:], uint32(cap(b)))
	le.PutUint32(b[12:], uint32(len(rows)))
	le.PutUint32(b[16:], uint32(len(edges)/8))
	le.PutUint32(b[20:], uint32(len(pool)))
	b = append(b, sources...)
	b = append(b, edges...)
	b = append(b, pool...)
	copy(b[32:], assocHash(b))
	return b, nil
}

func (a *Assoc) text(row []byte) string {
	start := uint64(le.Uint32(row))
	end := start + uint64(le.Uint16(row[4:]))
	if end > uint64(len(a.pool)) {
		return ""
	}
	return string(a.pool[start:end])
}

func ParseAssoc(b []byte) (*Assoc, error) {
	if len(b) < 64 || len(b) > MaxAssoc || string(b[:4]) != "MPA1" || le.Uint32(b[4:]) != 1 || le.Uint32(b[8:]) != uint32(len(b)) || le.Uint64(b[24:]) != 0 || !bytes.Equal(b[32:64], assocHash(b)) {
		return nil, invalidAssoc
	}
	end := 64 + 12*uint64(le.Uint32(b[12:]))
	pool := end + 8*uint64(le.Uint32(b[16:]))
	if pool+uint64(le.Uint32(b[20:])) != uint64(len(b)) || !utf8.Valid(b[pool:]) {
		return nil, invalidAssoc
	}
	a := &Assoc{b[64:end], b[end:pool], b[pool:]}
	prev := ""
	cursor := 0
	for rows := a.sources; len(rows) > 0; rows = rows[12:] {
		s := a.text(rows)
		n := int(le.Uint16(rows[10:]))
		if s <= prev || !utf8.ValidString(s) || le.Uint32(rows[6:]) != uint32(cursor) || n < 1 || n > 16 || cursor+n > len(a.edges)/8 {
			return nil, invalidAssoc
		}
		prev = s
		seen := map[string]bool{}
		last := 65536
		for range n {
			row := a.edges[cursor*8:]
			target := a.text(row)
			w := int(le.Uint16(row[6:]))
			if target == "" || !utf8.ValidString(target) || seen[target] || w == 0 || w > last {
				return nil, invalidAssoc
			}
			seen[target] = true
			last = w
			cursor++
		}
	}
	if cursor != len(a.edges)/8 {
		return nil, invalidAssoc
	}
	return a, nil
}

func (a *Assoc) Next(prev string, k int) []Edge {
	if a == nil || k <= 0 {
		return nil
	}
	i, ok := sort.Find(len(a.sources)/12, func(i int) int { return strings.Compare(prev, a.text(a.sources[12*i:])) })
	if !ok {
		return nil
	}
	src := a.sources[12*i:]
	start := int(le.Uint32(src[6:]))
	n := min(k, int(le.Uint16(src[10:])))
	out := make([]Edge, n)
	for j := range out {
		row := a.edges[8*(start+j):]
		out[j] = Edge{Target: a.text(row), Weight: int(le.Uint16(row[6:]))}
	}
	return out
}
