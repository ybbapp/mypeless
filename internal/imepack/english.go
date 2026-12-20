package imepack

import (
	"cmp"
	"slices"
	"strings"
)

func ParseEnglish(data []byte) (*Pack, error) {
	if len(data) > MaxEnglish {
		return nil, invalid
	}
	p, err := Parse(data)
	if err != nil || p.Personal {
		return nil, invalid
	}
	for _, r := range p.rows {
		if r.Full != r.Short || r.Full != strings.ToLower(strings.ReplaceAll(p.Words[r.word].Text, " ", "")) {
			return nil, invalid
		}
	}
	return p, nil
}

func (d *Decoder) AddDomain(data []byte) error {
	if len(d.Domains) >= MaxDomains || len(data) > MaxDomain {
		return invalid
	}
	p, err := Parse(data)
	if err != nil || p.Personal {
		return invalid
	}
	d.Domains = append(d.Domains, p)
	return nil
}

// CompleteEnglish tries exact and prefix matches before bounded one-edit suggestions.
func (d Decoder) CompleteEnglish(raw string, k int) []Candidate {
	p := d.English
	key := strings.ToLower(raw)
	if p == nil || len(key) != len(raw) || !Letters(key) || k <= 0 {
		return nil
	}
	k = min(k, 100)
	lo, mid, hi := p.bounds(0, key)
	var out []Candidate
	for _, text := range p.top(0, lo, mid, k) {
		out = append(out, d.candidate(text, len(raw), 0, ""))
	}
	for _, text := range p.top(0, mid, hi, k-len(out)) {
		out = append(out, d.candidate(text, len(raw), 2, ""))
	}
	if lo != mid || len(out) == k || len(key) < 4 || len(key) > 24 {
		return out
	}
	var edits []Candidate
	seen := map[string]bool{}
	for _, c := range out {
		seen[c.Text] = true
	}
	try := func(s string) {
		i, ok := slices.BinarySearchFunc(p.indexes[0], s, func(row indexRow, word string) int { return strings.Compare(p.key(row.ID, 0), word) })
		if !ok {
			return
		}
		for ; i < len(p.indexes[0]); i++ {
			id := p.indexes[0][i].ID
			if p.key(id, 0) != s {
				break
			}
			text := p.Words[p.rows[id].word].Text
			if !seen[text] {
				seen[text] = true
				edits = append(edits, d.candidate(text, len(raw), 3, ""))
			}
		}
	}
	for i := 0; i <= len(key); i++ {
		if i+1 < len(key) {
			try(key[:i] + key[i+1:i+2] + key[i:i+1] + key[i+2:])
		}
		if i < len(key) {
			try(key[:i] + key[i+1:])
		}
		for c := 'a'; c <= 'z'; c++ {
			try(key[:i] + string(c) + key[i:])
			if i < len(key) {
				try(key[:i] + string(c) + key[i+1:])
			}
		}
	}
	slices.SortFunc(edits, func(a, b Candidate) int { return cmp.Or(b.freq-a.freq, strings.Compare(a.Text, b.Text)) })
	return append(out, edits[:min(len(edits), k-len(out))]...)
}
