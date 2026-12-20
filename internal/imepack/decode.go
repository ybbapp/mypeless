package imepack

import (
	"cmp"
	"container/heap"
	"math/bits"
	"slices"
	"strings"
)

type Decoder struct {
	Base, Personal *Pack
	Generation     uint64
	English        *Pack
	Domains        []*Pack
	Assoc          *Assoc
}

type Candidate struct {
	Text, Last         string
	Consumed           int
	Generation         uint64
	BaseID, PersonalID int
	Score              int
	Pinned             bool
	class, freq, bonus int
}

type item struct {
	id    uint32
	chunk []indexRow
}

type queue struct {
	p     *Pack
	items []item
}

func (q queue) Len() int           { return len(q.items) }
func (q queue) Less(i, j int) bool { return q.p.priority(q.items[i].id, q.items[j].id) < 0 }
func (q queue) Swap(i, j int)      { q.items[i], q.items[j] = q.items[j], q.items[i] }
func (q *queue) Push(x any)        { q.items = append(q.items, x.(item)) }
func (q *queue) Pop() any          { n := q.Len() - 1; x := q.items[n]; q.items = q.items[:n]; return x }
func (p *Pack) bounds(kind int, key string) (int, int, int) {
	list := p.indexes[kind]
	lower := func(s string) int {
		i, _ := slices.BinarySearchFunc(list, s, func(x indexRow, y string) int { return strings.Compare(p.key(x.ID, kind), y) })
		return i
	}
	return lower(key), lower(key + "\x00"), lower(key + "{")
}

func (p *Pack) top(kind, lo, hi, n int) []string {
	list := p.indexes[kind]
	q := &queue{p: p}
	for lo < hi {
		end := min((lo/block+1)*block, len(list))
		if lo%block == 0 && end <= hi {
			q.items = append(q.items, item{list[lo].Best, list[lo:end]})
			lo = end
		} else {
			q.items = append(q.items, item{id: list[lo].ID})
			lo++
		}
	}
	heap.Init(q)
	var out []string
	seen := map[int]bool{}
	for q.Len() > 0 && len(out) < n {
		x := heap.Pop(q).(item)
		if x.chunk != nil {
			for _, v := range x.chunk {
				heap.Push(q, item{id: v.ID})
			}
			continue
		}
		id := p.rows[x.id].word
		if !seen[id] {
			seen[id] = true
			out = append(out, p.Words[id].Text)
		}
	}
	return out
}

func (p *Pack) find(text string) int {
	if p != nil && text != "" {
		i, ok := slices.BinarySearchFunc(p.Words, text, func(w Word, s string) int { return strings.Compare(w.Text, s) })
		if ok {
			return i
		}
	}
	return -1
}

func (d Decoder) Next(prev string, k int) []Edge {
	if links := d.Assoc.Next(prev, k); len(links) > 0 {
		return links
	}
	id := d.Base.find(prev)
	if id < 0 || k <= 0 {
		return nil
	}
	links := d.Base.Words[id].Edges
	return slices.Clone(links[:min(len(links), k, 16)])
}

func (d Decoder) weight(id int, next string) int {
	if id >= 0 {
		for _, e := range d.Base.Words[id].Edges {
			if e.Target == next {
				return e.Weight
			}
		}
	}
	return 0
}

func (d Decoder) candidate(text string, n, class int, prev string) Candidate {
	c := Candidate{Text: text, Last: text, Consumed: n, Generation: d.Generation, BaseID: d.Base.find(text), PersonalID: d.Personal.find(text), class: class}
	if c.BaseID >= 0 {
		c.freq = d.Base.Words[c.BaseID].Freq
	}
	for _, p := range d.Domains[:min(len(d.Domains), MaxDomains)] {
		if id := p.find(text); id >= 0 {
			c.freq = max(c.freq, p.Words[id].Freq)
		}
	}
	if id := d.English.find(text); id >= 0 {
		c.freq = max(c.freq, d.English.Words[id].Freq)
	}
	if c.PersonalID >= 0 {
		w := d.Personal.Words[c.PersonalID]
		c.freq = max(c.freq, w.Freq)
		c.bonus = d.Personal.bonus(c.PersonalID)
		c.Pinned = w.Pinned
	}
	c.Score = 64*(bits.Len(uint(c.freq))-1) - 1152 + c.bonus + d.weight(d.Base.find(prev), text)
	if class == 1 {
		c.Score -= 192
	}
	return c
}

func (d Decoder) matches(key, prev string, dag bool, limit int) ([]Candidate, bool) {
	packs := append([]*Pack{d.Base, d.Personal, d.English}, d.Domains[:min(len(d.Domains), MaxDomains)]...)
	prefix := false
	var out []Candidate
	seen := map[string]bool{}
	for class := 0; class < 3; class++ {
		if dag && class == 2 {
			break
		}
		var group []Candidate
		for _, p := range packs {
			if p == nil {
				continue
			}
			for kind := range 2 {
				if class < 2 && kind != class || p == d.English && kind != 0 {
					continue
				}
				lo, mid, hi := p.bounds(kind, key)
				prefix = prefix || lo < hi
				if dag && p == d.English && len(key) < 2 {
					continue
				}
				if class == 2 {
					lo = mid
				} else {
					hi = mid
				}
				for _, text := range p.top(kind, lo, hi, limit) {
					if !seen[text] {
						seen[text] = true
						group = append(group, d.candidate(text, len(key), class, prev))
					}
				}
			}
		}
		slices.SortFunc(group, func(a, b Candidate) int {
			return cmp.Or(b.bonus-a.bonus, b.freq-a.freq, strings.Compare(a.Text, b.Text))
		})
		group = group[:min(limit, len(group))]
		if !dag {
			slices.SortFunc(group, func(a, b Candidate) int { return cmp.Or(b.Score-a.Score, strings.Compare(a.Text, b.Text)) })
		}
		out = append(out, group...)
	}
	return out, prefix
}

func (d Decoder) Lookup(raw, prev string) []Candidate {
	if !Letters(raw) {
		return nil
	}
	out, _ := d.matches(raw, prev, false, 32)
	return out
}

type path struct {
	Candidate
	count int
	back  *path
}

// Materialize only winning paths and ties. Other paths keep a backpointer.
func (p *path) output() string {
	if p.count > 1 && p.Text == "" {
		p.Text = p.back.output() + p.Last
	}
	return p.Text
}

func order(a, b *path) int {
	if diff := cmp.Or(b.Score-a.Score, a.count-b.count); diff != 0 {
		return diff
	}
	return cmp.Or(strings.Compare(a.output(), b.output()), strings.Compare(a.Last, b.Last))
}

func beam(paths map[string]*path) []*path {
	var list []*path
	for _, p := range paths {
		list = append(list, p)
	}
	slices.SortFunc(list, order)
	return list[:min(len(list), 16)]
}

// Decode limits the visible list independently of the fixed 16-path beam.
func (d Decoder) Decode(raw, prev string, limits ...int) []Candidate {
	limit := 32
	if len(limits) > 0 {
		limit = min(limits[0], 100)
		if limit <= 0 {
			return nil
		}
	}
	original := raw
	raw = strings.ToLower(raw)
	if len(raw) != len(original) || len(raw) == 0 || len(raw) > 64 || !Letters(strings.ReplaceAll(raw, "'", "")) {
		return nil
	}
	graph := make([]map[string]*path, len(raw)+1)
	for i := range graph {
		graph[i] = map[string]*path{}
	}
	graph[0][prev] = &path{Candidate: Candidate{Last: prev, BaseID: d.Base.find(prev)}}
	longest := 0
	for i := range len(raw) {
		states := beam(graph[i])
		if len(states) == 0 {
			continue
		}
		if raw[i] == '\'' {
			for _, s := range states {
				graph[i+1][s.Last] = s
			}
			continue
		}
		for j := i + 1; j <= len(raw) && raw[j-1] != '\''; j++ {
			words, ok := d.matches(raw[i:j], "", true, 16)
			if !ok {
				break
			}
			if i == 0 && len(words) > 0 && j < len(raw) {
				longest = j
			}
			for _, word := range words {
				for _, s := range states {
					next := path{word, s.count + 1, s}
					if next.count > 1 {
						// Offset strong bigram weights on each additional word.
						next.Score -= 768
						next.Text = ""
					}
					next.Consumed = j
					next.Score += s.Score + d.weight(s.BaseID, word.Text)
					if old := graph[j][word.Text]; old == nil || order(&next, old) < 0 {
						copyPath := next
						graph[j][word.Text] = &copyPath
					}
				}
			}
		}
	}
	var out []Candidate
	type key struct {
		text string
		n    int
	}
	seen := map[key]bool{}
	add := func(c Candidate) {
		k := key{c.Text, c.Consumed}
		if !seen[k] {
			seen[k] = true
			out = append(out, c)
		}
	}
	var all []Candidate
	if Letters(raw) {
		all, _ = d.matches(raw, prev, false, limit)
	}
	for _, c := range all {
		if c.Pinned && c.class < 2 {
			add(c)
		}
	}
	if best := beam(graph[len(raw)]); len(best) > 0 && best[0].count > 0 {
		c := best[0].Candidate
		c.Text = best[0].output()
		c.Consumed = len(raw)
		add(c)
	}
	if d.English != nil && len(raw) >= 4 && Letters(raw) {
		for _, c := range d.CompleteEnglish(original, 3) {
			add(c)
		}
	}
	for _, c := range all {
		add(c)
	}
	if longest > 0 && len(out) < limit {
		partial, _ := d.matches(raw[:longest], prev, false, limit)
		for _, c := range partial {
			if c.class < 2 {
				if raw[longest] == '\'' {
					c.Consumed++
				}
				add(c)
			}
		}
	}
	if len(out) == 0 {
		add(Candidate{Text: original, Consumed: len(raw), Generation: d.Generation, BaseID: -1, PersonalID: -1})
	}
	return out[:min(limit, len(out))]
}
