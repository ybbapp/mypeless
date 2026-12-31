package imepack

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
)

func TestMLM1GoldenRoundTripAndFormulas(t *testing.T) {
	// Intentionally supply unigrams, bigrams, and trigrams out of canonical order
	// to verify EncodeLM sorts and remaps deterministically.
	in := LMInput{
		UnkProb: -6.272,
		Unigrams: []LMUnigram{
			{Text: "真好", Prob: -3.2, BO: -0.1}, // orig 0
			{Text: "今天", Prob: -2.0, BO: -0.4}, // orig 1
			{Text: "天气", Prob: -2.5, BO: -0.3}, // orig 2
			{Text: "真号", Prob: -4.0, BO: 0.0},  // orig 3
			{Text: "下雨", Prob: -3.5, BO: -0.2}, // orig 4
		},
		Bigrams: []LMBigram{
			{W1: 1, W2: 2, Prob: -1.0, BO: -0.5},  // 今天 -> 天气 (has trigram + bo)
			{W1: 2, W2: 0, Prob: -1.5, BO: 0.0},   // 天气 -> 真好 (no bo, no trigram -> not in tpBgIdx)
			{W1: 2, W2: 3, Prob: -3.8, BO: -0.1},  // 天气 -> 真号 (bo != 0, 0 trigrams -> in tpBgIdx)
			{W1: 1, W2: 4, Prob: -2.5, BO: -0.25}, // 今天 -> 下雨 (bo != 0, 0 trigrams -> in tpBgIdx)
		},
		Trigrams: []LMTrigram{
			{W1: 1, W2: 2, W3: 0, Prob: -0.3}, // 今天 天气 真好
		},
	}

	raw, err := EncodeLM(in)
	if err != nil {
		t.Fatalf("EncodeLM failed: %v", err)
	}
	// Determinism check against different input ordering.
	inReversed := LMInput{
		UnkProb:  in.UnkProb,
		Unigrams: []LMUnigram{in.Unigrams[4], in.Unigrams[3], in.Unigrams[2], in.Unigrams[1], in.Unigrams[0]},
		Bigrams: []LMBigram{
			{W1: 3, W2: 0, Prob: -2.5, BO: -0.25},
			{W1: 2, W2: 1, Prob: -3.8, BO: -0.1},
			{W1: 2, W2: 4, Prob: -1.5, BO: 0.0},
			{W1: 3, W2: 2, Prob: -1.0, BO: -0.5},
		},
		Trigrams: []LMTrigram{
			{W1: 3, W2: 2, W3: 4, Prob: -0.3},
		},
	}
	raw2, err := EncodeLM(inReversed)
	if err != nil {
		t.Fatalf("EncodeLM reversed failed: %v", err)
	}
	if !bytes.Equal(raw, raw2) {
		t.Fatal("EncodeLM is not deterministic across input permutations")
	}

	// Verify exact 96-byte header layout and 4-byte file alignment.
	if len(raw)%4 != 0 {
		t.Fatalf("file size %d is not 4-byte aligned", len(raw))
	}
	if string(raw[0:4]) != MLM1Magic {
		t.Fatalf("magic = %q, want %q", raw[0:4], MLM1Magic)
	}
	if binary.LittleEndian.Uint16(raw[4:6]) != 1 || binary.LittleEndian.Uint16(raw[6:8]) != 0 {
		t.Fatalf("unexpected version/flags: %d/%d", binary.LittleEndian.Uint16(raw[4:6]), binary.LittleEndian.Uint16(raw[6:8]))
	}
	if int(binary.LittleEndian.Uint32(raw[8:12])) != len(raw) {
		t.Fatalf("header fileBytes = %d, want %d", binary.LittleEndian.Uint32(raw[8:12]), len(raw))
	}
	if binary.LittleEndian.Uint32(raw[12:16]) != 5 ||
		binary.LittleEndian.Uint32(raw[16:20]) != 4 ||
		binary.LittleEndian.Uint32(raw[20:24]) != 3 ||
		binary.LittleEndian.Uint32(raw[24:28]) != 1 {
		t.Fatalf("unexpected counts V=%d B=%d P=%d T=%d",
			binary.LittleEndian.Uint32(raw[12:16]),
			binary.LittleEndian.Uint32(raw[16:20]),
			binary.LittleEndian.Uint32(raw[20:24]),
			binary.LittleEndian.Uint32(raw[24:28]))
	}
	if int16(binary.LittleEndian.Uint16(raw[32:34])) != 3000 {
		t.Fatalf("probScale = %d, want 3000", int16(binary.LittleEndian.Uint16(raw[32:34])))
	}
	if int16(binary.LittleEndian.Uint16(raw[34:36])) != -18816 {
		t.Fatalf("unkProbQ = %d, want -18816", int16(binary.LittleEndian.Uint16(raw[34:36])))
	}

	lm, err := OpenLM(raw, true)
	if err != nil {
		t.Fatalf("OpenLM(verifySHA=true) failed: %v", err)
	}
	if err := lm.Validate(); err != nil {
		t.Fatalf("Validate failed: %v", err)
	}

	// Verify WordID & WordText round-trip.
	wToday, ok := lm.WordID("今天")
	if !ok || lm.WordText(wToday) != "今天" {
		t.Fatalf("WordID(今天) failed: %d %v", wToday, ok)
	}
	wWeather, ok := lm.WordID("天气")
	if !ok {
		t.Fatal("missing 天气")
	}
	wGood, ok := lm.WordID("真好")
	if !ok {
		t.Fatal("missing 真好")
	}
	wBad, ok := lm.WordID("真号")
	if !ok {
		t.Fatal("missing 真号")
	}
	wRain, ok := lm.WordID("下雨")
	if !ok {
		t.Fatal("missing 下雨")
	}
	if _, ok := lm.WordID("不存在"); ok {
		t.Fatal("expected OOV word to return false")
	}
	if _, ok := lm.WordID(""); ok {
		t.Fatal("expected empty string to return false")
	}

	// 1. Direct bigram hit: 今天 -> 天气 (-1.0 * 3000 = -3000).
	if got := lm.Score2Q(wToday, wWeather); got != -3000 {
		t.Fatalf("Score2Q(今天, 天气) = %d, want -3000", got)
	}
	// TransitionBoost(-3000) = floor((-3000 + 15000) * 560 / 15000) = 448.
	if got := lm.TransitionBoost(wToday, wWeather); got != 448 {
		t.Fatalf("TransitionBoost(今天, 天气) = %d, want 448", got)
	}

	// 2. Exact midpoint check: 今天 -> 下雨 (-2.5 * 3000 = -7500) -> TransitionBoost = 280.
	if got := lm.Score2Q(wToday, wRain); got != -7500 {
		t.Fatalf("Score2Q(今天, 下雨) = %d, want -7500", got)
	}
	if got := lm.TransitionBoost(wToday, wRain); got != 280 {
		t.Fatalf("TransitionBoost(今天, 下雨) = %d, want 280", got)
	}

	// 3. Bigram Katz/KN backoff: 今天 -> 真好 not in bigrams.
	// bo(今天) = -0.4 * 3000 = -1200; prob(真好) = -3.2 * 3000 = -9600 => -10800.
	if got := lm.Score2Q(wToday, wGood); got != -10800 {
		t.Fatalf("Score2Q backoff(今天, 真好) = %d, want -10800", got)
	}
	// TransitionBoost(-10800) = floor(4200 * 560 / 15000) = floor(156.8) = 156.
	if got := lm.TransitionBoost(wToday, wGood); got != 156 {
		t.Fatalf("TransitionBoost backoff(今天, 真好) = %d, want 156", got)
	}

	// 4. Trigram direct hit: 今天 天气 真好 (-0.3 * 3000 = -900).
	if got := lm.Score3Q(wToday, wWeather, wGood); got != -900 {
		t.Fatalf("Score3Q hit(今天, 天气, 真好) = %d, want -900", got)
	}
	// Score2Q(天气, 真好) = -4500 => diff = +3600 => floor(3600 * 212 / 3000) = floor(254.4) = 254.
	if got := lm.TrigramDelta(wToday, wWeather, wGood); got != 254 {
		t.Fatalf("TrigramDelta hit(今天, 天气, 真好) = %d, want 254", got)
	}

	// 5. Trigram Katz/KN backoff with non-zero tpBoQ: 今天 天气 真号.
	// tpBoQ(今天, 天气) = -1500; Score2Q(天气, 真号) = -11400 => -12900.
	if got := lm.Score3Q(wToday, wWeather, wBad); got != -12900 {
		t.Fatalf("Score3Q backoff(今天, 天气, 真号) = %d, want -12900", got)
	}
	// diff = -1500 => floor(-1500 * 212 / 3000) = -106.
	if got := lm.TrigramDelta(wToday, wWeather, wBad); got != -106 {
		t.Fatalf("TrigramDelta backoff(今天, 天气, 真号) = %d, want -106", got)
	}

	// 6. Negative non-exact floor division check on TrigramDelta:
	// 天气 -> 真号 has bo = -0.1 (-300), 0 trigrams; query (天气, 真号, 今天).
	// diff = -300 => -300 * 212 / 3000 = -63600 / 3000 = -21.2 => floor = -22 (NOT truncated -21!).
	if got := lm.TrigramDelta(wWeather, wBad, wToday); got != -22 {
		t.Fatalf("TrigramDelta negative floorDiv = %d, want -22", got)
	}

	// 7. Trigram backoff when (w1, w2) exists with bo == 0 (not in tpBgIdx): 天气 真好 今天.
	// Score3Q == Score2Q(真好, 今天), so TrigramDelta == 0.
	if got, want := lm.Score3Q(wWeather, wGood, wToday), lm.Score2Q(wGood, wToday); got != want {
		t.Fatalf("Score3Q zero-bo(天气, 真好, 今天) = %d, want %d", got, want)
	}
	if got := lm.TrigramDelta(wWeather, wGood, wToday); got != 0 {
		t.Fatalf("TrigramDelta zero-bo = %d, want 0", got)
	}

	// 8. Trigram backoff when (w1, w2) does not exist in bigrams: 真好 天气 下雨.
	if got, want := lm.Score3Q(wGood, wWeather, wRain), lm.Score2Q(wWeather, wRain); got != want {
		t.Fatalf("Score3Q missing-bg = %d, want %d", got, want)
	}
	if got := lm.TrigramDelta(wGood, wWeather, wRain); got != 0 {
		t.Fatalf("TrigramDelta missing-bg = %d, want 0", got)
	}

	// 9. OOV and nil LM safety checks.
	const oovID = uint32(999999)
	if got := lm.UnigramProbQ(oovID); got != -18816 {
		t.Fatalf("OOV UnigramProbQ = %d, want -18816", got)
	}
	if got := lm.UnigramBOQ(oovID); got != 0 {
		t.Fatalf("OOV UnigramBOQ = %d, want 0", got)
	}
	if got := lm.Score2Q(oovID, wToday); got != int32(lm.UnigramProbQ(wToday)) {
		t.Fatalf("Score2Q(OOV, w) = %d, want %d", got, lm.UnigramProbQ(wToday))
	}
	if got := lm.Score2Q(wToday, oovID); got != int32(lm.UnigramBOQ(wToday))+int32(lm.UnkProbQ()) {
		t.Fatalf("Score2Q(w, OOV) = %d", got)
	}
	if got := lm.TransitionBoost(oovID, wToday); got != 0 {
		t.Fatalf("TransitionBoost(OOV, w) = %d, want 0", got)
	}
	if got := lm.TrigramDelta(oovID, wToday, wWeather); got != 0 {
		t.Fatalf("TrigramDelta(OOV, w1, w2) = %d, want 0", got)
	}
	var nilLM *LM
	if nilLM.TransitionBoost(0, 1) != 0 || nilLM.TrigramDelta(0, 1, 2) != 0 || nilLM.Score2Q(0, 1) != 0 || nilLM.Score3Q(0, 1, 2) != 0 {
		t.Fatal("nil LM methods should return 0")
	}
}

func TestMLM1ClampingBounds(t *testing.T) {
	in := LMInput{
		Unigrams: []LMUnigram{
			{Text: "a", Prob: -6.0, BO: -2.0},
			{Text: "b", Prob: -6.0, BO: -2.0},
			{Text: "c", Prob: -6.0, BO: -2.0},
		},
		Bigrams: []LMBigram{
			{W1: 0, W2: 1, Prob: 0.0, BO: -4.0},   // score2 = 0 -> TransitionBoost = 560; bo = -12000 -> TrigramDelta clamp -256
			{W1: 1, W2: 2, Prob: -6.0, BO: -0.01}, // score2 = -18000 -> TransitionBoost = 0
		},
		Trigrams: []LMTrigram{
			{W1: 0, W2: 1, W3: 2, Prob: 0.0}, // score3 = 0, score2(1,2) = -18000 => diff = +18000 -> clamp +384
		},
	}
	raw, err := EncodeLM(in)
	if err != nil {
		t.Fatal(err)
	}
	lm, err := OpenLM(raw, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := lm.TransitionBoost(0, 1); got != 560 {
		t.Fatalf("upper clamp TransitionBoost = %d, want 560", got)
	}
	if got := lm.TransitionBoost(1, 2); got != 0 {
		t.Fatalf("lower clamp TransitionBoost = %d, want 0", got)
	}
	if got := lm.TrigramDelta(0, 1, 2); got != 384 {
		t.Fatalf("upper clamp TrigramDelta = %d, want 384", got)
	}
	if got := lm.TrigramDelta(0, 1, 0); got != -256 {
		t.Fatalf("lower clamp TrigramDelta = %d, want -256", got)
	}
}

func TestMLM1AlignmentParityMatrix(t *testing.T) {
	// Test all combinations of odd/even B, P, T, zero bigrams, and pool lengths mod 4 == 0,1,2,3.
	cases := []struct {
		name  string
		input LMInput
	}{
		{
			name: "zero-bigrams-pool-mod1",
			input: LMInput{
				Unigrams: []LMUnigram{{Text: "a", Prob: -1.0}},
			},
		},
		{
			name: "pool-mod2-odd-B-even-P-zero-T",
			input: LMInput{
				Unigrams: []LMUnigram{
					{Text: "a", Prob: -1.0},
					{Text: "b", Prob: -1.5},
				},
				Bigrams: []LMBigram{
					{W1: 0, W2: 1, Prob: -0.5, BO: 0.0},
				},
			},
		},
		{
			name: "pool-mod3-odd-B-odd-P-odd-T",
			input: LMInput{
				Unigrams: []LMUnigram{
					{Text: "a", Prob: -1.0},
					{Text: "bb", Prob: -1.5},
				},
				Bigrams: []LMBigram{
					{W1: 0, W2: 1, Prob: -0.5, BO: -0.2},
				},
				Trigrams: []LMTrigram{
					{W1: 0, W2: 1, W3: 0, Prob: -0.1},
				},
			},
		},
		{
			name: "pool-mod0-even-B-even-P-even-T",
			input: LMInput{
				Unigrams: []LMUnigram{
					{Text: "aa", Prob: -1.0},
					{Text: "bb", Prob: -1.5},
				},
				Bigrams: []LMBigram{
					{W1: 0, W2: 1, Prob: -0.5, BO: -0.2},
					{W1: 1, W2: 0, Prob: -0.6, BO: -0.3},
				},
				Trigrams: []LMTrigram{
					{W1: 0, W2: 1, W3: 0, Prob: -0.1},
					{W1: 1, W2: 0, W3: 1, Prob: -0.2},
				},
			},
		},
		{
			name: "odd-B-even-P-odd-T-no-bo-parent",
			input: LMInput{
				Unigrams: []LMUnigram{
					{Text: "甲", Prob: -1.0},
					{Text: "乙", Prob: -1.2},
					{Text: "丙", Prob: -1.3},
				},
				Bigrams: []LMBigram{
					{W1: 0, W2: 1, Prob: -0.4, BO: 0.0}, // has trigram despite bo == 0 -> must still be in tpBgIdx!
					{W1: 1, W2: 2, Prob: -0.5, BO: -0.1},
					{W1: 2, W2: 0, Prob: -0.6, BO: 0.0},
				},
				Trigrams: []LMTrigram{
					{W1: 0, W2: 1, W3: 2, Prob: -0.2},
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := EncodeLM(tc.input)
			if err != nil {
				t.Fatalf("EncodeLM failed: %v", err)
			}
			if len(raw)%4 != 0 {
				t.Fatalf("len=%d not 4-byte aligned", len(raw))
			}
			lm, err := OpenLM(raw, true)
			if err != nil {
				t.Fatalf("OpenLM failed: %v", err)
			}
			if err := lm.Validate(); err != nil {
				t.Fatalf("Validate failed: %v", err)
			}
			if lm.PoolBytes()%4 != 0 {
				t.Fatalf("poolBytes=%d not 4-byte aligned", lm.PoolBytes())
			}
		})
	}
}

func TestMLM1CorruptionAndErrorRejection(t *testing.T) {
	validIn := LMInput{
		UnkProb: -6.0,
		Unigrams: []LMUnigram{
			{Text: "今天", Prob: -2.0, BO: -0.3},
			{Text: "天气", Prob: -2.5, BO: -0.2},
			{Text: "真好", Prob: -3.0, BO: -0.1},
		},
		Bigrams: []LMBigram{
			{W1: 0, W2: 1, Prob: -1.0, BO: -0.4},
		},
		Trigrams: []LMTrigram{
			{W1: 0, W2: 1, W3: 2, Prob: -0.2},
		},
	}
	base, err := EncodeLM(validIn)
	if err != nil {
		t.Fatal(err)
	}

	mutate := func(fn func([]byte) []byte) []byte {
		cp := append([]byte(nil), base...)
		return fn(cp)
	}

	// Corrupted SHA-256 must fail with verifySHA=true, succeed O(1) with verifySHA=false.
	badSHA := mutate(func(b []byte) []byte { b[64] ^= 0x01; return b })
	if _, err := OpenLM(badSHA, true); err == nil {
		t.Fatal("expected bad SHA-256 to fail verifySHA=true")
	}
	if _, err := OpenLM(badSHA, false); err != nil {
		t.Fatalf("expected verifySHA=false to skip SHA check, got %v", err)
	}

	rehash := func(b []byte) []byte {
		sum := lmHash(b)
		copy(b[64:96], sum[:])
		return b
	}

	badFiles := []struct {
		name string
		data []byte
	}{
		{"too short", base[:64]},
		{"bad magic", rehash(mutate(func(b []byte) []byte { b[0] = 'X'; return b }))},
		{"bad version", rehash(mutate(func(b []byte) []byte { binary.LittleEndian.PutUint16(b[4:6], 2); return b }))},
		{"nonzero flags", rehash(mutate(func(b []byte) []byte { binary.LittleEndian.PutUint16(b[6:8], 1); return b }))},
		{"fileBytes mismatch", rehash(mutate(func(b []byte) []byte { binary.LittleEndian.PutUint32(b[8:12], uint32(len(b)+4)); return b }))},
		{"truncated", base[:len(base)-4]},
		{"extra trailing bytes", append(append([]byte(nil), base...), 0, 0, 0, 0)},
		{"zero unigrams", rehash(mutate(func(b []byte) []byte { binary.LittleEndian.PutUint32(b[12:16], 0); return b }))},
		{"P exceeds B", rehash(mutate(func(b []byte) []byte { binary.LittleEndian.PutUint32(b[20:24], 2); return b }))},
		{"unaligned poolBytes", rehash(mutate(func(b []byte) []byte { binary.LittleEndian.PutUint32(b[28:32], 13); return b }))},
		{"bad probScale", rehash(mutate(func(b []byte) []byte { binary.LittleEndian.PutUint16(b[32:34], 1000); return b }))},
		{"positive unkProbQ", rehash(mutate(func(b []byte) []byte { binary.LittleEndian.PutUint16(b[34:36], 1); return b }))},
		{"missing unkProbQ", rehash(mutate(func(b []byte) []byte { binary.LittleEndian.PutUint16(b[34:36], 0x8000); return b }))},
		{"nonzero reserved header", rehash(mutate(func(b []byte) []byte { b[40] = 1; return b }))},
		{"nonzero bgProbQ pad", rehash(mutate(func(b []byte) []byte {
			// B=1 (odd), find bgProbQ pad offset: 96 + (3+1)*16 + poolBytes(20) + 1*4 + 1*2 = 186.
			b[96+4*16+20+4+2] = 0x55
			return b
		}))},
		{"bad unigram sentinel bgStart", rehash(mutate(func(b []byte) []byte {
			binary.LittleEndian.PutUint32(b[96+3*16+12:96+3*16+16], 99)
			return b
		}))},
	}

	for _, tc := range badFiles {
		t.Run("OpenLM/"+tc.name, func(t *testing.T) {
			if _, err := OpenLM(tc.data, true); err == nil {
				t.Fatalf("expected OpenLM error for %s", tc.name)
			}
		})
	}

	// Validate() must catch table-level corruption even when header & SHA are recomputed.
	badTable := rehash(mutate(func(b []byte) []byte {
		// Set non-zero reserved field in unigram row 0.
		binary.LittleEndian.PutUint16(b[96+6:96+8], 7)
		return b
	}))
	lmBad, err := OpenLM(badTable, true)
	if err != nil {
		t.Fatalf("expected O(1) OpenLM to succeed before Validate, got %v", err)
	}
	if err := lmBad.Validate(); err == nil {
		t.Fatal("expected Validate to reject non-zero unigram reserved field")
	}

	// EncodeLM invalid inputs.
	badInputs := []struct {
		name string
		in   LMInput
	}{
		{"empty unigrams", LMInput{}},
		{"bad probScale", LMInput{ProbScale: 1000, Unigrams: []LMUnigram{{Text: "a", Prob: -1}}}},
		{"positive unkProb", LMInput{UnkProb: 0.1, Unigrams: []LMUnigram{{Text: "a", Prob: -1}}}},
		{"NaN prob", LMInput{Unigrams: []LMUnigram{{Text: "a", Prob: math.NaN()}}}},
		{"Inf bo", LMInput{Unigrams: []LMUnigram{{Text: "a", Prob: -1, BO: math.Inf(-1)}}}},
		{"positive prob", LMInput{Unigrams: []LMUnigram{{Text: "a", Prob: 0.5}}}},
		{"empty text", LMInput{Unigrams: []LMUnigram{{Text: "", Prob: -1}}}},
		{"nul in text", LMInput{Unigrams: []LMUnigram{{Text: "a\x00b", Prob: -1}}}},
		{"invalid utf8", LMInput{Unigrams: []LMUnigram{{Text: "\xff\xfe", Prob: -1}}}},
		{"duplicate unigram", LMInput{Unigrams: []LMUnigram{{Text: "a", Prob: -1}, {Text: "a", Prob: -2}}}},
		{"bigram oob", LMInput{Unigrams: []LMUnigram{{Text: "a", Prob: -1}}, Bigrams: []LMBigram{{W1: 0, W2: 1, Prob: -1}}}},
		{"duplicate bigram", LMInput{Unigrams: []LMUnigram{{Text: "a", Prob: -1}}, Bigrams: []LMBigram{{W1: 0, W2: 0, Prob: -1}, {W1: 0, W2: 0, Prob: -2}}}},
		{"orphan trigram", LMInput{Unigrams: []LMUnigram{{Text: "a", Prob: -1}}, Trigrams: []LMTrigram{{W1: 0, W2: 0, W3: 0, Prob: -1}}}},
		{"duplicate trigram", LMInput{
			Unigrams: []LMUnigram{{Text: "a", Prob: -1}},
			Bigrams:  []LMBigram{{W1: 0, W2: 0, Prob: -1}},
			Trigrams: []LMTrigram{{W1: 0, W2: 0, W3: 0, Prob: -1}, {W1: 0, W2: 0, W3: 0, Prob: -2}},
		}},
	}
	for _, tc := range badInputs {
		t.Run("EncodeLM/"+tc.name, func(t *testing.T) {
			if _, err := EncodeLM(tc.in); err == nil {
				t.Fatalf("expected EncodeLM error for %s", tc.name)
			}
		})
	}
}
