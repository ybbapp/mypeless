package main

import (
	"fmt"

	"github.com/ybbapp/mypeless/internal/imepack"
)

// activeWanxiangGram is optionally set by main.go during CLI builds so
// buildLMPack (called by modern.go) fuses Wanxiang .gram collocations without
// changing modern.go's call signature. Tests call buildLMPackWithWanxiang directly.
var activeWanxiangGram *wanxiangGram

func buildLMPack(lm *languageModel, words []imepack.Word) ([]byte, error) {
	data, _, err := buildLMPackWithWanxiang(lm, words, activeWanxiangGram, wanxiangMaxLMBytes)
	return data, err
}

func buildLMPackWithWanxiang(lm *languageModel, words []imepack.Word, gram *wanxiangGram, maxBytes int) ([]byte, wanxiangDistillStats, error) {
	if lm == nil {
		return nil, wanxiangDistillStats{}, fmt.Errorf("nil language model")
	}
	if maxBytes <= 0 || maxBytes > imepack.MaxLM {
		maxBytes = wanxiangMaxLMBytes
	}
	in, stats, err := distillWanxiangLM(lm, words, gram, maxBytes)
	if err != nil {
		return nil, stats, err
	}
	data, err := imepack.EncodeLM(in)
	if err != nil {
		return nil, stats, err
	}
	if len(data) > maxBytes {
		return nil, stats, fmt.Errorf("lm-zh.pack %d bytes exceeds size cap %d", len(data), maxBytes)
	}
	if gram != nil {
		fmt.Printf("wanxiang-gram distill: +unigrams=%d blendedBi=%d +bigrams=%d blendedTg=%d +trigrams=%d (overlaps bi=%d tg=%d) -> lm-zh=%d B (%.2f MiB)\n",
			stats.ExpandedUnigrams, stats.BlendedBigrams, stats.InjectedBigrams,
			stats.BlendedTrigrams, stats.InjectedTrigrams, stats.BiOverlaps, stats.TgOverlaps,
			len(data), float64(len(data))/(1<<20))
	}
	return data, stats, nil
}
