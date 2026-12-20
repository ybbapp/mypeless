// Package imepack implements the MPY1 dictionary and reference decoder.
package imepack

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const (
	Header      = 96
	MaxBase     = 40 << 20
	MaxEnglish  = 16 << 20
	MaxDomain   = 8 << 20
	MaxDomains  = 4
	MaxPersonal = 128 << 10
	BaseVersion = 1
	block       = 256
)

var le = binary.LittleEndian
var invalid = errors.New("invalid MPY1 dictionary")

type Reading struct{ Full, Short string }
type Edge struct {
	Target string
	Weight int
}

type Word struct {
	Text     string
	Freq     int
	Pinned   bool
	Readings []Reading
	Edges    []Edge
}

type row struct {
	word int
	Reading
}

type indexRow struct{ ID, Best uint32 }
type Pack struct {
	Personal bool
	Revision uint64
	Words    []Word
	rows     []row
	indexes  [2][]indexRow
}

type wordRecord struct {
	Off          uint32
	Size, Flags  uint16
	Freq, Start  uint32
	Count, Bonus uint16
	Reserved     uint32
}

type readingRecord struct {
	Word, Full, Short uint32
	F, S              uint8
	Reserved          uint16
}

type edgeRecord struct {
	Target           uint32
	Weight, Reserved uint16
}

func Letters(s string) bool {
	return len(s) > 0 && len(s) <= 64 && strings.IndexFunc(s, func(c rune) bool { return c < 'a' || c > 'z' }) < 0
}

func Syllables(parts []string) (Reading, error) {
	var short strings.Builder
	for _, part := range parts {
		if !Letters(part) {
			return Reading{}, invalid
		}
		short.WriteByte(part[0])
	}
	r := Reading{strings.Join(parts, ""), short.String()}
	if !Letters(r.Full) {
		return Reading{}, invalid
	}
	return r, nil
}

func (p *Pack) bonus(id int) int {
	if !p.Personal {
		return 0
	}
	if p.Words[id].Pinned {
		return 768
	}
	return 256
}

func (p *Pack) key(id uint32, kind int) string {
	if kind == 0 {
		return p.rows[id].Full
	}
	return p.rows[id].Short
}

func (p *Pack) priority(a, b uint32) int {
	x, y := p.rows[a].word, p.rows[b].word
	return cmp.Or(p.bonus(y)-p.bonus(x), p.Words[y].Freq-p.Words[x].Freq, x-y, cmp.Compare(a, b))
}

func (p *Pack) index(kind int) []indexRow {
	list := make([]indexRow, len(p.rows))
	for i := range list {
		list[i].ID = uint32(i)
	}
	slices.SortFunc(list, func(a, b indexRow) int {
		return cmp.Or(strings.Compare(p.key(a.ID, kind), p.key(b.ID, kind)), cmp.Compare(a.ID, b.ID))
	})
	for chunk := range slices.Chunk(list, block) {
		best := slices.MinFunc(chunk, func(a, b indexRow) int { return p.priority(a.ID, b.ID) }).ID
		for i := range chunk {
			chunk[i].Best = best
		}
	}
	return list
}

func (r Reading) valid() bool {
	if !Letters(r.Full) || !Letters(r.Short) || r.Full[0] != r.Short[0] {
		return false
	}
	// Every subsequent initial must occur in sequence after the first one.
	full := r.Full[1:]
	for i := 1; i < len(r.Short); i++ {
		pos := strings.IndexByte(full, r.Short[i])
		if pos < 0 {
			return false
		}
		full = full[pos+1:]
	}
	return true
}

func lessEdge(a, b Edge) int { return cmp.Or(b.Weight-a.Weight, strings.Compare(a.Target, b.Target)) }
func Encode(personal bool, rev uint64, words []Word) ([]byte, error) {
	p := Pack{Personal: personal, Revision: rev, Words: slices.Clone(words)}
	slices.SortFunc(p.Words, func(a, b Word) int { return strings.Compare(a.Text, b.Text) })
	return p.marshal()
}

func (p *Pack) marshal() ([]byte, error) {
	limit := MaxBase
	if p.Personal {
		limit = MaxPersonal
	}
	if p.Revision == 0 || !p.Personal && (p.Revision != 1 || len(p.Words) == 0) || len(p.Words) > limit/24 {
		return nil, invalid
	}
	ids := map[string]uint32{}
	pool := []byte{}
	words := make([]wordRecord, len(p.Words))
	var edges []edgeRecord
	var readings []readingRecord
	add := func(s string) uint32 { off := len(pool); pool = append(pool, s...); return uint32(off) }
	for i, w := range p.Words {
		if len(w.Text) == 0 || len(w.Text) > 144 || !utf8.ValidString(w.Text) || !norm.NFC.IsNormalString(w.Text) ||
			i > 0 && p.Words[i-1].Text >= w.Text || w.Freq < 1 || w.Freq > 2147483647 ||
			!p.Personal && w.Pinned || len(w.Readings) == 0 || len(w.Edges) > 16 || p.Personal && len(w.Edges) > 0 {
			return nil, invalid
		}
		ids[w.Text] = uint32(i)
		words[i] = wordRecord{Off: add(w.Text), Size: uint16(len(w.Text)), Freq: uint32(w.Freq), Bonus: uint16(p.bonus(i))}
		if w.Pinned {
			words[i].Flags = 1
		}
	}
	for i, w := range p.Words {
		keys := slices.Clone(w.Readings)
		slices.SortFunc(keys, func(a, b Reading) int {
			return cmp.Or(strings.Compare(a.Full, b.Full), strings.Compare(a.Short, b.Short))
		})
		for j, r := range keys {
			if !r.valid() || j > 0 && r == keys[j-1] {
				return nil, invalid
			}
			p.rows = append(p.rows, row{i, r})
			if len(p.rows) > limit/32 {
				return nil, invalid
			}
			readings = append(readings, readingRecord{uint32(i), add(r.Full), add(r.Short), uint8(len(r.Full)), uint8(len(r.Short)), 0})
		}
		words[i].Start = uint32(len(edges))
		words[i].Count = uint16(len(w.Edges))
		seen := map[string]bool{}
		links := slices.Clone(w.Edges)
		slices.SortFunc(links, lessEdge)
		for _, link := range links {
			id, ok := ids[link.Target]
			if !ok || seen[link.Target] || link.Weight < 1 || link.Weight > 1024 {
				return nil, invalid
			}
			seen[link.Target] = true
			edges = append(edges, edgeRecord{id, uint16(link.Weight), 0})
		}
	}
	size := Header + 24*len(words) + 32*len(readings) + 8*len(edges) + len(pool)
	if size > limit {
		return nil, invalid
	}
	data := make([]byte, Header, size)
	copy(data, "MPY1")
	data[4] = 1
	if p.Personal {
		data[6] = 1
	}
	data[7] = Header
	le.PutUint32(data[8:], BaseVersion)
	le.PutUint32(data[12:], uint32(size))
	le.PutUint64(data[16:], p.Revision)
	for i, n := range []int{len(words), len(readings), len(edges), len(pool)} {
		le.PutUint32(data[24+4*i:], uint32(n))
	}
	for k := range p.indexes {
		p.indexes[k] = p.index(k)
	}
	for _, table := range []any{words, readings, p.indexes[0], p.indexes[1], edges} {
		var err error
		data, err = binary.Append(data, le, table)
		if err != nil {
			return nil, err
		}
	}
	data = append(data, pool...)
	sum := sha256.Sum256(data)
	copy(data[64:], sum[:])
	return data, nil
}

func Parse(data []byte) (*Pack, error) {
	if len(data) < Header || len(data) > MaxBase || string(data[:4]) != "MPY1" || data[6] > 1 || data[6] == 1 && len(data) > MaxPersonal {
		return nil, invalid
	}
	u := func(at int) uint64 { return uint64(le.Uint32(data[at:])) }
	w, r, e, s := u(24), u(28), u(32), u(36)
	if Header+24*w+32*r+8*e+s != uint64(len(data)) || u(12) != uint64(len(data)) || w > r {
		return nil, invalid
	}
	words := make([]wordRecord, w)
	readings := make([]readingRecord, r)
	edges := make([]edgeRecord, e)
	buf := bytes.NewReader(data[Header:])
	if binary.Read(buf, le, words) != nil || binary.Read(buf, le, readings) != nil {
		return nil, invalid
	}
	buf.Seek(int64(16*r), 1)
	if binary.Read(buf, le, edges) != nil {
		return nil, invalid
	}
	pool := data[len(data)-int(s):]
	str := func(off uint32, n int) string {
		if uint64(off)+uint64(n) > s || n > 144 {
			return ""
		}
		return string(pool[int(off) : int(off)+n])
	}
	p := &Pack{Personal: data[6] == 1, Revision: le.Uint64(data[16:]), Words: make([]Word, w)}
	for i, x := range words {
		p.Words[i] = Word{Text: str(x.Off, int(x.Size)), Freq: int(x.Freq), Pinned: x.Flags == 1}
	}
	for _, x := range readings {
		if uint64(x.Word) >= w {
			return nil, invalid
		}
		word := &p.Words[x.Word]
		word.Readings = append(word.Readings, Reading{str(x.Full, int(x.F)), str(x.Short, int(x.S))})
	}
	cursor := 0
	for i, x := range words {
		count := int(x.Count)
		if count > 16 || cursor+count > len(edges) {
			return nil, invalid
		}
		for _, link := range edges[cursor : cursor+count] {
			if uint64(link.Target) >= w {
				return nil, invalid
			}
			p.Words[i].Edges = append(p.Words[i].Edges, Edge{p.Words[link.Target].Text, int(link.Weight)})
		}
		cursor += count
	}
	// Canonical reconstruction checks reserved bits, offsets, permutations,
	// block winners, table ordering and the digest together.
	canonical, err := p.marshal()
	if err != nil || !bytes.Equal(canonical, data) {
		return nil, invalid
	}
	return p, nil
}
