package imepack

import (
	"cmp"
	"container/heap"
	"math/bits"
	"slices"
	"strings"
	"unicode"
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

var chineseModeTwoLetterEnglish = map[string]bool{
	"AI": true, "UI": true, "UX": true, "OS": true, "IP": true,
	"PR": true, "CI": true, "CD": true, "DB": true, "QA": true,
	"PM": true, "OK": true, "VS": true, "TV": true, "VR": true,
	"AR": true, "IO": true, "JS": true, "TS": true, "Go": true,
	"ID": true, "HR": true, "VP": true, "IT": true, "PC": true,
	"KV": true,
}

var qwertyNeighbors = [26]string{
	'a' - 'a': "qwsz",
	'b' - 'a': "vghn",
	'c' - 'a': "xdfv",
	'd' - 'a': "serfcx",
	'e' - 'a': "wrds",
	'f' - 'a': "drtgvc",
	'g' - 'a': "ftyhbv",
	'h' - 'a': "gyujnb",
	'i' - 'a': "uokj",
	'j' - 'a': "huikmn",
	'k' - 'a': "mjiol",
	'l' - 'a': "kop",
	'm' - 'a': "njk",
	'n' - 'a': "mbhj",
	'o' - 'a': "iplk",
	'p' - 'a': "ol",
	'q' - 'a': "wa",
	'r' - 'a': "etfd",
	's' - 'a': "awedxz",
	't' - 'a': "rygf",
	'u' - 'a': "yijh",
	'v' - 'a': "cfgb",
	'w' - 'a': "qesa",
	'x' - 'a': "zsdc",
	'y' - 'a': "tuhg",
	'z' - 'a': "asx",
}

func containsHan(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0
}

func hasUpperASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= 'A' && s[i] <= 'Z' {
			return true
		}
	}
	return false
}

func hasASCIILetter(s string) bool {
	for i := range len(s) {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
			return true
		}
	}
	return false
}

func allowEnglishInChinese(word, key string, hasChineseExact bool) bool {
	if len(key) < 2 {
		return false
	}
	if len(key) == 2 {
		return chineseModeTwoLetterEnglish[word]
	}
	if len(key) == 3 {
		return hasUpperASCII(word) || !hasChineseExact
	}
	return true
}

func isPinyinVowel(c byte) bool {
	return c == 'a' || c == 'e' || c == 'i' || c == 'o' || c == 'u' || c == 'v'
}

type fuzzyVariant struct {
	key     string
	penalty int
}

func generateChineseFuzzyVariants(raw string, phoneticOnly bool) []fuzzyVariant {
	if len(raw) < 2 || len(raw) > 20 || strings.ContainsRune(raw, '\'') {
		return nil
	}
	var out []fuzzyVariant
	seen := map[string]int{raw: 0}
	add := func(s string, penalty int) {
		if len(s) == 0 || len(s) > 24 || len(out) >= 32 {
			return
		}
		if prev, ok := seen[s]; ok {
			if penalty < prev {
				seen[s] = penalty
				for i := range out {
					if out[i].key == s {
						out[i].penalty = penalty
						break
					}
				}
			}
			return
		}
		seen[s] = penalty
		out = append(out, fuzzyVariant{key: s, penalty: penalty})
	}

	// 1. ü spelling compatibility (j/q/x/y + v -> u; l/n + ue/ve/u/v)
	if strings.ContainsRune(raw, 'v') {
		b := []byte(raw)
		changed := false
		for i := 1; i < len(b); i++ {
			if b[i] == 'v' && (b[i-1] == 'j' || b[i-1] == 'q' || b[i-1] == 'x' || b[i-1] == 'y') {
				b[i] = 'u'
				changed = true
			}
		}
		if changed {
			add(string(b), 160)
		}
	}
	for _, pair := range [][2]string{{"lue", "lve"}, {"lve", "lue"}, {"nue", "nve"}, {"nve", "nue"}} {
		if strings.Contains(raw, pair[0]) {
			add(strings.Replace(raw, pair[0], pair[1], 1), 160)
		}
	}
	if len(raw) <= 4 {
		for _, pair := range [][2]string{{"lu", "lv"}, {"lv", "lu"}, {"nu", "nv"}, {"nv", "nu"}} {
			if strings.Contains(raw, pair[0]) {
				add(strings.Replace(raw, pair[0], pair[1], 1), 160)
			}
		}
	}

	// 2. Flat / retroflex initials (z<->zh, c<->ch, s<->sh)
	type site struct {
		pos    int
		remove bool
	}
	var sites []site
	for i := 0; i < len(raw) && len(sites) < 2; i++ {
		c := raw[i]
		if c != 'z' && c != 'c' && c != 's' {
			continue
		}
		if i > 0 {
			p := raw[i-1]
			if !isPinyinVowel(p) && p != 'n' && p != 'g' {
				continue
			}
		}
		if i+1 < len(raw) && raw[i+1] == 'h' {
			sites = append(sites, site{pos: i, remove: true})
		} else if i+1 < len(raw) && isPinyinVowel(raw[i+1]) {
			sites = append(sites, site{pos: i, remove: false})
		}
	}
	applySite := func(s string, st site) string {
		if st.remove {
			return s[:st.pos+1] + s[st.pos+2:]
		}
		return s[:st.pos+1] + "h" + s[st.pos+1:]
	}
	for _, st := range sites {
		add(applySite(raw, st), 160)
	}
	if len(sites) == 2 {
		// Apply right-most site first so index of left-most stays valid.
		both := applySite(applySite(raw, sites[1]), sites[0])
		add(both, 192)
	}

	// 3. Front / back nasals (an<->ang, en<->eng, in<->ing), merged ng+g (yingai->yinggai), and in->ian (mingtin->mingtian)
	for i := 0; i+1 < len(raw); i++ {
		if raw[i+1] != 'n' || (raw[i] != 'a' && raw[i] != 'e' && raw[i] != 'i' && raw[i] != 'o') {
			continue
		}
		if i+2 < len(raw) && raw[i+2] == 'g' {
			if i+3 < len(raw) && (raw[i+3] == 'a' || raw[i+3] == 'e' || raw[i+3] == 'o' || raw[i+3] == 'u') {
				add(raw[:i+3]+"g"+raw[i+3:], 160)
			}
			if raw[i] != 'o' {
				add(raw[:i+2]+raw[i+3:], 160)
			}
		} else if i+2 == len(raw) || !isPinyinVowel(raw[i+2]) {
			if raw[i] != 'o' {
				add(raw[:i+2]+"g"+raw[i+2:], 160)
				if raw[i] == 'i' {
					add(raw[:i+1]+"an"+raw[i+2:], 200)
				}
			}
		}
	}

	if phoneticOnly || len(raw) < 4 {
		return out
	}

	// 4. Double-tap deduplication (niihao->nihao, wommen->women)
	for i := 0; i+1 < len(raw); i++ {
		if raw[i] == raw[i+1] {
			add(raw[:i]+raw[i+1:], 192)
		}
	}

	// 5. Adjacent transposition (nhiao->nihao, womne->women, shenem->shenme, kyei->keyi)
	for i := 0; i+1 < len(raw); i++ {
		if raw[i] != raw[i+1] {
			add(raw[:i]+raw[i+1:i+2]+raw[i:i+1]+raw[i+2:], 224)
		}
	}

	// 6. Missing trailing letter for multi-syllable phrases (buhaoyis->buhaoyisi)
	if len(raw) >= 5 {
		for _, tail := range []byte{'i', 'e', 'a', 'o', 'u', 'g', 'n'} {
			add(raw+string(tail), 256)
		}
	}
	return out
}

func generateQWERTYNeighborVariants(raw string) []fuzzyVariant {
	if len(raw) < 4 || len(raw) > 12 || strings.ContainsRune(raw, '\'') {
		return nil
	}
	var out []fuzzyVariant
	seen := map[string]bool{raw: true}
	for i := range len(raw) {
		c := raw[i]
		if c < 'a' || c > 'z' {
			continue
		}
		neighbors := qwertyNeighbors[c-'a']
		for j := range len(neighbors) {
			cand := raw[:i] + neighbors[j:j+1] + raw[i+1:]
			if !seen[cand] {
				seen[cand] = true
				out = append(out, fuzzyVariant{key: cand, penalty: 320})
				if len(out) >= 32 {
					return out
				}
			}
		}
	}
	return out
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

func (d Decoder) matches(key, prev string, dag, entire bool, limit int) ([]Candidate, bool) {
	packs := make([]*Pack, 0, 3+MaxDomains)
	packs = append(packs, d.Base, d.Personal)
	packs = append(packs, d.Domains[:min(len(d.Domains), MaxDomains)]...)
	packs = append(packs, d.English)
	prefix := false
	var out []Candidate
	seen := map[string]bool{}
	hasZhExact := false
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
				if p == d.English && len(key) < 2 {
					continue
				}
				if class == 2 {
					lo = mid
				} else {
					hi = mid
				}
				if p == d.English && class == 2 && len(key) < 3 {
					continue
				}
				for _, text := range p.top(kind, lo, hi, limit) {
					if kind == 1 {
						if !containsHan(text) {
							continue
						}
						if dag && !entire && hasASCIILetter(text) {
							continue
						}
					}
					if p == d.English && !allowEnglishInChinese(text, key, hasZhExact) {
						continue
					}
					if !seen[text] {
						seen[text] = true
						c := d.candidate(text, len(key), class, prev)
						if class == 0 && p != d.English && containsHan(text) {
							hasZhExact = true
						}
						group = append(group, c)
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

func (d Decoder) fuzzyChinese(raw, prev string, phoneticOnly bool, minFreq int) []Candidate {
	packs := make([]*Pack, 0, 2+MaxDomains)
	if d.Base != nil {
		packs = append(packs, d.Base)
	}
	if d.Personal != nil {
		packs = append(packs, d.Personal)
	}
	for _, p := range d.Domains[:min(len(d.Domains), MaxDomains)] {
		if p != nil {
			packs = append(packs, p)
		}
	}
	if len(packs) == 0 {
		return nil
	}
	hits := map[string]Candidate{}
	probe := func(variants []fuzzyVariant) {
		for _, v := range variants {
			for _, p := range packs {
				lo, mid, _ := p.bounds(0, v.key)
				if lo >= mid {
					continue
				}
				for _, text := range p.top(0, lo, mid, 3) {
					if !containsHan(text) {
						continue
					}
					c := d.candidate(text, len(raw), 0, prev)
					if c.freq < minFreq {
						continue
					}
					c.Score -= v.penalty
					if old, ok := hits[text]; !ok || c.Score > old.Score {
						hits[text] = c
					}
				}
			}
		}
	}
	probe(generateChineseFuzzyVariants(raw, phoneticOnly))
	bestPhaseAFreq := 0
	for _, c := range hits {
		bestPhaseAFreq = max(bestPhaseAFreq, c.freq)
	}
	if !phoneticOnly && bestPhaseAFreq < 50000 {
		probe(generateQWERTYNeighborVariants(raw))
	}
	if len(hits) == 0 {
		return nil
	}
	out := make([]Candidate, 0, len(hits))
	for _, c := range hits {
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b Candidate) int {
		return cmp.Or(b.Score-a.Score, b.freq-a.freq, strings.Compare(a.Text, b.Text))
	})
	return out[:min(len(out), 5)]
}

func (d Decoder) Lookup(raw, prev string) []Candidate {
	if !Letters(raw) {
		return nil
	}
	out, _ := d.matches(raw, prev, false, true, 32)
	return out
}

type path struct {
	Candidate
	count       int
	keyStart    int
	keyEnd      int
	midShort    bool
	hasMidShort bool
	back        *path
}

var validPinyinSyllables = map[string]bool{
	"a": true, "ai": true, "an": true, "ang": true, "ao": true,
	"ba": true, "bai": true, "ban": true, "bang": true, "bao": true, "bei": true, "ben": true, "beng": true, "bi": true, "bian": true, "biao": true, "bie": true, "bin": true, "bing": true, "bo": true, "bu": true,
	"ca": true, "cai": true, "can": true, "cang": true, "cao": true, "ce": true, "cei": true, "cen": true, "ceng": true, "cha": true, "chai": true, "chan": true, "chang": true, "chao": true, "che": true, "chen": true, "cheng": true, "chi": true, "chong": true, "chou": true, "chu": true, "chua": true, "chuai": true, "chuan": true, "chuang": true, "chui": true, "chun": true, "chuo": true, "ci": true, "cong": true, "cou": true, "cu": true, "cuan": true, "cui": true, "cun": true, "cuo": true,
	"da": true, "dai": true, "dan": true, "dang": true, "dao": true, "de": true, "dei": true, "den": true, "deng": true, "di": true, "dia": true, "dian": true, "diao": true, "die": true, "ding": true, "diu": true, "dong": true, "dou": true, "du": true, "duan": true, "dui": true, "dun": true, "duo": true,
	"e": true, "ei": true, "en": true, "eng": true, "er": true,
	"fa": true, "fan": true, "fang": true, "fei": true, "fen": true, "feng": true, "fiao": true, "fo": true, "fou": true, "fu": true,
	"ga": true, "gai": true, "gan": true, "gang": true, "gao": true, "ge": true, "gei": true, "gen": true, "geng": true, "gong": true, "gou": true, "gu": true, "gua": true, "guai": true, "guan": true, "guang": true, "gui": true, "gun": true, "guo": true,
	"ha": true, "hai": true, "han": true, "hang": true, "hao": true, "he": true, "hei": true, "hen": true, "heng": true, "hong": true, "hou": true, "hu": true, "hua": true, "huai": true, "huan": true, "huang": true, "hui": true, "hun": true, "huo": true,
	"ji": true, "jia": true, "jian": true, "jiang": true, "jiao": true, "jie": true, "jin": true, "jing": true, "jiong": true, "jiu": true, "ju": true, "juan": true, "jue": true, "jun": true,
	"ka": true, "kai": true, "kan": true, "kang": true, "kao": true, "ke": true, "kei": true, "ken": true, "keng": true, "kong": true, "kou": true, "ku": true, "kua": true, "kuai": true, "kuan": true, "kuang": true, "kui": true, "kun": true, "kuo": true,
	"la": true, "lai": true, "lan": true, "lang": true, "lao": true, "le": true, "lei": true, "leng": true, "li": true, "lia": true, "lian": true, "liang": true, "liao": true, "lie": true, "lin": true, "ling": true, "liu": true, "lo": true, "long": true, "lou": true, "lu": true, "luan": true, "lue": true, "lun": true, "luo": true, "lv": true, "lve": true,
	"ma": true, "mai": true, "man": true, "mang": true, "mao": true, "me": true, "mei": true, "men": true, "meng": true, "mi": true, "mian": true, "miao": true, "mie": true, "min": true, "ming": true, "miu": true, "mo": true, "mou": true, "mu": true,
	"na": true, "nai": true, "nan": true, "nang": true, "nao": true, "ne": true, "nei": true, "nen": true, "neng": true, "ni": true, "nian": true, "niang": true, "niao": true, "nie": true, "nin": true, "ning": true, "niu": true, "nong": true, "nou": true, "nu": true, "nuan": true, "nue": true, "nun": true, "nuo": true, "nv": true, "nve": true,
	"o": true, "ou": true,
	"pa": true, "pai": true, "pan": true, "pang": true, "pao": true, "pei": true, "pen": true, "peng": true, "pi": true, "pian": true, "piao": true, "pie": true, "pin": true, "ping": true, "po": true, "pou": true, "pu": true,
	"qi": true, "qia": true, "qian": true, "qiang": true, "qiao": true, "qie": true, "qin": true, "qing": true, "qiong": true, "qiu": true, "qu": true, "quan": true, "que": true, "qun": true,
	"ran": true, "rang": true, "rao": true, "re": true, "ren": true, "reng": true, "ri": true, "rong": true, "rou": true, "ru": true, "rua": true, "ruan": true, "rui": true, "run": true, "ruo": true,
	"sa": true, "sai": true, "san": true, "sang": true, "sao": true, "se": true, "sen": true, "seng": true, "sha": true, "shai": true, "shan": true, "shang": true, "shao": true, "she": true, "shei": true, "shen": true, "sheng": true, "shi": true, "shou": true, "shu": true, "shua": true, "shuai": true, "shuan": true, "shuang": true, "shui": true, "shun": true, "shuo": true, "si": true, "song": true, "sou": true, "su": true, "suan": true, "sui": true, "sun": true, "suo": true,
	"ta": true, "tai": true, "tan": true, "tang": true, "tao": true, "te": true, "tei": true, "teng": true, "ti": true, "tian": true, "tiao": true, "tie": true, "ting": true, "tong": true, "tou": true, "tu": true, "tuan": true, "tui": true, "tun": true, "tuo": true,
	"wa": true, "wai": true, "wan": true, "wang": true, "wei": true, "wen": true, "weng": true, "wo": true, "wu": true,
	"xi": true, "xia": true, "xian": true, "xiang": true, "xiao": true, "xie": true, "xin": true, "xing": true, "xiong": true, "xiu": true, "xu": true, "xuan": true, "xue": true, "xun": true,
	"ya": true, "yan": true, "yang": true, "yao": true, "ye": true, "yi": true, "yin": true, "ying": true, "yo": true, "yong": true, "you": true, "yu": true, "yuan": true, "yue": true, "yun": true,
	"za": true, "zai": true, "zan": true, "zang": true, "zao": true, "ze": true, "zei": true, "zen": true, "zeng": true, "zha": true, "zhai": true, "zhan": true, "zhang": true, "zhao": true, "zhe": true, "zhei": true, "zhen": true, "zheng": true, "zhi": true, "zhong": true, "zhou": true, "zhu": true, "zhua": true, "zhuai": true, "zhuan": true, "zhuang": true, "zhui": true, "zhun": true, "zhuo": true, "zi": true, "zong": true, "zou": true, "zu": true, "zuan": true, "zui": true, "zun": true, "zuo": true,
}

func pinyinSegmentMetrics(s string) (syllables int, fwdReach int, bwdReach int) {
	n := len(s)
	if n == 0 {
		return 0, 0, 0
	}
	const inf = 1 << 20
	dp := make([]int, n+1)
	for i := 1; i <= n; i++ {
		dp[i] = inf
	}
	for i := 0; i < n; i++ {
		if dp[i] >= inf {
			continue
		}
		if i > fwdReach {
			fwdReach = i
		}
		maxL := min(6, n-i)
		for l := 1; l <= maxL; l++ {
			if validPinyinSyllables[s[i:i+l]] {
				if dp[i]+1 < dp[i+l] {
					dp[i+l] = dp[i] + 1
				}
			}
		}
	}
	if dp[n] < inf {
		return dp[n], n, 0
	}
	for i := n; i >= 0; i-- {
		if dp[i] < inf {
			fwdReach = i
			break
		}
	}
	bdp := make([]bool, n+1)
	bdp[n] = true
	bwdReach = n
	for i := n - 1; i >= 0; i-- {
		maxL := min(6, n-i)
		for l := 1; l <= maxL; l++ {
			if bdp[i+l] && validPinyinSyllables[s[i:i+l]] {
				bdp[i] = true
				bwdReach = i
				break
			}
		}
	}
	return -1, fwdReach, bwdReach
}

func isQWERTYNeighbor(a, b byte) bool {
	if a < 'a' || a > 'z' || b < 'a' || b > 'z' {
		return false
	}
	return strings.IndexByte(qwertyNeighbors[a-'a'], b) >= 0
}

type sentenceVariant struct {
	key       string
	penalty   int
	syllables int
	phonetic  bool
}

func generateSentencePhoneticVariants(raw string) []sentenceVariant {
	n := len(raw)
	if n < 4 || n > 32 {
		return nil
	}
	var out []sentenceVariant
	seen := map[string]int{raw: 0}
	add := func(s string, penalty int) {
		if len(s) == 0 || len(s) > 36 {
			return
		}
		if prev, ok := seen[s]; ok && prev <= penalty {
			return
		}
		syl, _, _ := pinyinSegmentMetrics(s)
		if syl <= 0 {
			return
		}
		seen[s] = penalty
		out = append(out, sentenceVariant{key: s, penalty: penalty, syllables: syl, phonetic: true})
	}

	// 1. j/q/x/y + v -> u
	if strings.ContainsRune(raw, 'v') {
		b := []byte(raw)
		changed := false
		for i := 1; i < len(b); i++ {
			if b[i] == 'v' && (b[i-1] == 'j' || b[i-1] == 'q' || b[i-1] == 'x' || b[i-1] == 'y') {
				b[i] = 'u'
				changed = true
			}
		}
		if changed {
			add(string(b), 160)
		}
	}

	// 2. Flat / retroflex initials (z<->zh, c<->ch, s<->sh) across entire sentence
	for i := 0; i < n; i++ {
		c := raw[i]
		if c != 'z' && c != 'c' && c != 's' {
			continue
		}
		if i > 0 {
			p := raw[i-1]
			if !isPinyinVowel(p) && p != 'n' && p != 'g' {
				continue
			}
		}
		if i+1 < n && raw[i+1] == 'h' {
			add(raw[:i+1]+raw[i+2:], 160)
		} else if i+1 < n && isPinyinVowel(raw[i+1]) {
			add(raw[:i+1]+"h"+raw[i+1:], 160)
		}
	}

	// 3. Front / back nasals (an<->ang, en<->eng, in<->ing), merged ng+v (yingai->yinggai), in->ian
	for i := 0; i+1 < n; i++ {
		if raw[i+1] != 'n' || (raw[i] != 'a' && raw[i] != 'e' && raw[i] != 'i' && raw[i] != 'o') {
			continue
		}
		if i+2 < n && raw[i+2] == 'g' {
			if i+3 < n && (raw[i+3] == 'a' || raw[i+3] == 'e' || raw[i+3] == 'o' || raw[i+3] == 'u') {
				add(raw[:i+3]+"g"+raw[i+3:], 160)
			}
			if raw[i] != 'o' {
				add(raw[:i+2]+raw[i+3:], 160)
			}
		} else if i+2 == n || !isPinyinVowel(raw[i+2]) {
			if raw[i] != 'o' {
				add(raw[:i+2]+"g"+raw[i+2:], 160)
				if raw[i] == 'i' {
					add(raw[:i+1]+"an"+raw[i+2:], 192)
				}
			}
		}
	}
	return out
}

func generateWindowTypoVariants(raw string, lo, hi int, maxSyllables int) []sentenceVariant {
	n := len(raw)
	if n < 4 || n > 32 {
		return nil
	}
	lo = max(0, lo)
	hi = min(n, hi)
	if lo >= hi {
		return nil
	}
	var out []sentenceVariant
	seen := map[string]int{raw: 0}
	add := func(s string, penalty int, phonetic bool) {
		if len(s) == 0 || len(s) > 36 {
			return
		}
		if prev, ok := seen[s]; ok && prev <= penalty {
			return
		}
		syl, _, _ := pinyinSegmentMetrics(s)
		if syl <= 0 {
			return
		}
		if maxSyllables > 0 && syl > maxSyllables {
			return
		}
		seen[s] = penalty
		out = append(out, sentenceVariant{key: s, penalty: penalty, syllables: syl, phonetic: phonetic})
	}

	// 1. Double-tap deduplication (niihaoa->nihaoa, wommendou->womendou)
	for i := lo; i < hi && i+1 < n; i++ {
		if raw[i] == raw[i+1] {
			add(raw[:i]+raw[i+1:], 192, false)
		}
	}

	// 2. Adjacent transposition (jintaintianqi->jintiantianqi, womnedou->womendou, kyeima->keyima)
	for i := lo; i < hi && i+1 < n; i++ {
		if raw[i] != raw[i+1] {
			add(raw[:i]+raw[i+1:i+2]+raw[i:i+1]+raw[i+2:], 224, false)
		}
	}

	// 3. Fat-finger extra neighbor deletion (jintiaentianqi->jintiantianqi)
	for i := lo; i < hi; i++ {
		isDupOrNeighbor := (i > 0 && (raw[i] == raw[i-1] || isQWERTYNeighbor(raw[i], raw[i-1]))) ||
			(i+1 < n && (raw[i] == raw[i+1] || isQWERTYNeighbor(raw[i], raw[i+1])))
		if isDupOrNeighbor {
			add(raw[:i]+raw[i+1:], 240, false)
		}
	}

	// 4. Missing vowel / nasal / h insertion (only when input is unsegmentable, or at trailing end).
	if maxSyllables == 0 {
		insertChars := []byte{'a', 'e', 'i', 'o', 'u', 'n', 'g', 'h'}
		for i := lo; i <= hi; i++ {
			for _, ch := range insertChars {
				add(raw[:i]+string(ch)+raw[i:], 256, false)
			}
		}
	}

	// 5. QWERTY neighbor substitution (jintizntianqi->jintiantianqi, womemdou->womendou, wokenqu->womenqu)
	for i := lo; i < hi; i++ {
		c := raw[i]
		if c < 'a' || c > 'z' {
			continue
		}
		neighbors := qwertyNeighbors[c-'a']
		for j := range len(neighbors) {
			add(raw[:i]+neighbors[j:j+1]+raw[i+1:], 300, false)
		}
	}
	return out
}

func (d Decoder) viterbiChineseOnly(raw, prev string) *path {
	n := len(raw)
	if n == 0 || n > 40 {
		return nil
	}
	packs := make([]*Pack, 0, 2+MaxDomains)
	if d.Base != nil {
		packs = append(packs, d.Base)
	}
	if d.Personal != nil {
		packs = append(packs, d.Personal)
	}
	for _, p := range d.Domains[:min(len(d.Domains), MaxDomains)] {
		if p != nil {
			packs = append(packs, p)
		}
	}
	if len(packs) == 0 {
		return nil
	}
	graph := make([]map[string]*path, n+1)
	for i := range graph {
		graph[i] = map[string]*path{}
	}
	graph[0][prev] = &path{Candidate: Candidate{Last: prev, BaseID: d.Base.find(prev)}}
	for i := range n {
		states := beam(graph[i])
		if len(states) > 4 {
			states = states[:4]
		}
		if len(states) == 0 {
			continue
		}
		for j := i + 1; j <= n; j++ {
			key := raw[i:j]
			hasPrefix := false
			seen := map[string]bool{}
			var words []Candidate
			for _, p := range packs {
				lo, mid, hi := p.bounds(0, key)
				if lo < hi {
					hasPrefix = true
				}
				if lo < mid {
					for _, text := range p.top(0, lo, mid, 6) {
						if !containsHan(text) || seen[text] {
							continue
						}
						seen[text] = true
						words = append(words, d.candidate(text, j-i, 0, ""))
					}
				}
			}
			if !hasPrefix {
				break
			}
			for _, word := range words {
				for _, s := range states {
					next := path{Candidate: word, count: s.count + 1, keyStart: i, keyEnd: j, back: s}
					if next.count > 1 {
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
	bestPaths := beam(graph[n])
	if len(bestPaths) > 0 && bestPaths[0].count > 0 {
		return bestPaths[0]
	}
	return nil
}

type repairedSentence struct {
	candidate Candidate
	score     int
	count     int
	phonetic  bool
}

func (d Decoder) repairSentence(raw, prev string, bestPath *path, hasPrefixCompletions bool) []repairedSentence {
	n := len(raw)
	if n < 4 || n > 32 || strings.ContainsRune(raw, '\'') {
		return nil
	}
	// Do not rewrite active prefix completions while the user is mid-typing a word (e.g. "beij" -> "北京").
	if hasPrefixCompletions && bestPath != nil && !bestPath.hasMidShort {
		return nil
	}
	syl, fwd, bwd := pinyinSegmentMetrics(raw)
	broken := bestPath == nil || bestPath.hasMidShort || syl < 0

	var variants []sentenceVariant
	if broken {
		lo := max(0, min(fwd, bwd)-3)
		hi := min(n, max(fwd, bwd)+3)
		if bestPath != nil && bestPath.hasMidShort {
			// Also include first midShort segment span in case fwd/bwd differed.
			for cur := bestPath; cur != nil && cur.count > 0; cur = cur.back {
				if cur.midShort {
					lo = min(lo, max(0, cur.keyStart-3))
					hi = max(hi, min(n, cur.keyEnd+3))
				}
			}
		}
		variants = append(variants, generateSentencePhoneticVariants(raw)...)
		variants = append(variants, generateWindowTypoVariants(raw, lo, hi, 0)...)
		// If 1 edit didn't yield a valid segmentation (e.g., 2 typos in a long sentence),
		// greedily fix the first broken spot and repair the remaining spot once.
		if len(variants) == 0 && n >= 8 {
			bestSeed := ""
			bestSeedReach := fwd
			bestSeedPenalty := 0
			trySeed := func(cand string, pen int) {
				_, r, _ := pinyinSegmentMetrics(cand)
				if r > bestSeedReach {
					bestSeedReach = r
					bestSeed = cand
					bestSeedPenalty = pen
				}
			}
			for i := lo; i < hi && i+1 < n; i++ {
				if raw[i] == raw[i+1] {
					trySeed(raw[:i]+raw[i+1:], 192)
				} else {
					trySeed(raw[:i]+raw[i+1:i+2]+raw[i:i+1]+raw[i+2:], 224)
				}
			}
			for i := lo; i < hi; i++ {
				c := raw[i]
				if c >= 'a' && c <= 'z' {
					neighbors := qwertyNeighbors[c-'a']
					for j := range len(neighbors) {
						trySeed(raw[:i]+neighbors[j:j+1]+raw[i+1:], 300)
					}
				}
			}
			if bestSeed != "" {
				_, f2, b2 := pinyinSegmentMetrics(bestSeed)
				lo2 := max(0, min(f2, b2)-3)
				hi2 := min(len(bestSeed), max(f2, b2)+3)
				for _, v := range generateSentencePhoneticVariants(bestSeed) {
					v.penalty += bestSeedPenalty
					variants = append(variants, v)
				}
				for _, v := range generateWindowTypoVariants(bestSeed, lo2, hi2, 0) {
					v.penalty += bestSeedPenalty
					variants = append(variants, v)
				}
			}
		}
	} else if bestPath.count >= 2 {
		// Sentence segmented into valid syllables but may have a phonetic slip (zhegesihou)
		// or fragmented single-char segments (jintiaentianqi / wokenqu).
		variants = append(variants, generateSentencePhoneticVariants(raw)...)
		weakLo, weakHi := n, 0
		for cur := bestPath; cur != nil && cur.count > 0; cur = cur.back {
			if len([]rune(cur.Last)) == 1 {
				weakLo = min(weakLo, cur.keyStart)
				weakHi = max(weakHi, cur.keyEnd)
			}
		}
		if weakLo < weakHi && (weakHi-weakLo) <= 10 {
			variants = append(variants, generateWindowTypoVariants(raw, max(0, weakLo-2), min(n, weakHi+2), syl)...)
		}
	}

	if len(variants) == 0 {
		return nil
	}
	// Deduplicate by key keeping lowest penalty, then cap Viterbi evaluations to 8 for <4ms latency.
	// Favor fewer syllables alongside lower edit penalty so 1-char insertions that add a spurious
	// syllable (e.g. womemdouqu -> womemodouqu) never starve same-length neighbor fixes (womendouqu).
	bestByKey := map[string]sentenceVariant{}
	for _, v := range variants {
		if old, ok := bestByKey[v.key]; !ok || v.penalty < old.penalty {
			bestByKey[v.key] = v
		}
	}
	unique := make([]sentenceVariant, 0, len(bestByKey))
	for _, v := range bestByKey {
		unique = append(unique, v)
	}
	rankKey := func(v sentenceVariant) int {
		return v.penalty + v.syllables*96
	}
	slices.SortFunc(unique, func(a, b sentenceVariant) int {
		return cmp.Or(rankKey(a)-rankKey(b), a.penalty-b.penalty, strings.Compare(a.key, b.key))
	})
	if len(unique) > 8 {
		unique = unique[:8]
	}

	resultsByText := map[string]repairedSentence{}
	var bestBrokenCandidateKey string
	var bestBrokenCandidatePenalty int
	var bestBrokenCandidatePath *path
	for _, v := range unique {
		p := d.viterbiChineseOnly(v.key, prev)
		if p == nil || p.count == 0 {
			continue
		}
		text := p.output()
		if !containsHan(text) || len([]rune(text)) < 2 {
			continue
		}
		adjScore := p.Score - v.penalty
		if broken && (bestBrokenCandidatePath == nil || adjScore > bestBrokenCandidatePath.Score-bestBrokenCandidatePenalty) {
			bestBrokenCandidateKey = v.key
			bestBrokenCandidatePenalty = v.penalty
			bestBrokenCandidatePath = p
		}
		if bestPath != nil && !bestPath.hasMidShort && syl > 0 {
			// Strict quality gate when original parse was already clean:
			// only keep if it genuinely reduces word fragmentation and beats original score,
			// or is a pure phonetic fix with clear score margin.
			if p.count < bestPath.count {
				if adjScore <= bestPath.Score {
					continue
				}
			} else if v.phonetic {
				if adjScore <= bestPath.Score+128 {
					continue
				}
			} else {
				continue
			}
		}
		cand := Candidate{
			Text:       text,
			Last:       p.Last,
			Consumed:   n,
			Generation: d.Generation,
			BaseID:     p.BaseID,
			PersonalID: p.PersonalID,
			Score:      adjScore,
		}
		if old, ok := resultsByText[text]; !ok || adjScore > old.score {
			resultsByText[text] = repairedSentence{candidate: cand, score: adjScore, count: p.count, phonetic: v.phonetic}
		}
	}
	// If a broken sentence still has a phonetic slip after fixing its typo (e.g. jintaintianqizenhao),
	// try up to 2 phonetic refinements on the winning repaired key.
	if broken && bestBrokenCandidatePath != nil && bestBrokenCandidatePath.count >= 3 {
		phon := generateSentencePhoneticVariants(bestBrokenCandidateKey)
		if len(phon) > 2 {
			phon = phon[:2]
		}
		for _, pv := range phon {
			p := d.viterbiChineseOnly(pv.key, prev)
			if p == nil || p.count == 0 || p.count >= bestBrokenCandidatePath.count {
				continue
			}
			text := p.output()
			if !containsHan(text) {
				continue
			}
			adjScore := p.Score - (bestBrokenCandidatePenalty + pv.penalty)
			if adjScore <= bestBrokenCandidatePath.Score-bestBrokenCandidatePenalty {
				continue
			}
			cand := Candidate{
				Text:       text,
				Last:       p.Last,
				Consumed:   n,
				Generation: d.Generation,
				BaseID:     p.BaseID,
				PersonalID: p.PersonalID,
				Score:      adjScore,
			}
			if old, ok := resultsByText[text]; !ok || adjScore > old.score {
				resultsByText[text] = repairedSentence{candidate: cand, score: adjScore, count: p.count, phonetic: true}
			}
		}
	}
	if len(resultsByText) == 0 {
		return nil
	}
	out := make([]repairedSentence, 0, len(resultsByText))
	for _, r := range resultsByText {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b repairedSentence) int {
		return cmp.Or(b.score-a.score, a.count-b.count, strings.Compare(a.candidate.Text, b.candidate.Text))
	})
	if len(out) > 3 {
		out = out[:3]
	}
	return out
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
			words, ok := d.matches(raw[i:j], "", true, i == 0 && j == len(raw), 16)
			if !ok {
				break
			}
			if i == 0 && len(words) > 0 && j < len(raw) {
				longest = j
			}
			for _, word := range words {
				isOneLetterMidShort := word.class == 1 && j-i == 1 && j < len(raw)
				isMidShort := word.class == 1 && j < len(raw)
				for _, s := range states {
					next := path{
						Candidate:   word,
						count:       s.count + 1,
						keyStart:    i,
						keyEnd:      j,
						midShort:    isMidShort,
						hasMidShort: s.hasMidShort || isMidShort,
						back:        s,
					}
					if isOneLetterMidShort {
						// Strongly discourage splitting full-pinyin syllables into 1-letter
						// mid-sentence abbreviations (e.g. zhenhao -> z+he+n+hao).
						next.Score -= 576
					}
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
		all, _ = d.matches(raw, prev, false, true, limit)
	}
	hasPinned := false
	hasExactZhFull := false
	topExactZhFreq := 0
	for _, c := range all {
		if c.Pinned && c.class < 2 {
			hasPinned = true
			add(c)
		}
		if c.class == 0 && containsHan(c.Text) {
			hasExactZhFull = true
			if c.freq > topExactZhFreq {
				topExactZhFreq = c.freq
			}
		}
	}
	hasExactBrandedEn := false
	if d.English != nil && len(raw) >= 3 && Letters(raw) {
		lo, mid, _ := d.English.bounds(0, raw)
		for _, text := range d.English.top(0, lo, mid, 4) {
			if hasUpperASCII(text) {
				hasExactBrandedEn = true
				break
			}
		}
	}
	bestPaths := beam(graph[len(raw)])
	var bestPath *path
	if len(bestPaths) > 0 && bestPaths[0].count > 0 {
		bestPath = bestPaths[0]
	}

	var fuzzy []Candidate
	if !hasPinned && !hasExactBrandedEn && Letters(raw) && len(raw) >= 2 && len(raw) <= 20 {
		if !hasExactZhFull {
			fuzzy = d.fuzzyChinese(raw, prev, false, 1)
		} else if topExactZhFreq < 30000 {
			fuzzy = d.fuzzyChinese(raw, prev, true, max(2000, topExactZhFreq*2))
		}
	}

	var enComplete []Candidate
	if !hasExactZhFull && d.English != nil && len(raw) >= 4 && Letters(raw) {
		enComplete = d.CompleteEnglish(original, 3)
	}
	promoteFuzzy := !hasExactZhFull && len(fuzzy) > 0 && (bestPath == nil ||
		(bestPath.count >= 2 && fuzzy[0].Score > bestPath.Score) ||
		(bestPath.count == 1 && !containsHan(bestPath.output()) && !hasUpperASCII(bestPath.output()) && fuzzy[0].Score > bestPath.Score))

	var sentenceRepairs []repairedSentence
	if !hasPinned && !hasExactZhFull && !hasExactBrandedEn && !promoteFuzzy && Letters(raw) && len(raw) >= 4 && len(raw) <= 32 {
		if bestPath == nil || bestPath.hasMidShort || bestPath.count >= 2 {
			sentenceRepairs = d.repairSentence(raw, prev, bestPath, len(all) > 0)
		}
	}
	promoteSentenceRepair := len(sentenceRepairs) > 0 && (bestPath == nil || bestPath.hasMidShort || sentenceRepairs[0].score > bestPath.Score)

	if promoteFuzzy {
		for _, c := range fuzzy {
			add(c)
		}
	}
	if promoteSentenceRepair {
		for _, r := range sentenceRepairs {
			add(r.candidate)
		}
	}
	promoteEnComplete := !hasExactZhFull && !promoteFuzzy && !promoteSentenceRepair && len(enComplete) > 0 && hasUpperASCII(enComplete[0].Text) &&
		(bestPath == nil || (bestPath.count >= 2 && hasASCIILetter(bestPath.output())))
	if promoteEnComplete {
		for _, c := range enComplete {
			add(c)
		}
	}
	if bestPath != nil {
		c := bestPath.Candidate
		c.Text = bestPath.output()
		c.Consumed = len(raw)
		add(c)
	}
	if !promoteSentenceRepair && len(sentenceRepairs) > 0 {
		for _, r := range sentenceRepairs {
			add(r.candidate)
		}
	}
	if !promoteFuzzy && !hasExactZhFull {
		for _, c := range fuzzy {
			add(c)
		}
	}
	if !promoteEnComplete {
		for _, c := range enComplete {
			add(c)
		}
	}
	insertedFuzzy := promoteFuzzy || !hasExactZhFull
	for _, c := range all {
		if !insertedFuzzy && c.class > 0 {
			for _, f := range fuzzy {
				add(f)
			}
			insertedFuzzy = true
		}
		add(c)
	}
	if !insertedFuzzy {
		for _, f := range fuzzy {
			add(f)
		}
	}
	if longest > 0 && len(out) < limit {
		partial, _ := d.matches(raw[:longest], prev, false, false, limit)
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
