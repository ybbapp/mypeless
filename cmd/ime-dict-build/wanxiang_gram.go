package main

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/imepack"
)

const (
	wanxiangGramDir          = "third_party/wanxiang-gram"
	wanxiangGramHeaderBytes  = 44
	wanxiangGramFormatPrefix = "Rime::Grammar/1.0\x00"
	wanxiangGramValueScale   = 10000.0

	wanxiangMaxTotalVocab = 140000
	wanxiangMaxLMBytes    = 62 << 20 // Safely under imepack.MaxLM (68 MiB)
	wanxiangMaxRunes      = 9
	wanxiangBlendMinDelta = 0.50
	wanxiangBlendWeight   = 0.25
	wanxiangBlendMaxLift  = 0.60
	wanxiangProbFloor     = -5.5
	wanxiangProbCeil      = -0.05
	wanxiangExpandedBO    = -0.3
)

type wanxiangGramLock struct {
	Release string `json:"release"`
	Files   map[string]struct {
		URL    string `json:"url"`
		SHA256 string `json:"sha256"`
		Bytes  int64  `json:"bytes"`
	} `json:"files"`
}

// EncodeGram encodes UTF-8 text into Rime Octagram's compact byte encoding
// (exact port of lotem/librime-octagram/src/gram_encoding.cc).
func EncodeGram(text string) []byte {
	out := make([]byte, 0, len(text)*2)
	for _, r := range text {
		u := uint32(r)
		if u < 0x80 {
			if u == 0 {
				out = append(out, 0xE0)
			} else {
				out = append(out, byte(u))
			}
		} else if u >= 0x4000 && u < 0xA000 {
			if (u & 0xFF) == 0 {
				out = append(out, 0xE1, byte((u>>8)+0x40))
			} else {
				out = append(out, byte((u>>8)+0x40), byte(u&0xFF))
			}
		} else {
			bits := 32
			for bits > 0 && (u&0xFE000000) == 0 {
				bits -= 7
				u <<= 7
			}
			n := (bits + 6) / 7
			out = append(out, byte(0xE0|n))
			for n > 0 {
				n--
				out = append(out, byte(((u>>25)&0x7F)|0x80))
				u <<= 7
			}
		}
	}
	return out
}

// DecodeGram decodes a Rime Octagram gram_encoding byte sequence back to UTF-8.
func DecodeGram(b []byte) (string, error) {
	out := make([]byte, 0, len(b)*2)
	for i := 0; i < len(b); {
		b0 := b[i]
		switch {
		case b0 == 0:
			return "", errors.New("gram_encoding: unexpected NUL byte")
		case b0 < 0x80:
			out = append(out, b0)
			i++
		case b0 < 0xE0:
			if i+1 >= len(b) {
				return "", errors.New("gram_encoding: truncated 2-byte CJK sequence")
			}
			b1 := b[i+1]
			if b1 == 0 {
				return "", errors.New("gram_encoding: invalid NUL low byte in 2-byte CJK sequence")
			}
			r := (rune(b0-0x40) << 8) | rune(b1)
			out = utf8.AppendRune(out, r)
			i += 2
		case (b0 & 0xF0) == 0xE0:
			n := int(b0 & 0x0F)
			if i+1+n > len(b) {
				return "", errors.New("gram_encoding: truncated escape sequence")
			}
			switch n {
			case 0:
				out = append(out, 0)
			case 1:
				b1 := b[i+1]
				if b1 < 0x80 || b1 >= 0xE0 {
					return "", fmt.Errorf("gram_encoding: invalid 0xE1 payload byte 0x%02x", b1)
				}
				r := rune(b1-0x40) << 8
				out = utf8.AppendRune(out, r)
			default:
				if n > 5 {
					return "", fmt.Errorf("gram_encoding: unsupported varint length %d", n)
				}
				var acc uint64
				for j := 0; j < n; j++ {
					p := b[i+1+j]
					if (p & 0x80) == 0 {
						return "", fmt.Errorf("gram_encoding: varint payload byte 0x%02x missing MSB", p)
					}
					acc = (acc << 7) | uint64(p&0x7F)
				}
				if (acc & 0x7) != 0 {
					return "", errors.New("gram_encoding: non-zero trailing alignment bits in varint")
				}
				u := acc >> 3
				if u > utf8.MaxRune || !utf8.ValidRune(rune(u)) {
					return "", fmt.Errorf("gram_encoding: invalid unicode scalar U+%X", u)
				}
				out = utf8.AppendRune(out, rune(u))
			}
			i += 1 + n
		default:
			return "", fmt.Errorf("gram_encoding: invalid lead byte 0x%02x", b0)
		}
	}
	return string(out), nil
}

func dartsOffset(u uint32) uint32 {
	return (u >> 10) << ((u & (1 << 9)) >> 6)
}

func dartsHasLeaf(u uint32) bool {
	return ((u >> 8) & 1) != 0
}

func dartsLabel(u uint32) uint32 {
	return u & ((1 << 31) | 0xFF)
}

func dartsLeafValue(u uint32) int32 {
	return int32(u & 0x7FFFFFFF)
}

// wanxiangGram is a pure-Go zero-copy reader over a Rime::Grammar/1.0
// Darts-clone Double-Array Trie (.gram) binary buffer.
type wanxiangGram struct {
	checksum uint32
	daSize   uint32
	units    []byte // daSize * 4 little-endian bytes
}

func openWanxiangGram(data []byte) (*wanxiangGram, error) {
	if len(data) < wanxiangGramHeaderBytes {
		return nil, fmt.Errorf("wanxiang gram too small: %d bytes", len(data))
	}
	if !bytes.HasPrefix(data[:32], []byte(wanxiangGramFormatPrefix)) {
		return nil, fmt.Errorf("wanxiang gram invalid format header %q", bytes.TrimRight(data[:32], "\x00"))
	}
	checksum := binary.LittleEndian.Uint32(data[32:36])
	daSize := binary.LittleEndian.Uint32(data[36:40])
	daRel := int32(binary.LittleEndian.Uint32(data[40:44]))
	daOff := int64(40) + int64(daRel)
	if daSize == 0 || daOff < wanxiangGramHeaderBytes || daOff%4 != 0 {
		return nil, fmt.Errorf("wanxiang gram invalid double-array header: size=%d rel=%d", daSize, daRel)
	}
	expectedBytes := daOff + int64(daSize)*4
	if expectedBytes != int64(len(data)) {
		return nil, fmt.Errorf("wanxiang gram size mismatch: header expects %d bytes, got %d", expectedBytes, len(data))
	}
	g := &wanxiangGram{
		checksum: checksum,
		daSize:   daSize,
		units:    data[daOff:],
	}
	root := g.unit(0)
	if dartsLabel(root) != 0 || dartsHasLeaf(root) || dartsOffset(root) == 0 {
		return nil, fmt.Errorf("wanxiang gram invalid darts root unit 0x%08x", root)
	}
	return g, nil
}

func (g *wanxiangGram) unit(idx uint32) uint32 {
	off := uint64(idx) * 4
	return binary.LittleEndian.Uint32(g.units[off : off+4])
}

// Lookup looks up an exact UTF-8 string in the .gram trie, returning score = raw / 10000.0.
func (g *wanxiangGram) Lookup(text string) (float64, bool) {
	if g == nil || text == "" {
		return 0, false
	}
	var stackBuf [64]byte
	key := appendEncodedGram(stackBuf[:0], text)
	return g.lookupEncoded(key)
}

func appendEncodedGram(out []byte, text string) []byte {
	for _, r := range text {
		u := uint32(r)
		if u < 0x80 {
			if u == 0 {
				out = append(out, 0xE0)
			} else {
				out = append(out, byte(u))
			}
		} else if u >= 0x4000 && u < 0xA000 {
			if (u & 0xFF) == 0 {
				out = append(out, 0xE1, byte((u>>8)+0x40))
			} else {
				out = append(out, byte((u>>8)+0x40), byte(u&0xFF))
			}
		} else {
			bits := 32
			for bits > 0 && (u&0xFE000000) == 0 {
				bits -= 7
				u <<= 7
			}
			n := (bits + 6) / 7
			out = append(out, byte(0xE0|n))
			for n > 0 {
				n--
				out = append(out, byte(((u>>25)&0x7F)|0x80))
				u <<= 7
			}
		}
	}
	return out
}

func (g *wanxiangGram) lookupEncoded(key []byte) (float64, bool) {
	nodePos := uint32(0)
	u := g.unit(nodePos)
	for _, b := range key {
		nodePos ^= dartsOffset(u) ^ uint32(b)
		if nodePos >= g.daSize {
			return 0, false
		}
		u = g.unit(nodePos)
		if dartsLabel(u) != uint32(b) {
			return 0, false
		}
	}
	if !dartsHasLeaf(u) {
		return 0, false
	}
	leafPos := nodePos ^ dartsOffset(u)
	if leafPos >= g.daSize {
		return 0, false
	}
	return float64(dartsLeafValue(g.unit(leafPos))) / wanxiangGramValueScale, true
}

// ForEach visits every entry in the .gram trie in deterministic lexicographic
// encoded-byte order. Returning false from fn stops enumeration early.
func (g *wanxiangGram) ForEach(fn func(text string, score float64) bool) error {
	if g == nil {
		return nil
	}
	return g.forEachFrom(0, nil, fn)
}

// ForEachPrefix visits every entry starting with prefix in deterministic order.
func (g *wanxiangGram) ForEachPrefix(prefix string, fn func(text string, score float64) bool) error {
	if g == nil {
		return nil
	}
	key := EncodeGram(prefix)
	nodePos := uint32(0)
	u := g.unit(nodePos)
	for _, b := range key {
		nodePos ^= dartsOffset(u) ^ uint32(b)
		if nodePos >= g.daSize {
			return nil
		}
		u = g.unit(nodePos)
		if dartsLabel(u) != uint32(b) {
			return nil
		}
	}
	return g.forEachFrom(nodePos, key, fn)
}

func (g *wanxiangGram) forEachFrom(startNode uint32, prefix []byte, fn func(text string, score float64) bool) error {
	buf := append([]byte(nil), prefix...)
	var stop bool
	var walkErr error
	var dfs func(nodePos uint32, u uint32)
	dfs = func(nodePos uint32, u uint32) {
		if stop || walkErr != nil {
			return
		}
		if len(buf) > 0 && dartsHasLeaf(u) {
			leafPos := nodePos ^ dartsOffset(u)
			if leafPos < g.daSize {
				text, err := DecodeGram(buf)
				if err != nil {
					walkErr = err
					return
				}
				score := float64(dartsLeafValue(g.unit(leafPos))) / wanxiangGramValueScale
				if !fn(text, score) {
					stop = true
					return
				}
			}
		}
		base := nodePos ^ dartsOffset(u)
		for b := uint32(1); b <= 255; b++ {
			next := base ^ b
			if next >= g.daSize {
				continue
			}
			nu := g.unit(next)
			if dartsLabel(nu) != b {
				continue
			}
			buf = append(buf, byte(b))
			dfs(next, nu)
			buf = buf[:len(buf)-1]
			if stop || walkErr != nil {
				return
			}
		}
	}
	dfs(startNode, g.unit(startNode))
	return walkErr
}

// loadWanxiangGramLock reads third_party/wanxiang-gram/lock.json.
func loadWanxiangGramLock() (url, expectedSHA string, expectedBytes int64, err error) {
	raw, err := os.ReadFile(filepath.Join(wanxiangGramDir, "lock.json"))
	if err != nil {
		return "", "", 0, err
	}
	var lock wanxiangGramLock
	if err := json.Unmarshal(raw, &lock); err != nil {
		return "", "", 0, err
	}
	f, ok := lock.Files["gram"]
	if !ok || f.URL == "" || len(f.SHA256) != 64 {
		return "", "", 0, errors.New("wanxiang-gram/lock.json missing gram entry")
	}
	return f.URL, f.SHA256, f.Bytes, nil
}

func fileSHA256(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// fetchWanxiangGram ensures wanxiang-lts-zh-hans.gram is present in cache (using
// resumable HTTP Range download if missing) and verifies its pinned SHA-256.
// When explicitPath != "", it reads that file directly without network access.
func fetchWanxiangGram(cache, explicitPath string) (string, error) {
	if explicitPath != "" {
		if _, err := os.Stat(explicitPath); err != nil {
			return "", err
		}
		return explicitPath, nil
	}
	url, wantSHA, wantBytes, err := loadWanxiangGramLock()
	if err != nil {
		return "", err
	}
	name := filepath.Base(url)
	target := filepath.Join(cache, name)
	if sha, size, err := fileSHA256(target); err == nil {
		if sha == wantSHA && (wantBytes == 0 || size == wantBytes) {
			return target, nil
		}
		return "", fmt.Errorf("%s: unexpected SHA-256 %s (size=%d), want %s (size=%d)", target, sha, size, wantSHA, wantBytes)
	} else if !os.IsNotExist(err) {
		return "", err
	}

	if err := os.MkdirAll(cache, 0o755); err != nil {
		return "", err
	}
	partPath := target + ".part"
	var offset int64
	if st, err := os.Stat(partPath); err == nil && st.Mode().IsRegular() {
		offset = st.Size()
		if wantBytes > 0 && offset > wantBytes {
			offset = 0
			_ = os.Remove(partPath)
		}
	}

	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	client := http.Client{Timeout: 30 * time.Minute}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()

	flags := os.O_CREATE | os.O_WRONLY
	switch res.StatusCode {
	case http.StatusPartialContent:
		flags |= os.O_APPEND
	case http.StatusOK:
		offset = 0
		flags |= os.O_TRUNC
	default:
		return "", fmt.Errorf("%s: HTTP %s", name, res.Status)
	}

	outFile, err := os.OpenFile(partPath, flags, 0o644)
	if err != nil {
		return "", err
	}
	maxRead := int64(512 << 20)
	if wantBytes > 0 {
		maxRead = wantBytes - offset + 1
	}
	_, copyErr := io.Copy(outFile, io.LimitReader(res.Body, maxRead))
	syncErr := outFile.Sync()
	closeErr := outFile.Close()
	if err := errors.Join(copyErr, syncErr, closeErr); err != nil {
		return "", err
	}

	sha, size, err := fileSHA256(partPath)
	if err != nil {
		return "", err
	}
	if sha != wantSHA || (wantBytes > 0 && size != wantBytes) {
		_ = os.Remove(partPath)
		return "", fmt.Errorf("%s: downloaded SHA-256 %s (size=%d), want %s (size=%d)", name, sha, size, wantSHA, wantBytes)
	}
	if err := os.Rename(partPath, target); err != nil {
		return "", err
	}
	return target, nil
}

// --- Statistical Affine Calibration & Distillation ---

type affineFit struct {
	a, b   float64
	n      int
	median float64
	q1     float64
	q3     float64
}

func (f affineFit) predict(x float64) float64 {
	return f.a*x + f.b
}

type xySample struct {
	x, y float64
}

// jointAffineFit fits joint log10 probability:
//
//	log10 P(w1, w2) = a * gramScore + b      (for bigrams)
//	log10 P(w1, w2, w3) = a * gramScore + b  (for trigrams)
//
// By the chain rule, conditional probability is then:
//
//	log10 P(w2 | w1) = clamp((a*gramScore + b) - log10 P(w1), -5.5, -0.05)
//	log10 P(w3 | w1, w2) = clamp((a*gramScore + b) - log10 P(w1, w2), -5.5, -0.05)
//
// Empirically achieves r = 0.83..0.91 (RMSE ~0.40 log10) across 2.95M overlapping
// libime-lm & Wanxiang .gram bigrams without ever inflating high-frequency prefixes.
type jointAffineFit struct {
	a, b    float64
	n       int
	medianX float64
	q1X     float64
	q3X     float64
	iqrX    float64
}

func (f jointAffineFit) predictJoint(sc float64) float64 {
	return f.a*sc + f.b
}

func (f jointAffineFit) zScore(sc float64) float64 {
	scale := max(0.25, f.iqrX)
	return (sc - f.medianX) / scale
}

func fitJointAffine(samples []xySample, fallbackY float64) jointAffineFit {
	n := len(samples)
	if n == 0 {
		return jointAffineFit{b: fallbackY}
	}
	af := fitRobustAffine(samples, fallbackY)
	return jointAffineFit{
		a:       af.a,
		b:       af.b,
		n:       af.n,
		medianX: af.median,
		q1X:     af.q1,
		q3X:     af.q3,
		iqrX:    af.q3 - af.q1,
	}
}

func fitRobustAffine(samples []xySample, fallbackY float64) affineFit {
	n := len(samples)
	if n == 0 {
		return affineFit{a: 0, b: fallbackY}
	}
	xs := make([]float64, n)
	ys := make([]float64, n)
	for i, s := range samples {
		xs[i] = s.x
		ys[i] = s.y
	}
	slices.Sort(xs)
	slices.Sort(ys)
	q1x := xs[n/4]
	medX := xs[n/2]
	q3x := xs[(3*n)/4]
	medY := ys[n/2]
	// Only trim extreme 1% lower outliers so high-confidence upper-tail collocations
	// (e.g. len=3 15.6..16.0, len=4 17.8..18.5) contribute fully to calibration.
	loX := xs[n/100]

	var sx, sy, sxx, sxy float64
	var cnt int
	for _, s := range samples {
		if n >= 100 && s.x < loX {
			continue
		}
		sx += s.x
		sy += s.y
		sxx += s.x * s.x
		sxy += s.x * s.y
		cnt++
	}
	if cnt < 2 {
		return affineFit{a: 0, b: medY, n: n, median: medX, q1: q1x, q3: q3x}
	}
	fn := float64(cnt)
	mx := sx / fn
	my := sy / fn
	vx := sxx/fn - mx*mx
	a := 0.0
	if vx > 1e-6 {
		a = (sxy/fn - mx*my) / vx
		if a < 0 {
			a = 0
		}
		if a > 2.0 {
			a = 2.0
		}
	}
	b := my - a*mx
	return affineFit{a: a, b: b, n: cnt, median: medX, q1: q1x, q3: q3x}
}

func clampLog10Prob(v float64) float64 {
	if v < wanxiangProbFloor {
		return wanxiangProbFloor
	}
	if v > wanxiangProbCeil {
		return wanxiangProbCeil
	}
	return v
}

// wanxiangCalibration holds empirically fitted per-length joint->conditional affine maps.
type wanxiangCalibration struct {
	uniFreqFit  affineFit
	uniScoreFit map[int]affineFit
	biFit       map[int]jointAffineFit
	biAllFit    jointAffineFit
	tgFit       map[int]jointAffineFit
	tgAllFit    jointAffineFit
	minLenScore [wanxiangMaxRunes + 1]float64
	biOverlaps  int
	tgOverlaps  int
}

func (c *wanxiangCalibration) getBiFit(totalRunes int) jointAffineFit {
	if fit, ok := c.biFit[totalRunes]; ok && fit.n >= 8 {
		return fit
	}
	return c.biAllFit
}

func (c *wanxiangCalibration) getTgFit(totalRunes int) jointAffineFit {
	if fit, ok := c.tgFit[totalRunes]; ok && fit.n >= 8 {
		return fit
	}
	return c.tgAllFit
}

func (c *wanxiangCalibration) bigramProb(totalRunes int, gramScore, w1Prob float64) (condProb, zScore float64) {
	fit := c.getBiFit(totalRunes)
	jointProb := fit.predictJoint(gramScore)
	condProb = clampLog10Prob(jointProb - w1Prob)
	return condProb, fit.zScore(gramScore)
}

func (c *wanxiangCalibration) trigramProb(totalRunes int, gramScore, w1Prob, bgProb float64) (condProb, zScore float64) {
	fit := c.getTgFit(totalRunes)
	jointProb := fit.predictJoint(gramScore)
	condProb = clampLog10Prob(jointProb - (w1Prob + bgProb))
	return condProb, fit.zScore(gramScore)
}

// wanxiangDistillStats reports summary metrics from Wanxiang .gram distillation.
type wanxiangDistillStats struct {
	ExpandedUnigrams int
	BlendedBigrams   int
	InjectedBigrams  int
	BlendedTrigrams  int
	InjectedTrigrams int
	BiOverlaps       int
	TgOverlaps       int
}

type fusedUniMeta struct {
	id        uint32
	baseFreq  int
	logFreq   float64
	prob      float64
	runeLen   int
	fromLibLM bool
}

type wxBigramCand struct {
	w1, w2    uint32
	gramScore float32
	condProb  float32
	rankScore float32
}

type wxTrigramCand struct {
	w1, w2, w3 uint32
	gramScore  float32
	condProb   float32
	rankScore  float32
}

func packU64(a, b uint32) uint64 {
	return (uint64(a) << 32) | uint64(b)
}

// Generic 1-char structural/modal particles that frequently trail 4-5 char phrases
// in Wanxiang's flat band (e.g. "明天早上吧", "这个借口的") and would inject spurious
// trigram deltas that hijack homophones (e.g. "八点" -> "吧点", "接口" -> "借口").
var trigramTailParticleGuard = map[string]bool{
	"的": true, "了": true, "着": true, "过": true, "地": true, "得": true,
	"吧": true, "啊": true, "呢": true, "吗": true, "呀": true,
	"啦": true, "嘛": true, "哦": true, "哈": true, "呗": true,
}

// distillWanxiangLM fuses Wanxiang .gram modern collocations into libime-lm's
// unigram/bigram/trigram tables with statistical multi-feature OLS calibration,
// GOMAXPROCS parallel Darts-clone traversal, deterministic lexicographic merge,
// and strict byte-budget pruning (<= wanxiangMaxLMBytes = 62 MiB).
func distillWanxiangLM(
	lm *languageModel,
	words []imepack.Word,
	gram *wanxiangGram,
	maxBytes int,
) (imepack.LMInput, wanxiangDistillStats, error) {
	var stats wanxiangDistillStats
	if maxBytes <= 0 || maxBytes > imepack.MaxLM {
		maxBytes = wanxiangMaxLMBytes
	}

	// 1. Index base-zh Han vocabulary with frequencies.
	baseFreq := make(map[string]int, len(words))
	for _, w := range words {
		if han(w.Text) && w.Freq > baseFreq[w.Text] {
			baseFreq[w.Text] = w.Freq
		}
	}

	// 2. Keep 100% of libime-lm ∩ base-zh unigrams.
	lmToUni := make([]int32, len(lm.tokens))
	unigrams := make([]imepack.LMUnigram, 0, wanxiangMaxTotalVocab)
	uniMeta := make(map[string]fusedUniMeta, wanxiangMaxTotalVocab)
	minLibUniProb := -6.0
	var uniFreqSamples []xySample
	uniScoreSamples := map[int][]xySample{}

	for i, tok := range lm.tokens {
		freq, ok := baseFreq[tok]
		if !ok {
			lmToUni[i] = -1
			continue
		}
		var bo float64
		if i < len(lm.unigramBOs) {
			bo = float64(lm.unigramBOs[i])
		}
		prob := float64(lm.unigrams[i])
		if prob < minLibUniProb {
			minLibUniProb = prob
		}
		uid := uint32(len(unigrams))
		lmToUni[i] = int32(uid)
		unigrams = append(unigrams, imepack.LMUnigram{
			Text: tok,
			Prob: prob,
			BO:   bo,
		})
		rc := utf8.RuneCountInString(tok)
		lf := math.Log10(float64(max(1, freq)))
		uniMeta[tok] = fusedUniMeta{
			id:        uid,
			baseFreq:  freq,
			logFreq:   lf,
			prob:      prob,
			runeLen:   rc,
			fromLibLM: true,
		}
		if len(uniFreqSamples) < 120000 {
			uniFreqSamples = append(uniFreqSamples, xySample{x: lf, y: prob})
		}
		if gram != nil && (rc == 2 || rc == 3) && len(uniScoreSamples[rc]) < 60000 {
			if sc, ok := gram.Lookup(tok); ok {
				uniScoreSamples[rc] = append(uniScoreSamples[rc], xySample{x: sc, y: prob})
			}
		}
	}
	if len(unigrams) == 0 {
		return imepack.LMInput{}, stats, fmt.Errorf("no unigrams intersect base-zh vocabulary")
	}

	var unkProb float64
	if lm.hasUnkProb {
		unkProb = float64(lm.unkProb)
	} else {
		unkProb = minLibUniProb
	}

	// 3. Collect all baseline libime-lm bigrams & trigrams (100% preserved).
	libBigrams := make([]imepack.LMBigram, 0, len(lm.bigrams))
	for _, b := range lm.bigrams {
		w1 := lmToUni[b.from]
		w2 := lmToUni[b.to]
		if w1 < 0 || w2 < 0 {
			continue
		}
		libBigrams = append(libBigrams, imepack.LMBigram{
			W1:   uint32(w1),
			W2:   uint32(w2),
			Prob: float64(b.prob),
			BO:   float64(b.bo),
		})
	}
	slices.SortFunc(libBigrams, func(a, b imepack.LMBigram) int {
		return cmp.Or(cmp.Compare(a.W1, b.W1), cmp.Compare(a.W2, b.W2), cmp.Compare(b.Prob, a.Prob), cmp.Compare(b.BO, a.BO))
	})
	if len(libBigrams) > 1 {
		dst := 1
		for i := 1; i < len(libBigrams); i++ {
			if libBigrams[i].W1 == libBigrams[dst-1].W1 && libBigrams[i].W2 == libBigrams[dst-1].W2 {
				continue
			}
			libBigrams[dst] = libBigrams[i]
			dst++
		}
		libBigrams = libBigrams[:dst]
	}

	libBiIndex := make(map[uint64]int, len(libBigrams))
	for i, bg := range libBigrams {
		libBiIndex[packU64(bg.W1, bg.W2)] = i
	}

	libTrigrams := make([]imepack.LMTrigram, 0, len(lm.trigrams))
	for _, t := range lm.trigrams {
		w1 := lmToUni[t.w1]
		w2 := lmToUni[t.w2]
		w3 := lmToUni[t.w3]
		if w1 < 0 || w2 < 0 || w3 < 0 {
			continue
		}
		if _, ok := libBiIndex[packU64(uint32(w1), uint32(w2))]; !ok {
			continue
		}
		libTrigrams = append(libTrigrams, imepack.LMTrigram{
			W1:   uint32(w1),
			W2:   uint32(w2),
			W3:   uint32(w3),
			Prob: float64(t.prob),
		})
	}
	slices.SortFunc(libTrigrams, func(a, b imepack.LMTrigram) int {
		return cmp.Or(cmp.Compare(a.W1, b.W1), cmp.Compare(a.W2, b.W2), cmp.Compare(a.W3, b.W3), cmp.Compare(b.Prob, a.Prob))
	})
	if len(libTrigrams) > 1 {
		dst := 1
		for i := 1; i < len(libTrigrams); i++ {
			if libTrigrams[i].W1 == libTrigrams[dst-1].W1 && libTrigrams[i].W2 == libTrigrams[dst-1].W2 && libTrigrams[i].W3 == libTrigrams[dst-1].W3 {
				continue
			}
			libTrigrams[dst] = libTrigrams[i]
			dst++
		}
		libTrigrams = libTrigrams[:dst]
	}

	if gram == nil {
		return imepack.LMInput{
			ProbScale: imepack.MLM1ProbScale,
			UnkProb:   unkProb,
			Unigrams:  unigrams,
			Bigrams:   libBigrams,
			Trigrams:  libTrigrams,
		}, stats, nil
	}

	// 4. Parallel deterministic empirical calibration against overlapping libime-lm n-grams.
	cal := &wanxiangCalibration{
		uniFreqFit:  fitRobustAffine(uniFreqSamples, -5.5),
		uniScoreFit: make(map[int]affineFit, 4),
		biFit:       make(map[int]jointAffineFit, 8),
		tgFit:       make(map[int]jointAffineFit, 8),
	}
	for rc, ss := range uniScoreSamples {
		cal.uniScoreFit[rc] = fitRobustAffine(ss, -5.8)
	}

	numProcs := max(1, runtime.GOMAXPROCS(0))
	uniRuneLen := make([]int, len(unigrams))
	for i, u := range unigrams {
		uniRuneLen[i] = utf8.RuneCountInString(u.Text)
	}

	// Parallel bigram overlap probing (deterministic shard order 0..numProcs-1).
	type biShard struct {
		overlaps int
		byLen    [wanxiangMaxRunes + 1][]xySample
	}
	biShards := make([]biShard, numProcs)
	var calWG sync.WaitGroup
	perShardCap := max(2048, 200000/numProcs)
	for s := range numProcs {
		lo := (len(libBigrams) * s) / numProcs
		hi := (len(libBigrams) * (s + 1)) / numProcs
		calWG.Add(1)
		go func(shardIdx, lo, hi int) {
			defer calWG.Done()
			sh := &biShards[shardIdx]
			var encBuf [64]byte
			for i := lo; i < hi; i++ {
				bg := libBigrams[i]
				rc := uniRuneLen[bg.W1] + uniRuneLen[bg.W2]
				if rc < 2 || rc > wanxiangMaxRunes {
					continue
				}
				key := appendEncodedGram(encBuf[:0], unigrams[bg.W1].Text)
				key = appendEncodedGram(key, unigrams[bg.W2].Text)
				if sc, ok := gram.lookupEncoded(key); ok {
					sh.overlaps++
					if len(sh.byLen[rc]) < perShardCap {
						sh.byLen[rc] = append(sh.byLen[rc], xySample{
							x: sc,
							y: unigrams[bg.W1].Prob + bg.Prob,
						})
					}
				}
			}
		}(s, lo, hi)
	}
	calWG.Wait()

	var biSamplesAll []xySample
	for rc := 2; rc <= wanxiangMaxRunes; rc++ {
		var combined []xySample
		for s := range numProcs {
			combined = append(combined, biShards[s].byLen[rc]...)
		}
		if len(combined) > 0 {
			cal.biFit[rc] = fitJointAffine(combined, -7.2)
			biSamplesAll = append(biSamplesAll, combined[:min(len(combined), 60000)]...)
		}
	}
	for s := range numProcs {
		cal.biOverlaps += biShards[s].overlaps
	}
	cal.biAllFit = fitJointAffine(biSamplesAll, -7.2)

	// Parallel trigram overlap probing (deterministic shard order 0..numProcs-1).
	type tgShard struct {
		overlaps int
		byLen    [wanxiangMaxRunes + 1][]xySample
	}
	tgShards := make([]tgShard, numProcs)
	perTgShardCap := max(2048, 160000/numProcs)
	for s := range numProcs {
		lo := (len(libTrigrams) * s) / numProcs
		hi := (len(libTrigrams) * (s + 1)) / numProcs
		calWG.Add(1)
		go func(shardIdx, lo, hi int) {
			defer calWG.Done()
			sh := &tgShards[shardIdx]
			var encBuf [96]byte
			for i := lo; i < hi; i++ {
				tg := libTrigrams[i]
				rc := uniRuneLen[tg.W1] + uniRuneLen[tg.W2] + uniRuneLen[tg.W3]
				if rc < 3 || rc > wanxiangMaxRunes {
					continue
				}
				key := appendEncodedGram(encBuf[:0], unigrams[tg.W1].Text)
				key = appendEncodedGram(key, unigrams[tg.W2].Text)
				key = appendEncodedGram(key, unigrams[tg.W3].Text)
				if sc, ok := gram.lookupEncoded(key); ok {
					sh.overlaps++
					if len(sh.byLen[rc]) < perTgShardCap {
						bgIdx := libBiIndex[packU64(tg.W1, tg.W2)]
						sh.byLen[rc] = append(sh.byLen[rc], xySample{
							x: sc,
							y: unigrams[tg.W1].Prob + libBigrams[bgIdx].Prob + tg.Prob,
						})
					}
				}
			}
		}(s, lo, hi)
	}
	calWG.Wait()

	var tgSamplesAll []xySample
	for rc := 3; rc <= wanxiangMaxRunes; rc++ {
		var combined []xySample
		for s := range numProcs {
			combined = append(combined, tgShards[s].byLen[rc]...)
		}
		if len(combined) > 0 {
			cal.tgFit[rc] = fitJointAffine(combined, -9.0)
			tgSamplesAll = append(tgSamplesAll, combined[:min(len(combined), 50000)]...)
		}
	}
	for s := range numProcs {
		cal.tgOverlaps += tgShards[s].overlaps
	}
	cal.tgAllFit = fitJointAffine(tgSamplesAll, -9.0)

	// Data-driven gold-tier thresholds per rune length:
	// - len=3 is bimodal (noise 13.3..13.8, gold tier >= 15.0); keep gold tier (~q3+1.0, ~14.7)
	//   for general splits, while allowing modern/multi-char target words from q1+.
	// - len=4 has 47M entries with noise in bottom 75% (16.21..17.23); overlapping libime
	//   bigrams have q1 ~= 17.15 and median ~= 17.74, so filtering at q1 cleanly discards
	//   35M+ weak 4-char noise spans while keeping all genuine gold collocations (>= 17.15).
	var goldLen3Threshold float64
	if fit3, ok := cal.biFit[3]; ok && fit3.n >= 5000 {
		cal.minLenScore[3] = fit3.q1X - 0.35
		goldLen3Threshold = fit3.q3X + 1.0
	}
	if fit4, ok := cal.biFit[4]; ok && fit4.n >= 5000 {
		cal.minLenScore[4] = fit4.q1X
	}

	stats.BiOverlaps = cal.biOverlaps
	stats.TgOverlaps = cal.tgOverlaps

	// 5. Vocabulary Expansion: admit high-value modern base-zh words present in Wanxiang .gram
	// (up to wanxiangMaxTotalVocab = 140,000).
	if len(unigrams) < wanxiangMaxTotalVocab {
		type expandCand struct {
			text      string
			freq      int
			gramScore float64
			runeLen   int
		}
		var expandCands []expandCand
		for text, freq := range baseFreq {
			if _, exists := uniMeta[text]; exists {
				continue
			}
			rc := utf8.RuneCountInString(text)
			if rc < 2 || rc > 6 {
				continue
			}
			if sc, ok := gram.Lookup(text); ok {
				expandCands = append(expandCands, expandCand{
					text:      text,
					freq:      freq,
					gramScore: sc,
					runeLen:   rc,
				})
			}
		}
		slices.SortFunc(expandCands, func(a, b expandCand) int {
			return cmp.Or(cmp.Compare(b.freq, a.freq), cmp.Compare(b.gramScore, a.gramScore), strings.Compare(a.text, b.text))
		})
		budget := wanxiangMaxTotalVocab - len(unigrams)
		if len(expandCands) > budget {
			expandCands = expandCands[:budget]
		}
		minUniFloor := max(unkProb+0.05, -6.1)
		for _, ec := range expandCands {
			lf := math.Log10(float64(max(1, ec.freq)))
			estProb := cal.uniFreqFit.predict(lf)
			if fit, ok := cal.uniScoreFit[ec.runeLen]; ok && fit.n >= 50 {
				estProb = 0.65*estProb + 0.35*fit.predict(ec.gramScore)
			}
			if estProb < minUniFloor {
				estProb = minUniFloor
			}
			if estProb > -2.5 {
				estProb = -2.5
			}
			uid := uint32(len(unigrams))
			unigrams = append(unigrams, imepack.LMUnigram{
				Text: ec.text,
				Prob: estProb,
				BO:   0, // Promoted to wanxiangExpandedBO (-0.3) once it gets >= 1 child bigram.
			})
			uniMeta[ec.text] = fusedUniMeta{
				id:        uid,
				baseFreq:  ec.freq,
				logFreq:   lf,
				prob:      estProb,
				runeLen:   ec.runeLen,
				fromLibLM: false,
			}
			stats.ExpandedUnigrams++
		}
	}

	// Build a fast trigram existence index over baseline libime-lm trigrams.
	type tgKey struct{ w1, w2, w3 uint32 }
	libTgIndex := make(map[tgKey]int, len(libTrigrams))
	for i, tg := range libTrigrams {
		libTgIndex[tgKey{tg.W1, tg.W2, tg.W3}] = i
	}

	// 6. Parallel deterministic walk of Wanxiang .gram (2..9 BMP Han runes) sharded by
	// root first-byte across runtime.GOMAXPROCS(0) workers, then merged in bucket order.
	type bucketResult struct {
		biBlends  []wxBigramCand
		biInjects []wxBigramCand
		tgBlends  []wxTrigramCand
		tgInjects []wxTrigramCand
	}

	// Root BMP Han lead bytes: 0x8E..0xDF (82 values) + 0xE1 (low-byte==0x00 chars like 一=0x4E00).
	rootBuckets := make([]uint32, 0, 83)
	for b0 := uint32(0x8E); b0 <= 0xDF; b0++ {
		rootBuckets = append(rootBuckets, b0)
	}
	rootBuckets = append(rootBuckets, 0xE1)

	results := make([]bucketResult, len(rootBuckets))
	workers := min(numProcs, len(rootBuckets))

	var nextBucket int32
	var bucketMu sync.Mutex
	var wg sync.WaitGroup
	rootUnit := gram.unit(0)
	rootBase := uint32(0) ^ dartsOffset(rootUnit)

	// Process a single BMP Han span (UTF-8 bytes in utf8Buf[:depth*3], 3 bytes/rune).
	processSpan := func(utf8Buf []byte, depth int, score float64, res *bucketResult) {
		if depth < 2 || depth > wanxiangMaxRunes {
			return
		}
		if score < cal.minLenScore[depth] {
			return
		}

		// For 2-char spans that are already a single 2-char word in base-zh, skip splitting
		// into 1-char+1-char so single-char pairs don't encourage spurious word splits.
		skip2Split := depth == 2 && baseFreq[string(utf8Buf[:6])] > 0

		if !skip2Split {
			var bestW1, bestW2 fusedUniMeta
			bestBiFound := false
			bestBiQual := -1e9
			for k := 1; k < depth; k++ {
				m1, ok1 := uniMeta[string(utf8Buf[:k*3])]
				if !ok1 {
					continue
				}
				m2, ok2 := uniMeta[string(utf8Buf[k*3:depth*3])]
				if !ok2 {
					continue
				}
				qual := m1.logFreq + m2.logFreq
				if m1.runeLen >= 2 {
					qual += 2.2
				}
				if m2.runeLen >= 2 {
					qual += 2.2
				}
				if !m1.fromLibLM || !m2.fromLibLM {
					qual += 0.35
				}
				if !bestBiFound || qual > bestBiQual {
					bestBiFound = true
					bestBiQual = qual
					bestW1 = m1
					bestW2 = m2
				}
			}

			if bestBiFound {
				// Quality guards by span length:
				// - len=3 below gold tier (< ~14.7): skip noisy 2+1 splits like 早上+吧, 真好+是
				//   and 1+2 splits with rare/generic prefixes unless targeting a modern/2-char word.
				// - len=5 flat-score band (22.3327): require multi-char + multi-char (e.g. 微服务+架构,
				//   实在+不知道, 轻薄+笔记本, 手机+输入法) so noisy 1+4 / 4+1 fragments are excluded.
				allowBi := true
				if depth == 3 && goldLen3Threshold > 0 && score < goldLen3Threshold {
					if bestW2.runeLen == 1 || (bestW1.fromLibLM && bestW2.fromLibLM && bestW2.baseFreq > 20000) {
						allowBi = false
					}
				}
				if depth == 5 && (bestW1.runeLen < 2 || bestW2.runeLen < 2) {
					allowBi = false
				}
				if allowBi {
					condProb, z := cal.bigramProb(depth, score, bestW1.prob)
					if bgIdx, exists := libBiIndex[packU64(bestW1.id, bestW2.id)]; exists {
						if condProb > libBigrams[bgIdx].Prob+wanxiangBlendMinDelta {
							res.biBlends = append(res.biBlends, wxBigramCand{
								w1:        bestW1.id,
								w2:        bestW2.id,
								gramScore: float32(score),
								condProb:  float32(condProb),
							})
						}
					} else {
						clampedZ := min(3.0, max(-1.5, z))
						rank := 0.70*(bestW1.logFreq+bestW2.logFreq) + 0.85*clampedZ + 0.45*condProb
						if bestW1.runeLen >= 2 && bestW2.runeLen >= 2 {
							rank += 0.60
						} else if bestW1.runeLen == 1 && bestW2.runeLen == 1 {
							rank -= 0.80
						}
						if (!bestW1.fromLibLM || !bestW2.fromLibLM) && min(bestW1.baseFreq, bestW2.baseFreq) >= 500 {
							rank += 0.45
						}
						res.biInjects = append(res.biInjects, wxBigramCand{
							w1:        bestW1.id,
							w2:        bestW2.id,
							gramScore: float32(score),
							condProb:  float32(condProb),
							rankScore: float32(rank),
						})
					}
				}
			}
		}

		// Best 3-word split (w1, w2, w3) when depth >= 3.
		// Reject sub-word fragments where w1+w2 or w2+w3 is already a single word in base-zh.
		if depth >= 3 {
			var bestT1, bestT2, bestT3 fusedUniMeta
			bestTgFound := false
			bestTgQual := -1e9
			for k1 := 1; k1 < depth-1; k1++ {
				m1, ok1 := uniMeta[string(utf8Buf[:k1*3])]
				if !ok1 {
					continue
				}
				for k2 := k1 + 1; k2 < depth; k2++ {
					if _, isWord12 := baseFreq[string(utf8Buf[:k2*3])]; isWord12 {
						continue
					}
					if _, isWord23 := baseFreq[string(utf8Buf[k1*3:depth*3])]; isWord23 {
						continue
					}
					m2, ok2 := uniMeta[string(utf8Buf[k1*3:k2*3])]
					if !ok2 {
						continue
					}
					m3, ok3 := uniMeta[string(utf8Buf[k2*3:depth*3])]
					if !ok3 {
						continue
					}
					if depth > 3 && m1.runeLen == 1 && m2.runeLen == 1 && m3.runeLen == 1 {
						continue
					}
					qual := m1.logFreq + m2.logFreq + m3.logFreq
					if m1.runeLen >= 2 {
						qual += 2.0
					}
					if m2.runeLen >= 2 {
						qual += 2.0
					}
					if m3.runeLen >= 2 {
						qual += 2.0
					}
					if !bestTgFound || qual > bestTgQual {
						bestTgFound = true
						bestTgQual = qual
						bestT1 = m1
						bestT2 = m2
						bestT3 = m3
					}
				}
			}
			if bestTgFound {
				// Guard against injecting generic 1-char particle tails (的/了/吧/啊/呢/吗/...)
				// from long/flat spans that could hijack homophones (e.g. 八点 -> 吧点, 接口 -> 借口).
				if depth >= 4 && bestT3.runeLen == 1 && trigramTailParticleGuard[unigrams[bestT3.id].Text] {
					return
				}
				var bgProb float64
				if bgIdx, hasBi := libBiIndex[packU64(bestT1.id, bestT2.id)]; hasBi {
					bgProb = libBigrams[bgIdx].Prob
				} else {
					p12, ok12 := gram.Lookup(string(utf8Buf[:(bestT1.runeLen+bestT2.runeLen)*3]))
					if !ok12 {
						return
					}
					bgProb, _ = cal.bigramProb(bestT1.runeLen+bestT2.runeLen, p12, bestT1.prob)
				}
				condProb, z := cal.trigramProb(depth, score, bestT1.prob, bgProb)
				if tgIdx, exists := libTgIndex[tgKey{bestT1.id, bestT2.id, bestT3.id}]; exists {
					if condProb > libTrigrams[tgIdx].Prob+wanxiangBlendMinDelta {
						res.tgBlends = append(res.tgBlends, wxTrigramCand{
							w1:        bestT1.id,
							w2:        bestT2.id,
							w3:        bestT3.id,
							gramScore: float32(score),
							condProb:  float32(condProb),
						})
					}
				} else {
					clampedZ := min(3.0, max(-1.5, z))
					rank := 0.50*(bestT1.logFreq+bestT2.logFreq+bestT3.logFreq) + 0.75*clampedZ + 0.50*condProb
					if (!bestT1.fromLibLM || !bestT2.fromLibLM || !bestT3.fromLibLM) && min(bestT1.baseFreq, min(bestT2.baseFreq, bestT3.baseFreq)) >= 500 {
						rank += 0.40
					}
					if _, hasLibBi := libBiIndex[packU64(bestT1.id, bestT2.id)]; hasLibBi {
						rank += 0.40
					}
					res.tgInjects = append(res.tgInjects, wxTrigramCand{
						w1:        bestT1.id,
						w2:        bestT2.id,
						w3:        bestT3.id,
						gramScore: float32(score),
						condProb:  float32(condProb),
						rankScore: float32(rank),
					})
				}
			}
		}
	}

	workerFn := func() {
		defer wg.Done()
		var utf8Buf [wanxiangMaxRunes * 3]byte
		var dfs func(nodePos uint32, u uint32, depth int, res *bucketResult)
		dfs = func(nodePos uint32, u uint32, depth int, res *bucketResult) {
			if depth >= 2 && dartsHasLeaf(u) {
				leafPos := nodePos ^ dartsOffset(u)
				if leafPos < gram.daSize {
					sc := float64(dartsLeafValue(gram.unit(leafPos))) / wanxiangGramValueScale
					processSpan(utf8Buf[:], depth, sc, res)
				}
			}
			if depth >= wanxiangMaxRunes {
				return
			}
			base := nodePos ^ dartsOffset(u)
			off := depth * 3
			// Standard 2-byte BMP Han (0x4E00..0x9FFF with low byte 0x01..0xFF).
			for b0 := uint32(0x8E); b0 <= 0xDF; b0++ {
				pos1 := base ^ b0
				if pos1 >= gram.daSize {
					continue
				}
				u1 := gram.unit(pos1)
				if dartsLabel(u1) != b0 {
					continue
				}
				base1 := pos1 ^ dartsOffset(u1)
				hi := rune(b0-0x40) << 8
				for b1 := uint32(0x01); b1 <= 0xFF; b1++ {
					pos2 := base1 ^ b1
					if pos2 >= gram.daSize {
						continue
					}
					u2 := gram.unit(pos2)
					if dartsLabel(u2) != b1 {
						continue
					}
					r := hi | rune(b1)
					utf8Buf[off] = byte(0xE0 | (r >> 12))
					utf8Buf[off+1] = byte(0x80 | ((r >> 6) & 0x3F))
					utf8Buf[off+2] = byte(0x80 | (r & 0x3F))
					dfs(pos2, u2, depth+1, res)
				}
			}
			// Escaped BMP Han with low byte 0x00 (e.g., 一 = U+4E00).
			pos1 := base ^ 0xE1
			if pos1 < gram.daSize {
				u1 := gram.unit(pos1)
				if dartsLabel(u1) == 0xE1 {
					base1 := pos1 ^ dartsOffset(u1)
					for b1 := uint32(0x8E); b1 <= 0xDF; b1++ {
						pos2 := base1 ^ b1
						if pos2 >= gram.daSize {
							continue
						}
						u2 := gram.unit(pos2)
						if dartsLabel(u2) != b1 {
							continue
						}
						r := rune(b1-0x40) << 8
						utf8Buf[off] = byte(0xE0 | (r >> 12))
						utf8Buf[off+1] = byte(0x80 | ((r >> 6) & 0x3F))
						utf8Buf[off+2] = byte(0x80 | (r & 0x3F))
						dfs(pos2, u2, depth+1, res)
					}
				}
			}
		}

		for {
			bucketMu.Lock()
			idx := int(nextBucket)
			nextBucket++
			bucketMu.Unlock()
			if idx >= len(rootBuckets) {
				return
			}
			b0 := rootBuckets[idx]
			res := &results[idx]
			pos1 := rootBase ^ b0
			if pos1 >= gram.daSize {
				continue
			}
			u1 := gram.unit(pos1)
			if dartsLabel(u1) != b0 {
				continue
			}
			base1 := pos1 ^ dartsOffset(u1)
			if b0 == 0xE1 {
				for b1 := uint32(0x8E); b1 <= 0xDF; b1++ {
					pos2 := base1 ^ b1
					if pos2 >= gram.daSize {
						continue
					}
					u2 := gram.unit(pos2)
					if dartsLabel(u2) != b1 {
						continue
					}
					r := rune(b1-0x40) << 8
					utf8Buf[0] = byte(0xE0 | (r >> 12))
					utf8Buf[1] = byte(0x80 | ((r >> 6) & 0x3F))
					utf8Buf[2] = byte(0x80 | (r & 0x3F))
					dfs(pos2, u2, 1, res)
				}
			} else {
				hi := rune(b0-0x40) << 8
				for b1 := uint32(0x01); b1 <= 0xFF; b1++ {
					pos2 := base1 ^ b1
					if pos2 >= gram.daSize {
						continue
					}
					u2 := gram.unit(pos2)
					if dartsLabel(u2) != b1 {
						continue
					}
					r := hi | rune(b1)
					utf8Buf[0] = byte(0xE0 | (r >> 12))
					utf8Buf[1] = byte(0x80 | ((r >> 6) & 0x3F))
					utf8Buf[2] = byte(0x80 | (r & 0x3F))
					dfs(pos2, u2, 1, res)
				}
			}
		}
	}

	wg.Add(workers)
	for range workers {
		go workerFn()
	}
	wg.Wait()

	// 7. Apply gentle upward blending for overlapping libime-lm bigrams & trigrams
	// in deterministic bucket order (classic libime NEVER regresses).
	blendedBiSeen := make(map[int]float64)
	for i := range results {
		for _, c := range results[i].biBlends {
			bgIdx := libBiIndex[packU64(c.w1, c.w2)]
			if prev, ok := blendedBiSeen[bgIdx]; !ok || float64(c.condProb) > prev {
				blendedBiSeen[bgIdx] = float64(c.condProb)
			}
		}
	}
	for bgIdx, wxProb := range blendedBiSeen {
		orig := libBigrams[bgIdx].Prob
		if wxProb > orig+wanxiangBlendMinDelta {
			blended := (1.0-wanxiangBlendWeight)*orig + wanxiangBlendWeight*wxProb
			blended = min(blended, orig+wanxiangBlendMaxLift)
			blended = min(blended, wanxiangProbCeil)
			if blended > orig {
				libBigrams[bgIdx].Prob = blended
				stats.BlendedBigrams++
			}
		}
	}

	blendedTgSeen := make(map[int]float64)
	for i := range results {
		for _, c := range results[i].tgBlends {
			tgIdx := libTgIndex[tgKey{c.w1, c.w2, c.w3}]
			if prev, ok := blendedTgSeen[tgIdx]; !ok || float64(c.condProb) > prev {
				blendedTgSeen[tgIdx] = float64(c.condProb)
			}
		}
	}
	for tgIdx, wxProb := range blendedTgSeen {
		orig := libTrigrams[tgIdx].Prob
		if wxProb > orig+wanxiangBlendMinDelta {
			blended := (1.0-wanxiangBlendWeight)*orig + wanxiangBlendWeight*wxProb
			blended = min(blended, orig+wanxiangBlendMaxLift)
			blended = min(blended, wanxiangProbCeil)
			if blended > orig {
				libTrigrams[tgIdx].Prob = blended
				stats.BlendedTrigrams++
			}
		}
	}

	// 8. Deduplicate injected bigrams and trigrams deterministically across buckets.
	var biInjects []wxBigramCand
	var tgInjects []wxTrigramCand
	for i := range results {
		biInjects = append(biInjects, results[i].biInjects...)
		tgInjects = append(tgInjects, results[i].tgInjects...)
	}

	if len(biInjects) > 1 {
		slices.SortFunc(biInjects, func(a, b wxBigramCand) int {
			return cmp.Or(cmp.Compare(a.w1, b.w1), cmp.Compare(a.w2, b.w2), cmp.Compare(b.condProb, a.condProb), cmp.Compare(b.rankScore, a.rankScore))
		})
		dst := 1
		for i := 1; i < len(biInjects); i++ {
			if biInjects[i].w1 == biInjects[dst-1].w1 && biInjects[i].w2 == biInjects[dst-1].w2 {
				continue
			}
			biInjects[dst] = biInjects[i]
			dst++
		}
		biInjects = biInjects[:dst]
	}
	if len(tgInjects) > 1 {
		slices.SortFunc(tgInjects, func(a, b wxTrigramCand) int {
			return cmp.Or(cmp.Compare(a.w1, b.w1), cmp.Compare(a.w2, b.w2), cmp.Compare(a.w3, b.w3), cmp.Compare(b.condProb, a.condProb), cmp.Compare(b.rankScore, a.rankScore))
		})
		dst := 1
		for i := 1; i < len(tgInjects); i++ {
			if tgInjects[i].w1 == tgInjects[dst-1].w1 && tgInjects[i].w2 == tgInjects[dst-1].w2 && tgInjects[i].w3 == tgInjects[dst-1].w3 {
				continue
			}
			tgInjects[dst] = tgInjects[i]
			dst++
		}
		tgInjects = tgInjects[:dst]
	}

	// 9. Exact size-cap budgeting (<= maxBytes = 62 MiB).
	// Keep 100% of libime-lm unigrams, bigrams, and trigrams; fill remaining bytes
	// with top-ranked Wanxiang modern bigrams (~75%) and trigrams (~25%).
	var poolRaw uint64
	for _, u := range unigrams {
		poolRaw += uint64(len(u.Text))
	}
	poolBytes := (poolRaw + 3) &^ 3

	existingParents := make(map[uint64]bool, len(libBigrams)/4)
	for _, bg := range libBigrams {
		if imepack.QuantizeLMProb(bg.BO) != 0 {
			existingParents[packU64(bg.W1, bg.W2)] = true
		}
	}
	for _, tg := range libTrigrams {
		existingParents[packU64(tg.W1, tg.W2)] = true
	}

	baseBytes := uint64(imepack.MLM1Header) +
		uint64(len(unigrams)+1)*16 +
		poolBytes +
		uint64(len(libBigrams))*4 + ((uint64(len(libBigrams))*2 + 3) &^ 3) +
		uint64(len(existingParents))*4 + uint64(len(existingParents)+1)*4 + ((uint64(len(existingParents))*2 + 3) &^ 3) +
		uint64(len(libTrigrams))*4 + ((uint64(len(libTrigrams))*2 + 3) &^ 3)

	margin := min(int64(4096), int64(maxBytes)/256+64)
	var remainBytes int64
	if int64(maxBytes) > int64(baseBytes)+margin {
		remainBytes = int64(maxBytes) - int64(baseBytes) - margin
	}

	// Sort injected candidates by descending rankScore, deterministic tie-breaking.
	slices.SortFunc(biInjects, func(a, b wxBigramCand) int {
		return cmp.Or(cmp.Compare(b.rankScore, a.rankScore), cmp.Compare(b.condProb, a.condProb), cmp.Compare(a.w1, b.w1), cmp.Compare(a.w2, b.w2))
	})
	slices.SortFunc(tgInjects, func(a, b wxTrigramCand) int {
		return cmp.Or(cmp.Compare(b.rankScore, a.rankScore), cmp.Compare(b.condProb, a.condProb), cmp.Compare(a.w1, b.w1), cmp.Compare(a.w2, b.w2), cmp.Compare(a.w3, b.w3))
	})

	maxBgBudget := (remainBytes * 3) / 4
	maxTgBudget := remainBytes - maxBgBudget

	maxNewBigrams := int(maxBgBudget / 6)
	if capBg := imepack.MaxLMBigrams - len(libBigrams); maxNewBigrams > capBg {
		maxNewBigrams = max(0, capBg)
	}
	if maxNewBigrams > len(biInjects) {
		unused := maxBgBudget - int64(len(biInjects))*6
		maxTgBudget += unused
		maxNewBigrams = len(biInjects)
	}

	selectedBi := make(map[uint64]int, maxNewBigrams)
	finalBigrams := make([]imepack.LMBigram, len(libBigrams), len(libBigrams)+maxNewBigrams)
	copy(finalBigrams, libBigrams)
	for i := 0; i < maxNewBigrams; i++ {
		c := biInjects[i]
		key := packU64(c.w1, c.w2)
		selectedBi[key] = len(finalBigrams)
		finalBigrams = append(finalBigrams, imepack.LMBigram{
			W1:   c.w1,
			W2:   c.w2,
			Prob: float64(c.condProb),
			BO:   0,
		})
	}
	stats.InjectedBigrams = maxNewBigrams

	finalTrigrams := make([]imepack.LMTrigram, len(libTrigrams), len(libTrigrams)+min(len(tgInjects), int(maxTgBudget/6)))
	copy(finalTrigrams, libTrigrams)
	usedTgBytes := int64(0)
	for _, c := range tgInjects {
		if len(finalTrigrams) >= imepack.MaxLMTrigrams {
			break
		}
		pKey := packU64(c.w1, c.w2)
		_, inLib := libBiIndex[pKey]
		selIdx, inSel := selectedBi[pKey]
		if !inLib && !inSel {
			continue
		}
		cost := int64(6)
		if !existingParents[pKey] {
			cost += 10
		}
		if usedTgBytes+cost > maxTgBudget {
			continue
		}
		usedTgBytes += cost
		if !existingParents[pKey] {
			existingParents[pKey] = true
			if inSel && finalBigrams[selIdx].BO == 0 {
				finalBigrams[selIdx].BO = wanxiangExpandedBO
			}
		}
		finalTrigrams = append(finalTrigrams, imepack.LMTrigram{
			W1:   c.w1,
			W2:   c.w2,
			W3:   c.w3,
			Prob: float64(c.condProb),
		})
		stats.InjectedTrigrams++
	}

	leftover := maxTgBudget - usedTgBytes
	if leftover >= 6 && maxNewBigrams < len(biInjects) && len(finalBigrams) < imepack.MaxLMBigrams {
		extra := min(int(leftover/6), len(biInjects)-maxNewBigrams, imepack.MaxLMBigrams-len(finalBigrams))
		for i := maxNewBigrams; i < maxNewBigrams+extra; i++ {
			c := biInjects[i]
			finalBigrams = append(finalBigrams, imepack.LMBigram{
				W1:   c.w1,
				W2:   c.w2,
				Prob: float64(c.condProb),
				BO:   0,
			})
		}
		stats.InjectedBigrams += extra
	}

	hasChild := make([]bool, len(unigrams))
	for _, bg := range finalBigrams {
		hasChild[bg.W1] = true
	}
	for i := range unigrams {
		if hasChild[i] && unigrams[i].BO == 0 {
			if m, ok := uniMeta[unigrams[i].Text]; ok && !m.fromLibLM {
				unigrams[i].BO = wanxiangExpandedBO
			}
		}
	}

	return imepack.LMInput{
		ProbScale: imepack.MLM1ProbScale,
		UnkProb:   unkProb,
		Unigrams:  unigrams,
		Bigrams:   finalBigrams,
		Trigrams:  finalTrigrams,
	}, stats, nil
}
