package stt

import (
	"encoding/binary"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	pauseWindowMS        = 50 // 50ms energy window
	adaptiveMinThreshold = 0.0003
	adaptiveMaxThreshold = 0.015
	silentGuardP90       = 0.0005
	adaptiveNoiseMult    = 2.5
	adaptiveSpeechRatio  = 0.22
	adaptiveSpeechCap    = 0.50
)

type AdaptiveVAD struct {
	P15       float64
	P90       float64
	Threshold float64
	AllSilent bool
}

func WindowRMSSeries(pcm []byte, sampleRate int) []float64 {
	total := len(pcm) / 2
	if total == 0 {
		return nil
	}
	step := VADWindowSamples(sampleRate)
	nFull := total / step
	if nFull == 0 {
		return []float64{WindowRMS(pcm, 0, total)}
	}
	out := make([]float64, 0, nFull)
	for pos := 0; pos+step <= total; pos += step {
		out = append(out, WindowRMS(pcm, pos, step))
	}
	return out
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if p <= 0 {
		return sorted[0]
	}
	if p >= 1 {
		return sorted[len(sorted)-1]
	}
	idx := int(math.Round(float64(len(sorted)-1) * p))
	idx = max(0, min(len(sorted)-1, idx))
	return sorted[idx]
}

// ComputeAdaptiveVAD derives a session-adaptive silence/pause RMS threshold
// from 50ms window RMS values, protecting both quiet high-SNR microphones and
// high-gain microphones while guarding against pure silence/noise-only audio.
func ComputeAdaptiveVAD(windowRMS []float64) AdaptiveVAD {
	if len(windowRMS) == 0 {
		return AdaptiveVAD{Threshold: adaptiveMinThreshold, AllSilent: true}
	}
	sorted := slices.Clone(windowRMS)
	slices.Sort(sorted)
	p15 := percentile(sorted, 0.15)
	p90 := percentile(sorted, 0.90)
	if p90 < adaptiveMinThreshold || (p90 < silentGuardP90 && p90 < p15*adaptiveNoiseMult) {
		return AdaptiveVAD{
			P15:       p15,
			P90:       p90,
			Threshold: adaptiveMinThreshold,
			AllSilent: true,
		}
	}
	thresh := max(p15*adaptiveNoiseMult, p90*adaptiveSpeechRatio)
	if speechCap := p90 * adaptiveSpeechCap; thresh > speechCap {
		thresh = speechCap
	}
	thresh = max(adaptiveMinThreshold, min(thresh, adaptiveMaxThreshold))
	return AdaptiveVAD{
		P15:       p15,
		P90:       p90,
		Threshold: thresh,
		AllSilent: false,
	}
}

func VADWindowSamples(sampleRate int) int {
	return max(1, sampleRate*pauseWindowMS/1000)
}

func FindPauseCut(pending []byte, sampleRate, lo, hi, pauseMin, window int, vad AdaptiveVAD) (sample int, natural, ok bool) {
	total := len(pending) / 2
	to := min(total, hi)
	if to <= lo {
		return 0, false, false
	}
	if vad.AllSilent {
		if total < hi {
			return 0, false, false
		}
		return QuietestSample(pending, lo, hi, window), false, true
	}
	step := VADWindowSamples(sampleRate)
	thresh := max(vad.Threshold, adaptiveMinThreshold)
	bestStart, bestLen := -1, 0
	runStart := -1
	for pos := lo; pos+step <= to; pos += step {
		if WindowRMS(pending, pos, step) < thresh {
			if runStart < 0 {
				runStart = pos
			}
			runLen := (pos + step) - runStart
			if runLen > bestLen {
				bestStart = runStart
				bestLen = runLen
			}
		} else {
			runStart = -1
		}
	}
	if bestLen >= pauseMin {
		return bestStart + bestLen/2, true, true
	}
	if total < hi {
		return 0, false, false
	}
	return QuietestSample(pending, lo, hi, window), false, true
}

func WindowRMS(pcm []byte, startSample, count int) float64 {
	if count <= 0 || (startSample+count)*2 > len(pcm) {
		return 1.0
	}
	var sum float64
	for i := range count {
		s := float64(int16(binary.LittleEndian.Uint16(pcm[(startSample+i)*2:]))) / 32768.0
		sum += s * s
	}
	return math.Sqrt(sum / float64(count))
}

func IsSilentSegment(pcm []byte, sampleRate int, vad AdaptiveVAD) bool {
	total := len(pcm) / 2
	if total == 0 {
		return true
	}
	if vad.AllSilent {
		return true
	}
	thresh := max(vad.Threshold, adaptiveMinThreshold)
	step := VADWindowSamples(sampleRate)
	for pos := 0; pos < total; pos += step {
		count := min(step, total-pos)
		if WindowRMS(pcm, pos, count) >= thresh {
			return false
		}
	}
	return true
}

func Float32ToPCM16(chunk domain.AudioChunk, outputRate int) []byte {
	if len(chunk.Samples) == 0 {
		return nil
	}
	rate := chunk.Format.SampleRate
	channels := chunk.Format.Channels
	if outputRate <= 0 || rate <= 0 || channels <= 0 || len(chunk.Samples)%channels != 0 {
		return nil
	}
	inFrames := len(chunk.Samples) / channels
	outFrames := int(math.Round(float64(inFrames) * float64(outputRate) / float64(rate)))
	if outFrames <= 0 {
		return nil
	}
	out := make([]byte, outFrames*2)
	for i := range outFrames {
		pos := float64(i) * float64(rate) / float64(outputRate)
		left := min(int(pos), inFrames-1)
		right := min(left+1, inFrames-1)
		f1 := monoFrame(chunk.Samples[left*channels:][:channels])
		f2 := monoFrame(chunk.Samples[right*channels:][:channels])
		sample := f1 + (f2-f1)*(pos-float64(left))
		sample = max(-1.0, min(1.0, sample))
		scale := 32767.0
		if sample < 0 {
			scale = 32768.0
		}
		binary.LittleEndian.PutUint16(out[i*2:], uint16(int16(math.Round(sample*scale))))
	}
	return out
}
func QuietestSample(pcm []byte, from, to, window int) int {
	if to <= from || len(pcm) < 2 {
		return from
	}
	to = min(to, len(pcm)/2)
	window = max(min(window, to-from), 1)
	sample := func(i int) float64 {
		return float64(int16(binary.LittleEndian.Uint16(pcm[i*2:]))) / 32768.0
	}
	var sum float64
	for i := from; i < from+window; i++ {
		s := sample(i)
		sum += s * s
	}
	best, bestAt := sum, 0
	for off := 1; off <= to-from-window; off++ {
		leaving, entering := sample(from+off-1), sample(from+off+window-1)
		sum += entering*entering - leaving*leaving
		if sum < best {
			best, bestAt = sum, off
		}
	}
	return from + bestAt + window/2
}

var unspacedScripts = [][2]rune{
	{0x0E00, 0x0EFF}, {0x1000, 0x109F}, {0x1780, 0x17FF}, {0x2E80, 0x303F},
	{0x3040, 0x30FF}, {0x3400, 0x9FFF}, {0xF900, 0xFAFF}, {0xFF00, 0xFFEF},
	{0x20000, 0x2FA1F},
}

func spacedRune(r rune) bool {
	if r == utf8.RuneError || strings.ContainsRune(" \t\n\r\v\f 　", r) {
		return false
	}
	for _, u := range unspacedScripts {
		if r >= u[0] && r <= u[1] {
			return false
		}
	}
	return true
}

func JoinTranscriptParts(parts []string) string {
	var b strings.Builder
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if b.Len() > 0 {
			last, _ := utf8.DecodeLastRuneInString(b.String())
			first, _ := utf8.DecodeRuneInString(p)
			if spacedRune(last) && spacedRune(first) {
				b.WriteByte(' ')
			}
		}
		b.WriteString(p)
	}
	return b.String()
}

// JoinOverlappingTranscript removes a short repeated boundary after a forced
// audio cut. Natural pauses should use JoinTranscriptParts directly.
func JoinOverlappingTranscript(left, right string) string {
	left, right = strings.TrimSpace(left), strings.TrimSpace(right)
	l, r := []rune(left), []rune(right)
	for n := min(24, len(l), len(r)); n >= 2; n-- {
		start := len(l) - n
		spaced := spacedRune(r[0])
		if spaced && ((start > 0 && wordRune(l[start-1])) || (n < len(r) && wordRune(r[n]))) {
			continue
		}
		if strings.EqualFold(string(l[start:]), string(r[:n])) {
			return JoinTranscriptParts([]string{left, string(r[n:])})
		}
	}
	return JoinTranscriptParts([]string{left, right})
}

func wordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) }
