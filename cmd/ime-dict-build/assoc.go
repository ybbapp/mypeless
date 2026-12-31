package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/klauspost/compress/zstd"
	"github.com/ybbapp/mypeless/internal/imepack"
)

// Boost reviewed collocations only when the model contains the actual pair.
var reviewed = map[string][]string{"今天": {"天气", "晚上", "下午"}, "微信": {"群", "支付", "好友"}, "手机": {"号", "屏幕", "电量"}}

type lmBigram struct {
	from, to uint32
	prob     float32
	bo       float32
}

type lmTrigram struct {
	w1, w2, w3 uint32
	prob       float32
}

type languageModel struct {
	tokens     []string
	index      map[string]uint32
	unigrams   []float32
	unigramBOs []float32
	bigrams    []lmBigram
	trigrams   []lmTrigram
	unkProb    float32
	hasUnkProb bool
}

func (lm *languageModel) unigramProb(text string) (float32, bool) {
	if lm == nil {
		return 0, false
	}
	id, ok := lm.index[text]
	if !ok {
		return 0, false
	}
	return lm.unigrams[id], true
}

func loadLanguageModel(data []byte) (*languageModel, error) {
	z, err := zstd.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer z.Close()
	tr := tar.NewReader(z)
	h, err := tr.Next()
	if err != nil {
		return nil, err
	}
	if h.Name != "lm_sc.arpa" {
		return nil, fmt.Errorf("unexpected model %s", h.Name)
	}
	lm := &languageModel{
		tokens:     make([]string, 0, 280000),
		index:      make(map[string]uint32, 280000),
		unigrams:   make([]float32, 0, 280000),
		unigramBOs: make([]float32, 0, 280000),
		bigrams:    make([]lmBigram, 0, 4800000),
		trigrams:   make([]lmTrigram, 0, 2200000),
	}
	scan := bufio.NewScanner(tr)
	scan.Buffer(make([]byte, 256<<10), 1<<20)
	section := 0
	for scan.Scan() {
		line := scan.Text()
		switch line {
		case "\\1-grams:":
			section = 1
			continue
		case "\\2-grams:":
			section = 2
			continue
		case "\\3-grams:":
			section = 3
			continue
		case "\\end\\":
			goto done
		}
		if section == 0 {
			continue
		}
		f := strings.Fields(line)
		if len(f) <= section {
			continue
		}
		prob, err := strconv.ParseFloat(f[0], 64)
		if err != nil {
			return nil, err
		}
		switch section {
		case 1:
			text := f[1]
			if text == "<unk>" {
				lm.unkProb = float32(prob)
				lm.hasUnkProb = true
				continue
			}
			if !han(text) {
				continue
			}
			var bo float64
			if len(f) >= 3 {
				bo, err = strconv.ParseFloat(f[2], 64)
				if err != nil {
					return nil, err
				}
			}
			if _, exists := lm.index[text]; !exists {
				lm.index[text] = uint32(len(lm.tokens))
				lm.tokens = append(lm.tokens, text)
				lm.unigrams = append(lm.unigrams, float32(prob))
				lm.unigramBOs = append(lm.unigramBOs, float32(bo))
			}
		case 2:
			from, okFrom := lm.index[f[1]]
			to, okTo := lm.index[f[2]]
			if !okFrom || !okTo {
				continue
			}
			var bo float64
			if len(f) >= 4 {
				bo, err = strconv.ParseFloat(f[3], 64)
				if err != nil {
					return nil, err
				}
			}
			lm.bigrams = append(lm.bigrams, lmBigram{from: from, to: to, prob: float32(prob), bo: float32(bo)})
		case 3:
			w1, ok1 := lm.index[f[1]]
			w2, ok2 := lm.index[f[2]]
			w3, ok3 := lm.index[f[3]]
			if !ok1 || !ok2 || !ok3 {
				continue
			}
			lm.trigrams = append(lm.trigrams, lmTrigram{w1: w1, w2: w2, w3: w3, prob: float32(prob)})
		}
	}
done:
	if err = scan.Err(); err != nil {
		return nil, err
	}
	if section != 3 {
		return nil, fmt.Errorf("incomplete ARPA")
	}
	return lm, nil
}

func associations(data []byte, words []imepack.Word) ([]byte, error) {
	lm, err := loadLanguageModel(data)
	if err != nil {
		return nil, err
	}
	return associationsFromLM(lm, words)
}

func associationsFromLM(lm *languageModel, words []imepack.Word) ([]byte, error) {
	return associationsFromLMBudget(lm, words, 360000, 300000, imepack.MaxAssoc)
}

func associationsFromLMBudget(lm *languageModel, words []imepack.Word, maxEdges, minEdges, maxBytes int) ([]byte, error) {
	vocab := make(map[string]int, len(words))
	for i, w := range words {
		if han(w.Text) {
			vocab[w.Text] = i
		}
	}
	lmToWord := make([]int, len(lm.tokens))
	for i, tok := range lm.tokens {
		if wid, ok := vocab[tok]; ok {
			lmToWord[i] = wid
		} else {
			lmToWord[i] = -1
		}
	}
	type pair struct {
		from, to int
		score    float64
	}
	var pairs []pair
	for _, b := range lm.bigrams {
		from := lmToWord[b.from]
		to := lmToWord[b.to]
		if from < 0 || to < 0 {
			continue
		}
		srcText := lm.tokens[b.from]
		dstText := lm.tokens[b.to]
		prob := float64(b.prob)
		switch dstText {
		case "了", "着", "过", "吗", "啊", "呢", "吧", "也", "都", "和", "在", "有", "我", "他", "你", "这", "那":
			continue
		case "的", "是", "就":
			prob -= 3
		}
		// Rank by conditional probability, bounded specificity and source popularity.
		score := prob + min(1.2, -0.25*float64(lm.unigrams[b.to])) + 0.45*float64(lm.unigrams[b.from])
		if rank := slices.Index(reviewed[srcText], dstText); rank >= 0 {
			score = 10 - float64(rank)
		}
		pairs = append(pairs, pair{from, to, score})
	}
	slices.SortFunc(pairs, func(a, b pair) int { return cmp.Or(cmp.Compare(b.score, a.score), a.from-b.from, a.to-b.to) })
	out := map[string][]imepack.Edge{}
	poolSet := map[string]bool{}
	size := 64
	count := 0
	for _, p := range pairs {
		src := words[p.from].Text
		dst := words[p.to].Text
		if len(out[src]) >= 16 {
			continue
		}
		extra := 8
		if len(out[src]) == 0 {
			extra += 12
			if !poolSet[src] {
				extra += len(src)
			}
		}
		if !poolSet[dst] && dst != src {
			extra += len(dst)
		}
		if maxBytes > 0 && size+extra > maxBytes {
			continue
		}
		size += extra
		poolSet[src] = true
		poolSet[dst] = true
		weight := max(1, 20000+int(p.score*1000))
		out[src] = append(out[src], imepack.Edge{Target: dst, Weight: weight})
		count++
		if count == maxEdges {
			break
		}
	}
	if count < minEdges {
		return nil, fmt.Errorf("only %d associations (want >= %d)", count, minEdges)
	}
	b, err := imepack.EncodeAssoc(out)
	if err != nil {
		return nil, err
	}
	if maxBytes > 0 && len(b) > maxBytes {
		return nil, fmt.Errorf("assoc-zh.pack %d exceeds budget %d", len(b), maxBytes)
	}
	return b, nil
}
