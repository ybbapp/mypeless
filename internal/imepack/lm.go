package imepack

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"errors"
	"math"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	MLM1Magic     = "MLM1"
	MLM1Header    = 96
	MLM1Version   = 1
	MLM1ProbScale = 3000
	MLM1Missing   = -32768

	MaxLM         = 68 << 20
	MaxLMUnigrams = 1_000_000
	MaxLMBigrams  = 8_000_000
	MaxLMTrigrams = 8_000_000

	lmUnigramRowBytes = 16
)

var invalidLM = errors.New("invalid MLM1 language model")

// LMUnigram describes a single vocabulary entry and its ARPA 1-gram log10 parameters.
type LMUnigram struct {
	Text string
	Prob float64
	BO   float64
}

// LMBigram describes an ARPA 2-gram referencing indices in LMInput.Unigrams.
type LMBigram struct {
	W1, W2 uint32
	Prob   float64
	BO     float64
}

// LMTrigram describes an ARPA 3-gram referencing indices in LMInput.Unigrams.
type LMTrigram struct {
	W1, W2, W3 uint32
	Prob       float64
}

// LMInput supplies unigrams, bigrams, and trigrams for EncodeLM.
// Unigrams may be provided in any order; EncodeLM sorts them canonically in UTF-8
// byte order and remaps all bigram and trigram word IDs.
type LMInput struct {
	ProbScale int16   // Defaults to MLM1ProbScale (3000) when 0.
	UnkProb   float64 // log10 <unk> probability (<= 0); when 0, uses minimum unigram prob.
	Unigrams  []LMUnigram
	Bigrams   []LMBigram
	Trigrams  []LMTrigram
}

// LM is a zero-copy reader over an immutable MLM1 binary buffer.
type LM struct {
	unigramCount  uint32
	bigramCount   uint32
	tgParentCount uint32
	trigramCount  uint32
	poolBytes     uint32
	probScale     int16
	unkProbQ      int16

	unigrams  []byte // (V+1) * 16 B
	pool      []byte // S B (S % 4 == 0)
	bgW2      []byte // B * 4 B
	bgProbQ   []byte // B * 2 B
	tpBgIdx   []byte // P * 4 B
	tpTgStart []byte // (P+1) * 4 B
	tpBoQ     []byte // P * 2 B
	tgW3      []byte // T * 4 B
	tgProbQ   []byte // T * 2 B
}

// QuantizeLMProb quantizes a log10 probability or backoff weight using scale 3000,
// clamping to [-32767, 0] so MLM1Missing (-32768) stays reserved.
func QuantizeLMProb(log10Val float64) int16 {
	scaled := math.Round(log10Val * float64(MLM1ProbScale))
	if scaled < -32767 {
		return -32767
	}
	if scaled > 0 {
		return 0
	}
	return int16(scaled)
}

func align4(n uint64) uint64 {
	return (n + 3) &^ 3
}

func floorDiv(num, den int64) int64 {
	q := num / den
	if num < 0 && num%den != 0 {
		q--
	}
	return q
}

func validLog10(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v <= 0
}

func lmHash(data []byte) [32]byte {
	h := sha256.New()
	h.Write(data[:64])
	var zero [32]byte
	h.Write(zero[:])
	h.Write(data[96:])
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum
}

// EncodeLM encodes LMInput into a canonical, 4-byte-aligned MLM1 binary with
// a 96-byte header and full SHA-256 digest over the file with bytes 64..95 zeroed.
func EncodeLM(in LMInput) ([]byte, error) {
	scale := in.ProbScale
	if scale == 0 {
		scale = MLM1ProbScale
	}
	if scale != MLM1ProbScale {
		return nil, invalidLM
	}
	if !validLog10(in.UnkProb) {
		return nil, invalidLM
	}

	vCount := len(in.Unigrams)
	bCount := len(in.Bigrams)
	tCount := len(in.Trigrams)
	if vCount < 1 || vCount > MaxLMUnigrams || bCount > MaxLMBigrams || tCount > MaxLMTrigrams {
		return nil, invalidLM
	}

	type indexedUni struct {
		origIdx uint32
		text    string
		probQ   int16
		boQ     int16
	}
	unis := make([]indexedUni, vCount)
	minProbQ := int16(0)
	for i, u := range in.Unigrams {
		if len(u.Text) == 0 || len(u.Text) > 65535 || !utf8.ValidString(u.Text) || strings.IndexByte(u.Text, 0) >= 0 {
			return nil, invalidLM
		}
		if !validLog10(u.Prob) || !validLog10(u.BO) {
			return nil, invalidLM
		}
		pq := QuantizeLMProb(u.Prob)
		bq := QuantizeLMProb(u.BO)
		if i == 0 || pq < minProbQ {
			minProbQ = pq
		}
		unis[i] = indexedUni{
			origIdx: uint32(i),
			text:    u.Text,
			probQ:   pq,
			boQ:     bq,
		}
	}
	slices.SortFunc(unis, func(a, b indexedUni) int {
		return strings.Compare(a.text, b.text)
	})
	remap := make([]uint32, vCount)
	var poolRawLen uint64
	for i, u := range unis {
		if i > 0 && unis[i-1].text >= u.text {
			return nil, invalidLM
		}
		remap[u.origIdx] = uint32(i)
		poolRawLen += uint64(len(u.text))
	}
	poolBytes := align4(poolRawLen)
	if poolBytes > MaxLM {
		return nil, invalidLM
	}

	unkProbQ := minProbQ
	if in.UnkProb < 0 {
		unkProbQ = QuantizeLMProb(in.UnkProb)
	}

	type canonBigram struct {
		w1, w2 uint32
		probQ  int16
		boQ    int16
	}
	bigrams := make([]canonBigram, bCount)
	for i, bg := range in.Bigrams {
		if int(bg.W1) >= vCount || int(bg.W2) >= vCount || !validLog10(bg.Prob) || !validLog10(bg.BO) {
			return nil, invalidLM
		}
		bigrams[i] = canonBigram{
			w1:    remap[bg.W1],
			w2:    remap[bg.W2],
			probQ: QuantizeLMProb(bg.Prob),
			boQ:   QuantizeLMProb(bg.BO),
		}
	}
	slices.SortFunc(bigrams, func(a, b canonBigram) int {
		return cmp.Or(cmp.Compare(a.w1, b.w1), cmp.Compare(a.w2, b.w2))
	})
	bgStarts := make([]uint32, vCount+1)
	cursor := 0
	for w1 := range vCount {
		bgStarts[w1] = uint32(cursor)
		for cursor < bCount && int(bigrams[cursor].w1) == w1 {
			if cursor > int(bgStarts[w1]) && bigrams[cursor-1].w2 >= bigrams[cursor].w2 {
				return nil, invalidLM
			}
			cursor++
		}
	}
	bgStarts[vCount] = uint32(bCount)

	findBigram := func(w1, w2 uint32) (uint32, bool) {
		lo := bgStarts[w1]
		hi := bgStarts[w1+1]
		idx, ok := sort.Find(int(hi-lo), func(i int) int {
			return cmp.Compare(w2, bigrams[lo+uint32(i)].w2)
		})
		if !ok {
			return 0, false
		}
		return lo + uint32(idx), true
	}

	type canonTrigram struct {
		bgIdx uint32
		w3    uint32
		probQ int16
	}
	trigrams := make([]canonTrigram, tCount)
	for i, tg := range in.Trigrams {
		if int(tg.W1) >= vCount || int(tg.W2) >= vCount || int(tg.W3) >= vCount || !validLog10(tg.Prob) {
			return nil, invalidLM
		}
		bgIdx, ok := findBigram(remap[tg.W1], remap[tg.W2])
		if !ok {
			return nil, invalidLM
		}
		trigrams[i] = canonTrigram{
			bgIdx: bgIdx,
			w3:    remap[tg.W3],
			probQ: QuantizeLMProb(tg.Prob),
		}
	}
	slices.SortFunc(trigrams, func(a, b canonTrigram) int {
		return cmp.Or(cmp.Compare(a.bgIdx, b.bgIdx), cmp.Compare(a.w3, b.w3))
	})
	for i := 1; i < len(trigrams); i++ {
		if trigrams[i-1].bgIdx == trigrams[i].bgIdx && trigrams[i-1].w3 == trigrams[i].w3 {
			return nil, invalidLM
		}
	}

	// Build sparse trigram parent tables for every bigram having boQ != 0 or >= 1 trigram.
	var tpBgIdx []uint32
	var tpTgStart []uint32
	var tpBoQ []int16
	tgCursor := 0
	for bIdx := 0; bIdx < bCount; bIdx++ {
		hasTG := tgCursor < tCount && trigrams[tgCursor].bgIdx == uint32(bIdx)
		if bigrams[bIdx].boQ == 0 && !hasTG {
			continue
		}
		tpBgIdx = append(tpBgIdx, uint32(bIdx))
		tpTgStart = append(tpTgStart, uint32(tgCursor))
		tpBoQ = append(tpBoQ, bigrams[bIdx].boQ)
		for tgCursor < tCount && trigrams[tgCursor].bgIdx == uint32(bIdx) {
			tgCursor++
		}
	}
	if tgCursor != tCount {
		return nil, invalidLM
	}
	tpTgStart = append(tpTgStart, uint32(tCount))
	pCount := len(tpBgIdx)

	totalSize := uint64(MLM1Header) +
		uint64(vCount+1)*lmUnigramRowBytes +
		poolBytes +
		uint64(bCount)*4 +
		align4(uint64(bCount)*2) +
		uint64(pCount)*4 +
		uint64(pCount+1)*4 +
		align4(uint64(pCount)*2) +
		uint64(tCount)*4 +
		align4(uint64(tCount)*2)
	if totalSize > MaxLM {
		return nil, invalidLM
	}

	out := make([]byte, totalSize)
	copy(out[0:4], MLM1Magic)
	le.PutUint16(out[4:6], MLM1Version)
	le.PutUint16(out[6:8], 0)
	le.PutUint32(out[8:12], uint32(totalSize))
	le.PutUint32(out[12:16], uint32(vCount))
	le.PutUint32(out[16:20], uint32(bCount))
	le.PutUint32(out[20:24], uint32(pCount))
	le.PutUint32(out[24:28], uint32(tCount))
	le.PutUint32(out[28:32], uint32(poolBytes))
	le.PutUint16(out[32:34], uint16(scale))
	le.PutUint16(out[34:36], uint16(unkProbQ))

	// Section 1 & 2: unigrams + pool.
	off := uint64(MLM1Header)
	poolOff := off + uint64(vCount+1)*lmUnigramRowBytes
	var textCursor uint32
	for i, u := range unis {
		row := out[off : off+lmUnigramRowBytes]
		le.PutUint32(row[0:4], textCursor)
		le.PutUint16(row[4:6], uint16(len(u.text)))
		le.PutUint16(row[6:8], 0)
		le.PutUint16(row[8:10], uint16(u.probQ))
		le.PutUint16(row[10:12], uint16(u.boQ))
		le.PutUint32(row[12:16], bgStarts[i])
		copy(out[poolOff+uint64(textCursor):], u.text)
		textCursor += uint32(len(u.text))
		off += lmUnigramRowBytes
	}
	// Sentinel row V.
	le.PutUint32(out[off+12:off+16], uint32(bCount))
	off = poolOff + poolBytes

	// Section 3: bgW2.
	for _, bg := range bigrams {
		le.PutUint32(out[off:off+4], bg.w2)
		off += 4
	}
	// Section 4: bgProbQ (+ 2B zero pad if B is odd).
	for _, bg := range bigrams {
		le.PutUint16(out[off:off+2], uint16(bg.probQ))
		off += 2
	}
	if bCount&1 == 1 {
		off += 2
	}
	// Section 5: tpBgIdx.
	for _, idx := range tpBgIdx {
		le.PutUint32(out[off:off+4], idx)
		off += 4
	}
	// Section 6: tpTgStart.
	for _, st := range tpTgStart {
		le.PutUint32(out[off:off+4], st)
		off += 4
	}
	// Section 7: tpBoQ (+ 2B zero pad if P is odd).
	for _, bo := range tpBoQ {
		le.PutUint16(out[off:off+2], uint16(bo))
		off += 2
	}
	if pCount&1 == 1 {
		off += 2
	}
	// Section 8: tgW3.
	for _, tg := range trigrams {
		le.PutUint32(out[off:off+4], tg.w3)
		off += 4
	}
	// Section 9: tgProbQ (+ 2B zero pad if T is odd).
	for _, tg := range trigrams {
		le.PutUint16(out[off:off+2], uint16(tg.probQ))
		off += 2
	}
	if tCount&1 == 1 {
		off += 2
	}
	if off != totalSize {
		return nil, invalidLM
	}

	sum := lmHash(out)
	copy(out[64:96], sum[:])
	return out, nil
}

// OpenLM opens an MLM1 buffer in O(1) time (validating header, alignment,
// section bounds, and sentinels). When verifySHA is true, it also verifies the
// full 32-byte SHA-256 digest stored at header bytes 64..95.
// Keep data immutable for the lifetime of the returned LM.
func OpenLM(data []byte, verifySHA bool) (*LM, error) {
	if len(data) < MLM1Header || len(data) > MaxLM {
		return nil, invalidLM
	}
	if string(data[0:4]) != MLM1Magic || le.Uint16(data[4:6]) != MLM1Version || le.Uint16(data[6:8]) != 0 {
		return nil, invalidLM
	}
	fileBytes := uint64(le.Uint32(data[8:12]))
	if fileBytes != uint64(len(data)) || fileBytes%4 != 0 {
		return nil, invalidLM
	}
	vCount := uint64(le.Uint32(data[12:16]))
	bCount := uint64(le.Uint32(data[16:20]))
	pCount := uint64(le.Uint32(data[20:24]))
	tCount := uint64(le.Uint32(data[24:28]))
	poolBytes := uint64(le.Uint32(data[28:32]))
	probScale := int16(le.Uint16(data[32:34]))
	unkProbQ := int16(le.Uint16(data[34:36]))

	if vCount < 1 || vCount > MaxLMUnigrams || bCount > MaxLMBigrams || pCount > bCount || tCount > MaxLMTrigrams || poolBytes%4 != 0 {
		return nil, invalidLM
	}
	if probScale != MLM1ProbScale || unkProbQ > 0 || unkProbQ == MLM1Missing {
		return nil, invalidLM
	}
	for _, b := range data[36:64] {
		if b != 0 {
			return nil, invalidLM
		}
	}

	offUni := uint64(MLM1Header)
	offPool := offUni + (vCount+1)*lmUnigramRowBytes
	offBgW2 := offPool + poolBytes
	offBgProb := offBgW2 + bCount*4
	offTpBgIdx := offBgProb + align4(bCount*2)
	offTpTgStart := offTpBgIdx + pCount*4
	offTpBo := offTpTgStart + (pCount+1)*4
	offTgW3 := offTpBo + align4(pCount*2)
	offTgProb := offTgW3 + tCount*4
	total := offTgProb + align4(tCount*2)
	if total != fileBytes {
		return nil, invalidLM
	}

	// Verify sentinel rows and alignment padding bytes in O(1).
	sentinelUni := data[offUni+vCount*lmUnigramRowBytes : offUni+(vCount+1)*lmUnigramRowBytes]
	for i := 0; i < 12; i++ {
		if sentinelUni[i] != 0 {
			return nil, invalidLM
		}
	}
	if uint64(le.Uint32(sentinelUni[12:16])) != bCount {
		return nil, invalidLM
	}
	if le.Uint32(data[offUni+12:offUni+16]) != 0 {
		return nil, invalidLM
	}
	if le.Uint32(data[offTpTgStart:offTpTgStart+4]) != 0 || uint64(le.Uint32(data[offTpTgStart+pCount*4:offTpTgStart+(pCount+1)*4])) != tCount {
		return nil, invalidLM
	}
	if bCount&1 == 1 && le.Uint16(data[offBgProb+bCount*2:offBgProb+bCount*2+2]) != 0 {
		return nil, invalidLM
	}
	if pCount&1 == 1 && le.Uint16(data[offTpBo+pCount*2:offTpBo+pCount*2+2]) != 0 {
		return nil, invalidLM
	}
	if tCount&1 == 1 && le.Uint16(data[offTgProb+tCount*2:offTgProb+tCount*2+2]) != 0 {
		return nil, invalidLM
	}

	if verifySHA {
		sum := lmHash(data)
		if !bytes.Equal(data[64:96], sum[:]) {
			return nil, invalidLM
		}
	}

	return &LM{
		unigramCount:  uint32(vCount),
		bigramCount:   uint32(bCount),
		tgParentCount: uint32(pCount),
		trigramCount:  uint32(tCount),
		poolBytes:     uint32(poolBytes),
		probScale:     probScale,
		unkProbQ:      unkProbQ,
		unigrams:      data[offUni:offPool],
		pool:          data[offPool:offBgW2],
		bgW2:          data[offBgW2:offBgProb],
		bgProbQ:       data[offBgProb : offBgProb+bCount*2],
		tpBgIdx:       data[offTpBgIdx:offTpTgStart],
		tpTgStart:     data[offTpTgStart:offTpBo],
		tpBoQ:         data[offTpBo : offTpBo+pCount*2],
		tgW3:          data[offTgW3:offTgProb],
		tgProbQ:       data[offTgProb : offTgProb+tCount*2],
	}, nil
}

// Validate performs a full structural audit of all MLM1 tables and invariants.
func (lm *LM) Validate() error {
	if lm == nil {
		return invalidLM
	}
	if !utf8.Valid(lm.pool) {
		return invalidLM
	}
	v := lm.unigramCount
	b := lm.bigramCount
	p := lm.tgParentCount
	t := lm.trigramCount
	poolLen := uint64(len(lm.pool))

	var prevText string
	var prevBgStart uint32
	for i := uint32(0); i < v; i++ {
		row := lm.unigrams[uint64(i)*lmUnigramRowBytes : uint64(i+1)*lmUnigramRowBytes]
		textOff := uint64(le.Uint32(row[0:4]))
		textLen := uint64(le.Uint16(row[4:6]))
		reserved := le.Uint16(row[6:8])
		probQ := int16(le.Uint16(row[8:10]))
		boQ := int16(le.Uint16(row[10:12]))
		bgStart := le.Uint32(row[12:16])
		nextBgStart := le.Uint32(lm.unigrams[uint64(i+1)*lmUnigramRowBytes+12 : uint64(i+1)*lmUnigramRowBytes+16])
		if reserved != 0 || textLen == 0 || textOff+textLen > poolLen {
			return invalidLM
		}
		if probQ > 0 || probQ == MLM1Missing || boQ > 0 || boQ == MLM1Missing {
			return invalidLM
		}
		if bgStart < prevBgStart || bgStart > nextBgStart || nextBgStart > b {
			return invalidLM
		}
		raw := lm.pool[textOff : textOff+textLen]
		if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
			return invalidLM
		}
		text := string(raw)
		if i > 0 && text <= prevText {
			return invalidLM
		}
		prevText = text
		prevBgStart = nextBgStart

		for j := bgStart; j < nextBgStart; j++ {
			w2 := le.Uint32(lm.bgW2[uint64(j)*4 : uint64(j)*4+4])
			pq := int16(le.Uint16(lm.bgProbQ[uint64(j)*2 : uint64(j)*2+2]))
			if w2 >= v || pq > 0 || pq == MLM1Missing {
				return invalidLM
			}
			if j > bgStart {
				prevW2 := le.Uint32(lm.bgW2[uint64(j-1)*4 : uint64(j-1)*4+4])
				if w2 <= prevW2 {
					return invalidLM
				}
			}
		}
	}
	if prevBgStart != b {
		return invalidLM
	}

	var prevTgStart uint32
	for i := uint32(0); i < p; i++ {
		bgIdx := le.Uint32(lm.tpBgIdx[uint64(i)*4 : uint64(i)*4+4])
		if bgIdx >= b {
			return invalidLM
		}
		if i > 0 {
			prevBgIdx := le.Uint32(lm.tpBgIdx[uint64(i-1)*4 : uint64(i-1)*4+4])
			if bgIdx <= prevBgIdx {
				return invalidLM
			}
		}
		boQ := int16(le.Uint16(lm.tpBoQ[uint64(i)*2 : uint64(i)*2+2]))
		if boQ > 0 || boQ == MLM1Missing {
			return invalidLM
		}
		tgStart := le.Uint32(lm.tpTgStart[uint64(i)*4 : uint64(i)*4+4])
		nextTgStart := le.Uint32(lm.tpTgStart[uint64(i+1)*4 : uint64(i+1)*4+4])
		if tgStart < prevTgStart || tgStart > nextTgStart || nextTgStart > t {
			return invalidLM
		}
		prevTgStart = nextTgStart
		for j := tgStart; j < nextTgStart; j++ {
			w3 := le.Uint32(lm.tgW3[uint64(j)*4 : uint64(j)*4+4])
			pq := int16(le.Uint16(lm.tgProbQ[uint64(j)*2 : uint64(j)*2+2]))
			if w3 >= v || pq > 0 || pq == MLM1Missing {
				return invalidLM
			}
			if j > tgStart {
				prevW3 := le.Uint32(lm.tgW3[uint64(j-1)*4 : uint64(j-1)*4+4])
				if w3 <= prevW3 {
					return invalidLM
				}
			}
		}
	}
	if prevTgStart != t {
		return invalidLM
	}
	return nil
}

func (lm *LM) UnigramCount() uint32       { return lm.unigramCount }
func (lm *LM) BigramCount() uint32        { return lm.bigramCount }
func (lm *LM) TrigramParentCount() uint32 { return lm.tgParentCount }
func (lm *LM) TrigramCount() uint32       { return lm.trigramCount }
func (lm *LM) PoolBytes() uint32          { return lm.poolBytes }
func (lm *LM) ProbScale() int16           { return lm.probScale }
func (lm *LM) UnkProbQ() int16            { return lm.unkProbQ }

func (lm *LM) wordBytes(w uint32) []byte {
	if lm == nil || w >= lm.unigramCount {
		return nil
	}
	row := lm.unigrams[uint64(w)*lmUnigramRowBytes : uint64(w+1)*lmUnigramRowBytes]
	start := uint64(le.Uint32(row[0:4]))
	end := start + uint64(le.Uint16(row[4:6]))
	if end > uint64(len(lm.pool)) {
		return nil
	}
	return lm.pool[start:end]
}

// WordText returns the UTF-8 string for unigram ID w, or "" if out of bounds.
func (lm *LM) WordText(w uint32) string {
	b := lm.wordBytes(w)
	if len(b) == 0 {
		return ""
	}
	return string(b)
}

// UnigramProbQ returns the quantized log10 unigram probability for w, or UnkProbQ if OOV.
func (lm *LM) UnigramProbQ(w uint32) int16 {
	if lm == nil {
		return MLM1Missing
	}
	if w >= lm.unigramCount {
		return lm.unkProbQ
	}
	off := uint64(w) * lmUnigramRowBytes
	return int16(le.Uint16(lm.unigrams[off+8 : off+10]))
}

// UnigramBOQ returns the quantized log10 unigram backoff weight for w, or 0 if OOV.
func (lm *LM) UnigramBOQ(w uint32) int16 {
	if lm == nil || w >= lm.unigramCount {
		return 0
	}
	off := uint64(w) * lmUnigramRowBytes
	return int16(le.Uint16(lm.unigrams[off+10 : off+12]))
}

// WordID looks up text via binary search over the sorted unigram table.
func (lm *LM) WordID(text string) (uint32, bool) {
	if lm == nil || text == "" {
		return 0, false
	}
	idx, ok := sort.Find(int(lm.unigramCount), func(i int) int {
		return strings.Compare(text, string(lm.wordBytes(uint32(i))))
	})
	if !ok {
		return 0, false
	}
	return uint32(idx), true
}

// BigramIndex returns the bigram row index for (w1, w2), or -1 if absent.
func (lm *LM) BigramIndex(w1, w2 uint32) int32 {
	if lm == nil || w1 >= lm.unigramCount || w2 >= lm.unigramCount {
		return -1
	}
	lo := le.Uint32(lm.unigrams[uint64(w1)*lmUnigramRowBytes+12 : uint64(w1)*lmUnigramRowBytes+16])
	hi := le.Uint32(lm.unigrams[uint64(w1+1)*lmUnigramRowBytes+12 : uint64(w1+1)*lmUnigramRowBytes+16])
	if lo >= hi || hi > lm.bigramCount {
		return -1
	}
	idx, ok := sort.Find(int(hi-lo), func(i int) int {
		cur := le.Uint32(lm.bgW2[uint64(lo+uint32(i))*4 : uint64(lo+uint32(i))*4+4])
		return cmp.Compare(w2, cur)
	})
	if !ok {
		return -1
	}
	return int32(lo) + int32(idx)
}

func (lm *LM) bgProbQAt(bIdx uint32) int16 {
	return int16(le.Uint16(lm.bgProbQ[uint64(bIdx)*2 : uint64(bIdx)*2+2]))
}

func (lm *LM) tpBoQAt(pIdx uint32) int16 {
	return int16(le.Uint16(lm.tpBoQ[uint64(pIdx)*2 : uint64(pIdx)*2+2]))
}

func (lm *LM) tgProbQAt(tIdx uint32) int16 {
	return int16(le.Uint16(lm.tgProbQ[uint64(tIdx)*2 : uint64(tIdx)*2+2]))
}

// Score2Q returns the quantized log10 P(w2 | w1) (scale 3000) with Katz/KN backoff.
func (lm *LM) Score2Q(w1, w2 uint32) int32 {
	if lm == nil {
		return 0
	}
	if bIdx := lm.BigramIndex(w1, w2); bIdx >= 0 {
		return int32(lm.bgProbQAt(uint32(bIdx)))
	}
	return int32(lm.UnigramBOQ(w1)) + int32(lm.UnigramProbQ(w2))
}

// Score3Q returns the quantized log10 P(w3 | w1, w2) (scale 3000) with Katz/KN backoff.
func (lm *LM) Score3Q(w1, w2, w3 uint32) int32 {
	if lm == nil {
		return 0
	}
	if w1 < lm.unigramCount && w2 < lm.unigramCount && w3 < lm.unigramCount {
		if bIdx := lm.BigramIndex(w1, w2); bIdx >= 0 {
			pIdx, ok := sort.Find(int(lm.tgParentCount), func(i int) int {
				cur := le.Uint32(lm.tpBgIdx[uint64(i)*4 : uint64(i)*4+4])
				return cmp.Compare(uint32(bIdx), cur)
			})
			if ok {
				lo := le.Uint32(lm.tpTgStart[uint64(pIdx)*4 : uint64(pIdx)*4+4])
				hi := le.Uint32(lm.tpTgStart[uint64(pIdx+1)*4 : uint64(pIdx+1)*4+4])
				if lo < hi && hi <= lm.trigramCount {
					tOff, found := sort.Find(int(hi-lo), func(i int) int {
						cur := le.Uint32(lm.tgW3[uint64(lo+uint32(i))*4 : uint64(lo+uint32(i))*4+4])
						return cmp.Compare(w3, cur)
					})
					if found {
						return int32(lm.tgProbQAt(lo + uint32(tOff)))
					}
				}
				return int32(lm.tpBoQAt(uint32(pIdx))) + lm.Score2Q(w2, w3)
			}
		}
	}
	return lm.Score2Q(w2, w3)
}

// TransitionBoost converts Score2Q(w1, w2) into the decoder's Viterbi transition
// bonus in [0, 560]: clamp(floor((Score2Q(w1, w2) + 15000) * 560 / 15000), 0, 560).
// Returns 0 when either word is OOV or lm is nil.
func (lm *LM) TransitionBoost(w1, w2 uint32) int {
	if lm == nil || w1 >= lm.unigramCount || w2 >= lm.unigramCount {
		return 0
	}
	s := int64(lm.Score2Q(w1, w2))
	boost := floorDiv((s+15000)*560, 15000)
	if boost < 0 {
		return 0
	}
	if boost > 560 {
		return 560
	}
	return int(boost)
}

// TrigramDelta computes the 3-gram lift over 2-gram in [-256, +384]:
// clamp(floor((Score3Q(w1, w2, w3) - Score2Q(w2, w3)) * 212 / 3000), -256, 384).
// Uses mathematical floor division for negative numerators so Swift and Kotlin
// implementations can match Go golden vectors bit-for-bit.
// Returns 0 when any word is OOV or lm is nil.
func (lm *LM) TrigramDelta(w1, w2, w3 uint32) int {
	if lm == nil || w1 >= lm.unigramCount || w2 >= lm.unigramCount || w3 >= lm.unigramCount {
		return 0
	}
	diff := int64(lm.Score3Q(w1, w2, w3)) - int64(lm.Score2Q(w2, w3))
	delta := floorDiv(diff*212, int64(MLM1ProbScale))
	if delta < -256 {
		return -256
	}
	if delta > 384 {
		return 384
	}
	return int(delta)
}
