package main

import (
	"bytes"
	"encoding/binary"
	"math"
	"slices"
	"testing"

	"github.com/ybbapp/mypeless/internal/imepack"
)

// buildSyntheticGram builds a valid Rime::Grammar/1.0 Darts-clone binary image
// from key->score pairs for deterministic unit testing.
func buildSyntheticGram(t *testing.T, entries map[string]float64) []byte {
	t.Helper()

	type trieNode struct {
		children map[byte]*trieNode
		hasLeaf  bool
		leafVal  int32
	}
	root := &trieNode{children: map[byte]*trieNode{}}
	for k, sc := range entries {
		enc := EncodeGram(k)
		cur := root
		for _, b := range enc {
			if cur.children[b] == nil {
				cur.children[b] = &trieNode{children: map[byte]*trieNode{}}
			}
			cur = cur.children[b]
		}
		cur.hasLeaf = true
		cur.leafVal = int32(math.Round(sc * wanxiangGramValueScale))
	}

	units := make([]uint32, 256)
	used := make([]bool, 256)
	usedBase := make(map[uint32]bool)
	used[0] = true

	ensureCap := func(idx uint32) {
		if int(idx) >= len(units) {
			newLen := max(int(idx)+256, len(units)*2)
			newLen = (newLen + 255) &^ 255
			nu := make([]uint32, newLen)
			copy(nu, units)
			units = nu
			nused := make([]bool, newLen)
			copy(nused, used)
			used = nused
		}
	}

	// Place children of node at nodeIdx into the Darts-clone double array.
	var place func(node *trieNode, nodeIdx uint32, label byte)
	place = func(node *trieNode, nodeIdx uint32, label byte) {
		var keys []byte
		for b := range node.children {
			keys = append(keys, b)
		}
		slices.Sort(keys)

		// Find an offset >= 1 such that base = nodeIdx ^ offset is unique among
		// all parents (standard Darts-clone invariant, preventing XOR cancellation
		// collisions baseA^b == baseB^b) and has free slots for leaf and children.
		var offset uint32
		for cand := uint32(1); ; cand++ {
			base := nodeIdx ^ cand
			if usedBase[base] {
				continue
			}
			ensureCap(base | 0xFF)
			ok := true
			if node.hasLeaf && used[base] {
				ok = false
			}
			if ok {
				for _, b := range keys {
					if used[base^uint32(b)] {
						ok = false
						break
					}
				}
			}
			if ok {
				offset = cand
				usedBase[base] = true
				break
			}
		}

		// Encode unit: label in bits 0..7, hasLeaf in bit 8, bit 9 = 0 (offset < 1<<22), offset in bits 10..31.
		u := uint32(label) | (offset << 10)
		if node.hasLeaf {
			u |= 1 << 8
		}
		units[nodeIdx] = u

		base := nodeIdx ^ offset
		if node.hasLeaf {
			used[base] = true
			units[base] = (1 << 31) | uint32(node.leafVal&0x7FFFFFFF)
		}
		for _, b := range keys {
			used[base^uint32(b)] = true
		}
		for _, b := range keys {
			childIdx := base ^ uint32(b)
			place(node.children[b], childIdx, b)
		}
	}

	place(root, 0, 0)

	// Assemble 44-byte Rime::Grammar/1.0 header + little-endian uint32 units.
	out := make([]byte, wanxiangGramHeaderBytes+len(units)*4)
	copy(out[:32], wanxiangGramFormatPrefix)
	binary.LittleEndian.PutUint32(out[32:36], 0) // db_checksum
	binary.LittleEndian.PutUint32(out[36:40], uint32(len(units)))
	binary.LittleEndian.PutUint32(out[40:44], 4) // relative offset from byte 40 -> byte 44
	for i, u := range units {
		binary.LittleEndian.PutUint32(out[44+i*4:48+i*4], u)
	}
	return out
}

func TestGramEncodingRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		text string
		want []byte // optional exact byte verification
	}{
		{name: "ascii", text: "abc$123", want: []byte("abc$123")},
		{name: "nul", text: "\x00", want: []byte{0xE0}},
		{name: "cjk_low00_yi", text: "一", want: []byte{0xE1, 0x8E}}, // U+4E00 -> 0xE1, 0x4E+0x40=0x8E
		{name: "cjk_ding", text: "丁", want: []byte{0x8E, 0x01}},     // U+4E01 -> 0x8E, 0x01
		{name: "cjk_phrase", text: "今天天气真好"},
		{name: "cjk_bounds", text: string([]rune{0x4000, 0x4001, 0x9F00, 0x9FFF})},
		{name: "latin1_0x80", text: string([]rune{0x0080, 0x0081, 0x00FF})},
		{name: "non_cjk_bmp", text: string([]rune{0x0100, 0x3FFF, 0xA000, 0xFF0C})},
		{name: "smp_extb_max", text: string([]rune{0x10000, 0x1F600, 0x20000, 0x10FFFF})},
		{name: "mixed", text: "AI大模型，一丁点😀$"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			enc := EncodeGram(tc.text)
			if tc.want != nil && !bytes.Equal(enc, tc.want) {
				t.Fatalf("EncodeGram(%q) = %x, want %x", tc.text, enc, tc.want)
			}
			// gram_encoding must never emit raw NUL bytes.
			if bytes.IndexByte(enc, 0) >= 0 {
				t.Fatalf("EncodeGram(%q) emitted raw NUL byte: %x", tc.text, enc)
			}
			dec, err := DecodeGram(enc)
			if err != nil {
				t.Fatalf("DecodeGram(%x) error: %v", enc, err)
			}
			if dec != tc.text {
				t.Fatalf("round-trip mismatch: got %q (%x), want %q (%x)", dec, []byte(dec), tc.text, []byte(tc.text))
			}
		})
	}

	// Invalid DecodeGram inputs must fail cleanly.
	badInputs := [][]byte{
		{0x00},             // raw NUL
		{0x8E},             // truncated 2-byte CJK
		{0x8E, 0x00},       // NUL low byte in 2-byte CJK
		{0xE1},             // truncated 0xE1
		{0xE1, 0x7F},       // invalid 0xE1 payload
		{0xE2, 0x80},       // truncated 2-byte varint
		{0xE2, 0x01, 0x80}, // missing MSB in varint payload
		{0xF0},             // invalid lead byte
	}
	for i, bad := range badInputs {
		if _, err := DecodeGram(bad); err == nil {
			t.Fatalf("badInput[%d] (%x): expected error, got nil", i, bad)
		}
	}
}

func TestWanxiangGramReaderLookupAndForEach(t *testing.T) {
	entries := map[string]float64{
		"今天":     11.3617,
		"天气":     11.3017,
		"今天天气":   18.3962,
		"大模型":    13.7479,
		"一丁点":    13.5000, // exercises 0xE1 escape for 一 (U+4E00)
		"微服务架构":  22.3327,
		"正式环境":   17.5277,
		"今天天气真好": 24.1234,
	}
	raw := buildSyntheticGram(t, entries)

	g, err := openWanxiangGram(raw)
	if err != nil {
		t.Fatalf("openWanxiangGram failed: %v", err)
	}
	for k, want := range entries {
		got, ok := g.Lookup(k)
		if !ok {
			t.Fatalf("Lookup(%q) missed", k)
		}
		if math.Abs(got-want) > 1e-4 {
			t.Fatalf("Lookup(%q) = %.4f, want %.4f", k, got, want)
		}
	}
	for _, miss := range []string{"", "明天", "今天天", "大模", "不存在的词"} {
		if sc, ok := g.Lookup(miss); ok {
			t.Fatalf("Lookup(%q) unexpectedly hit with %.4f", miss, sc)
		}
	}

	// Verify ForEach returns exact set of entries.
	seen := map[string]float64{}
	if err := g.ForEach(func(text string, score float64) bool {
		seen[text] = score
		return true
	}); err != nil {
		t.Fatalf("ForEach failed: %v", err)
	}
	if len(seen) != len(entries) {
		t.Fatalf("ForEach visited %d entries, want %d: %v", len(seen), len(entries), seen)
	}
	for k, want := range entries {
		if math.Abs(seen[k]-want) > 1e-4 {
			t.Fatalf("ForEach[%q] = %.4f, want %.4f", k, seen[k], want)
		}
	}

	// Verify ForEachPrefix only visits entries starting with "今天".
	var pref []string
	if err := g.ForEachPrefix("今天", func(text string, score float64) bool {
		pref = append(pref, text)
		return true
	}); err != nil {
		t.Fatalf("ForEachPrefix failed: %v", err)
	}
	slices.Sort(pref)
	wantPref := []string{"今天", "今天天气", "今天天气真好"}
	if !slices.Equal(pref, wantPref) {
		t.Fatalf("ForEachPrefix(今天) = %v, want %v", pref, wantPref)
	}

	// Header validation error cases.
	if _, err := openWanxiangGram(raw[:20]); err == nil {
		t.Fatal("expected error for short buffer")
	}
	badMagic := bytes.Clone(raw)
	copy(badMagic[:4], "BAD!")
	if _, err := openWanxiangGram(badMagic); err == nil {
		t.Fatal("expected error for bad magic")
	}
	if _, err := openWanxiangGram(raw[:len(raw)-4]); err == nil {
		t.Fatal("expected error for size mismatch")
	}
}

func TestWanxiangFusionCalibrationAndPruning(t *testing.T) {
	// Synthetic libime-lm covering classic words, missing modern words ("大模型", "微服务")
	// and missing modern collocations ("正式+环境", "微服务+架构", "刚才+在+开会").
	lm := &languageModel{
		tokens: []string{
			"今天", "天气", "真好", "正式", "环境", "架构", "设计", "刚才", "在", "开会", "我们", "喜欢",
		},
		index: map[string]uint32{
			"今天": 0, "天气": 1, "真好": 2, "正式": 3, "环境": 4, "架构": 5,
			"设计": 6, "刚才": 7, "在": 8, "开会": 9, "我们": 10, "喜欢": 11,
		},
		unigrams:   []float32{-2.2, -2.8, -3.5, -3.1, -3.0, -3.4, -3.2, -3.3, -1.8, -3.6, -2.0, -2.7},
		unigramBOs: []float32{-0.4, -0.3, -0.1, -0.2, -0.2, -0.2, -0.2, -0.3, -0.5, -0.1, -0.4, -0.2},
		bigrams: []lmBigram{
			{from: 0, to: 1, prob: -1.1, bo: -0.4}, // 今天 -> 天气 (strong classic)
			{from: 1, to: 2, prob: -1.5, bo: 0},    // 天气 -> 真好
			{from: 5, to: 6, prob: -1.9, bo: 0},    // 架构 -> 设计
			{from: 7, to: 8, prob: -1.8, bo: -0.2}, // 刚才 -> 在
			{from: 8, to: 9, prob: -4.4, bo: 0},    // 在 -> 开会 (weak in old libime, strong in Wanxiang!)
			{from: 10, to: 11, prob: -1.6, bo: 0},  // 我们 -> 喜欢
		},
		trigrams: []lmTrigram{
			{w1: 0, w2: 1, w3: 2, prob: -0.4}, // 今天 天气 真好
		},
		unkProb:    -6.2,
		hasUnkProb: true,
	}

	words := []imepack.Word{
		{Text: "今天", Freq: 260000},
		{Text: "天气", Freq: 120000},
		{Text: "真好", Freq: 40000},
		{Text: "正式", Freq: 80000},
		{Text: "环境", Freq: 90000},
		{Text: "架构", Freq: 60000},
		{Text: "设计", Freq: 95000},
		{Text: "刚才", Freq: 70000},
		{Text: "在", Freq: 1500000},
		{Text: "开会", Freq: 55000},
		{Text: "我们", Freq: 1500000},
		{Text: "喜欢", Freq: 260000},
		// Modern base-zh words absent from libime-lm:
		{Text: "大模型", Freq: 90000},
		{Text: "微服务", Freq: 70000},
		{Text: "的", Freq: 5000000},
	}

	gramRaw := buildSyntheticGram(t, map[string]float64{
		// Overlapping bigrams & trigram for empirical calibration:
		"今天天气":   18.4,
		"天气真好":   17.8,
		"架构设计":   18.2,
		"刚才在":    15.8,
		"在开会":    16.9, // much stronger than old libime -4.4 -> should gently blend upward!
		"我们喜欢":   18.0,
		"今天天气真好": 24.0,
		// Modern words absent from libime-lm:
		"大模型": 13.8,
		"微服务": 16.0,
		// Missing modern collocations to inject:
		"正式环境":  18.1, // bigram 正式 -> 环境
		"微服务架构": 22.3, // bigram 微服务 -> 架构 (uses expanded vocab!)
		"刚才在开会": 22.2, // trigram 刚才 -> 在 -> 开会
	})
	gram, err := openWanxiangGram(gramRaw)
	if err != nil {
		t.Fatalf("openWanxiangGram failed: %v", err)
	}

	// Build baseline (libime-only) and fused (libime + wanxiang) twice for determinism.
	baseLMBytes, _, err := buildLMPackWithWanxiang(lm, words, nil, wanxiangMaxLMBytes)
	if err != nil {
		t.Fatalf("baseline buildLMPackWithWanxiang failed: %v", err)
	}
	fused1, stats, err := buildLMPackWithWanxiang(lm, words, gram, wanxiangMaxLMBytes)
	if err != nil {
		t.Fatalf("fused buildLMPackWithWanxiang failed: %v", err)
	}
	fused2, _, err := buildLMPackWithWanxiang(lm, words, gram, wanxiangMaxLMBytes)
	if err != nil {
		t.Fatalf("second fused build failed: %v", err)
	}
	if !bytes.Equal(fused1, fused2) {
		t.Fatal("fused lm-zh.pack build is not byte-deterministic")
	}

	baseLM, err := imepack.OpenLM(baseLMBytes, true)
	if err != nil {
		t.Fatal(err)
	}
	fusedLM, err := imepack.OpenLM(fused1, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := fusedLM.Validate(); err != nil {
		t.Fatalf("fused LM Validate failed: %v", err)
	}

	// 1. Vocabulary expansion admitted 大模型 and 微服务.
	if stats.ExpandedUnigrams != 2 {
		t.Fatalf("expected 2 expanded unigrams (大模型, 微服务), got %d", stats.ExpandedUnigrams)
	}
	wLLM, okLLM := fusedLM.WordID("大模型")
	wMicro, okMicro := fusedLM.WordID("微服务")
	if !okLLM || !okMicro {
		t.Fatalf("missing expanded unigrams: 大模型=%v 微服务=%v", okLLM, okMicro)
	}
	if fusedLM.UnigramProbQ(wLLM) >= 0 || fusedLM.UnigramProbQ(wMicro) >= 0 {
		t.Fatalf("expanded unigram prob must be negative log10: %d, %d",
			fusedLM.UnigramProbQ(wLLM), fusedLM.UnigramProbQ(wMicro))
	}

	// 2. Missing modern bigrams (正式->环境, 微服务->架构) were injected!
	wFormal, _ := fusedLM.WordID("正式")
	wEnv, _ := fusedLM.WordID("环境")
	wArch, _ := fusedLM.WordID("架构")
	if fusedLM.BigramIndex(wFormal, wEnv) < 0 {
		t.Fatal("expected injected bigram 正式 -> 环境")
	}
	if fusedLM.BigramIndex(wMicro, wArch) < 0 {
		t.Fatal("expected injected bigram 微服务 -> 架构")
	}
	// Expanded word 微服务 acquired a child bigram, so its BO should be -0.3 (-900).
	if gotBO := fusedLM.UnigramBOQ(wMicro); gotBO != imepack.QuantizeLMProb(wanxiangExpandedBO) {
		t.Fatalf("expected expanded 微服务 BOQ=%d, got %d", imepack.QuantizeLMProb(wanxiangExpandedBO), gotBO)
	}

	// 3. Missing modern trigram (刚才, 在, 开会) was injected!
	wJust, _ := fusedLM.WordID("刚才")
	wAt, _ := fusedLM.WordID("在")
	wMeet, _ := fusedLM.WordID("开会")
	if stats.InjectedTrigrams < 1 {
		t.Fatalf("expected >= 1 injected trigram, got %+v", stats)
	}
	if fusedLM.Score3Q(wJust, wAt, wMeet) <= fusedLM.Score2Q(wAt, wMeet) {
		t.Fatalf("expected injected trigram (刚才, 在, 开会) to beat bigram: s3=%d s2=%d",
			fusedLM.Score3Q(wJust, wAt, wMeet), fusedLM.Score2Q(wAt, wMeet))
	}

	// 4. Classic libime bigrams never regress downward, and weak 在->开会 blends gently upward!
	bToday, _ := baseLM.WordID("今天")
	bWeather, _ := baseLM.WordID("天气")
	fToday, _ := fusedLM.WordID("今天")
	fWeather, _ := fusedLM.WordID("天气")
	if fusedLM.Score2Q(fToday, fWeather) < baseLM.Score2Q(bToday, bWeather) {
		t.Fatalf("classic bigram 今天->天气 regressed: %d < %d",
			fusedLM.Score2Q(fToday, fWeather), baseLM.Score2Q(bToday, bWeather))
	}
	bAt, _ := baseLM.WordID("在")
	bMeet, _ := baseLM.WordID("开会")
	oldScore := baseLM.Score2Q(bAt, bMeet)
	newScore := fusedLM.Score2Q(wAt, wMeet)
	if newScore <= oldScore {
		t.Fatalf("expected weak bigram 在->开会 to blend upward: old=%d new=%d", oldScore, newScore)
	}
	// Upward blend must stay bounded by +0.6 log10 (+1800 Q units).
	if newScore-oldScore > 1801 {
		t.Fatalf("upward blend exceeded +0.6 log10 cap: old=%d new=%d diff=%d", oldScore, newScore, newScore-oldScore)
	}

	// 5. Verify strict size-cap pruning honors a tight byte cap while keeping baseline intact.
	tightCap := len(baseLMBytes) + 128
	prunedBytes, prunedStats, err := buildLMPackWithWanxiang(lm, words, gram, tightCap)
	if err != nil {
		t.Fatalf("tight-cap build failed: %v", err)
	}
	if len(prunedBytes) > tightCap {
		t.Fatalf("pruned LM %d bytes exceeded tightCap %d", len(prunedBytes), tightCap)
	}
	prunedLM, err := imepack.OpenLM(prunedBytes, true)
	if err != nil || prunedLM.Validate() != nil {
		t.Fatalf("pruned LM failed open/validate: %v", err)
	}
	if prunedLM.BigramCount() < baseLM.BigramCount() || prunedLM.TrigramCount() < baseLM.TrigramCount() {
		t.Fatalf("pruning dropped baseline libime entries: base(B=%d,T=%d) pruned(B=%d,T=%d) stats=%+v",
			baseLM.BigramCount(), baseLM.TrigramCount(), prunedLM.BigramCount(), prunedLM.TrigramCount(), prunedStats)
	}
}
