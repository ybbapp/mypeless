package main

import (
	"cmp"
	"fmt"
	"slices"
	"sort"

	"github.com/ybbapp/mypeless/internal/imepack"
)

func buildLMPack(lm *languageModel, words []imepack.Word) ([]byte, error) {
	if lm == nil {
		return nil, fmt.Errorf("nil language model")
	}
	vocab := make(map[string]struct{}, len(words))
	for _, w := range words {
		if han(w.Text) {
			vocab[w.Text] = struct{}{}
		}
	}

	lmToUni := make([]int32, len(lm.tokens))
	unigrams := make([]imepack.LMUnigram, 0, min(len(lm.tokens), len(vocab)))
	for i, tok := range lm.tokens {
		if _, ok := vocab[tok]; !ok {
			lmToUni[i] = -1
			continue
		}
		var bo float64
		if i < len(lm.unigramBOs) {
			bo = float64(lm.unigramBOs[i])
		}
		lmToUni[i] = int32(len(unigrams))
		unigrams = append(unigrams, imepack.LMUnigram{
			Text: tok,
			Prob: float64(lm.unigrams[i]),
			BO:   bo,
		})
	}
	if len(unigrams) == 0 {
		return nil, fmt.Errorf("no unigrams intersect base-zh vocabulary")
	}

	bigrams := make([]imepack.LMBigram, 0, len(lm.bigrams))
	for _, b := range lm.bigrams {
		w1 := lmToUni[b.from]
		w2 := lmToUni[b.to]
		if w1 < 0 || w2 < 0 {
			continue
		}
		bigrams = append(bigrams, imepack.LMBigram{
			W1:   uint32(w1),
			W2:   uint32(w2),
			Prob: float64(b.prob),
			BO:   float64(b.bo),
		})
	}
	slices.SortFunc(bigrams, func(a, b imepack.LMBigram) int {
		return cmp.Or(cmp.Compare(a.W1, b.W1), cmp.Compare(a.W2, b.W2), cmp.Compare(b.Prob, a.Prob), cmp.Compare(b.BO, a.BO))
	})
	if len(bigrams) > 1 {
		dst := 1
		for i := 1; i < len(bigrams); i++ {
			if bigrams[i].W1 == bigrams[dst-1].W1 && bigrams[i].W2 == bigrams[dst-1].W2 {
				continue
			}
			bigrams[dst] = bigrams[i]
			dst++
		}
		bigrams = bigrams[:dst]
	}

	bgStarts := make([]uint32, len(unigrams)+1)
	cursor := 0
	for w1 := range unigrams {
		bgStarts[w1] = uint32(cursor)
		for cursor < len(bigrams) && int(bigrams[cursor].W1) == w1 {
			cursor++
		}
	}
	bgStarts[len(unigrams)] = uint32(len(bigrams))

	hasBigram := func(w1, w2 uint32) bool {
		lo := bgStarts[w1]
		hi := bgStarts[w1+1]
		_, ok := sort.Find(int(hi-lo), func(i int) int {
			return cmp.Compare(w2, bigrams[lo+uint32(i)].W2)
		})
		return ok
	}

	trigrams := make([]imepack.LMTrigram, 0, len(lm.trigrams))
	for _, t := range lm.trigrams {
		w1 := lmToUni[t.w1]
		w2 := lmToUni[t.w2]
		w3 := lmToUni[t.w3]
		if w1 < 0 || w2 < 0 || w3 < 0 {
			continue
		}
		if !hasBigram(uint32(w1), uint32(w2)) {
			continue
		}
		trigrams = append(trigrams, imepack.LMTrigram{
			W1:   uint32(w1),
			W2:   uint32(w2),
			W3:   uint32(w3),
			Prob: float64(t.prob),
		})
	}
	slices.SortFunc(trigrams, func(a, b imepack.LMTrigram) int {
		return cmp.Or(cmp.Compare(a.W1, b.W1), cmp.Compare(a.W2, b.W2), cmp.Compare(a.W3, b.W3), cmp.Compare(b.Prob, a.Prob))
	})
	if len(trigrams) > 1 {
		dst := 1
		for i := 1; i < len(trigrams); i++ {
			if trigrams[i].W1 == trigrams[dst-1].W1 && trigrams[i].W2 == trigrams[dst-1].W2 && trigrams[i].W3 == trigrams[dst-1].W3 {
				continue
			}
			trigrams[dst] = trigrams[i]
			dst++
		}
		trigrams = trigrams[:dst]
	}

	var unkProb float64
	if lm.hasUnkProb {
		unkProb = float64(lm.unkProb)
	}
	return imepack.EncodeLM(imepack.LMInput{
		ProbScale: imepack.MLM1ProbScale,
		UnkProb:   unkProb,
		Unigrams:  unigrams,
		Bigrams:   bigrams,
		Trigrams:  trigrams,
	})
}
