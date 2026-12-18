package audio

import (
	"encoding/binary"
	"math"
	"testing"
)

func synthSine(rate int, freq, amp float64, samples int, dc float64) []float32 {
	out := make([]float32, samples)
	for i := range samples {
		out[i] = float32(dc + amp*math.Sin(2*math.Pi*freq*float64(i)/float64(rate)))
	}
	return out
}

func synthPCM16(rate int, freq, amp float64, samples int, dc float64) []byte {
	out := make([]byte, samples*2)
	for i := range samples {
		v := dc + amp*math.Sin(2*math.Pi*freq*float64(i)/float64(rate))
		s, _ := toPCM16(v * dspFullScale)
		binary.LittleEndian.PutUint16(out[i*2:], uint16(s))
	}
	return out
}

func rmsDBFloat32(samples []float32) float64 {
	if len(samples) == 0 {
		return dspMinDB
	}
	var sum float64
	for _, v := range samples {
		sum += float64(v) * float64(v)
	}
	if sum == 0 {
		return dspMinDB
	}
	return 10 * math.Log10(sum/float64(len(samples)))
}

func TestHighPassResponseAndDCSettle(t *testing.T) {
	hp := NewHighPass(16000, 80)

	// 4th-order Butterworth at 80 Hz:
	// - DC ≈ 0, 50 Hz ≈ -16 dB, 80 Hz ≈ -3 dB, 200+ Hz ≈ 0 dB.
	if g := hp.Response(0); g > 1e-6 {
		t.Fatalf("DC gain = %g, want ~0", g)
	}
	if db := 20 * math.Log10(hp.Response(50)); db > -14 || db < -19 {
		t.Fatalf("50 Hz response = %.2f dB, want ~-16 dB", db)
	}
	if db := 20 * math.Log10(hp.Response(80)); math.Abs(db+3.01) > 0.25 {
		t.Fatalf("80 Hz response = %.2f dB, want ~-3.01 dB", db)
	}
	if db := 20 * math.Log10(hp.Response(200)); math.Abs(db) > 0.15 {
		t.Fatalf("200 Hz response = %.2f dB, want ~0 dB", db)
	}

	// Settling on DC offset prevents startup ringing.
	dcOnly := make([]float32, 1600)
	for i := range dcOnly {
		dcOnly[i] = 0.25
	}
	orig := append([]float32(nil), dcOnly...)
	out := hp.ProcessFloat32(dcOnly)
	for i, v := range out {
		if math.Abs(float64(v)) > 1e-5 {
			t.Fatalf("DC output sample %d = %g, want ~0", i, v)
		}
	}
	for i := range orig {
		if dcOnly[i] != orig[i] {
			t.Fatalf("input mutated at %d", i)
		}
	}
}

func TestDSPParamsGainFor(t *testing.T) {
	p := DefaultDSPParams().Resolved()

	if g := p.GainFor(dspMinDB, -60, -60); g != 0 {
		t.Fatalf("silence gain = %.2f, want 0", g)
	}
	// Quiet speech (-35 dBFS) over clean floor (-70 dBFS) with low peaks (-25 dBFS) -> +12 dB cap.
	if g := p.GainFor(-35, -70, -25); math.Abs(g-12) > 0.01 {
		t.Fatalf("quiet speech gain = %.2f, want 12", g)
	}
	// Noise floor cap: -55 dBFS floor can only be lifted by 5 dB to reach -50 dBFS ceiling.
	if g := p.GainFor(-35, -55, -25); math.Abs(g-5) > 0.01 {
		t.Fatalf("noise-limited gain = %.2f, want 5", g)
	}
	// Peak limit cap: ceiling (-1) + limit (6) - peak (0) = 5 dB.
	if g := p.GainFor(-35, -70, 0); math.Abs(g-5) > 0.01 {
		t.Fatalf("peak-limited gain = %.2f, want 5", g)
	}
	// Speech between TargetDB (-23) and LoudDB (-12) stays untouched.
	if g := p.GainFor(-18, -60, -8); g != 0 {
		t.Fatalf("normal speech gain = %.2f, want 0", g)
	}
	// Loud speech (-4 dBFS) cut toward -12 dBFS, capped at -6 dB.
	if g := p.GainFor(-4, -60, 0); math.Abs(g+6) > 0.01 {
		t.Fatalf("loud speech gain = %.2f, want -6", g)
	}
	// Tiny change under deadband (0.5 dB) stays 0.
	if g := p.GainFor(-23.3, -70, -15); g != 0 {
		t.Fatalf("deadband gain = %.2f, want 0", g)
	}
}

func TestProcessSamplesQuietBoostAndLimiter(t *testing.T) {
	const rate = 16000
	// 1 s quiet speech-like 440 Hz tone at -35 dBFS RMS with syllable pauses,
	// preceded by 0.2 s silence so the VAD separates speech from the noise floor.
	silence := make([]float32, rate/5)
	tone := synthSine(rate, 440, 0.025, rate, 0)
	for i := range tone {
		if (i/3200)%2 == 1 {
			tone[i] *= 0.02
		}
	}
	input := append(silence, tone...)
	inputCopy := append([]float32(nil), input...)

	out, rep := ProcessSamples(input, rate, DefaultDSPParams())
	if !rep.HighPass || !rep.Level {
		t.Fatalf("expected both stages enabled, got %+v", rep)
	}
	if rep.GainDB < 8 || rep.GainDB > 12 {
		t.Fatalf("expected quiet speech boost in [8,12] dB, got %.2f (report=%+v)", rep.GainDB, rep)
	}
	inDB := rmsDBFloat32(tone)
	outDB := rmsDBFloat32(out[len(silence):])
	if outDB-inDB < 7 {
		t.Fatalf("output did not boost enough: in=%.2f dB, out=%.2f dB", inDB, outDB)
	}
	// Input slice must never be modified.
	for i := range input {
		if input[i] != inputCopy[i] {
			t.Fatalf("ProcessSamples mutated input at %d", i)
		}
	}

	// Loud transient spike inside speech must be limited to <= -1 dBFS ceiling.
	loud := synthSine(rate, 440, 0.3, rate/2, 0)
	loud[rate/4] = 0.99
	loud[rate/4+1] = -0.99
	limitedOut, limRep := ProcessSamples(loud, rate, DSPParams{TargetDB: -6, MaxGainDB: 12})
	ceil := dbToGain(-1) + 1e-4
	for i, v := range limitedOut {
		if math.Abs(float64(v)) > ceil {
			t.Fatalf("sample %d exceeded -1 dBFS ceiling: %g > %g", i, v, ceil)
		}
	}
	if limRep.Limited == 0 {
		t.Fatalf("expected limiter to engage on full-scale transient (report=%+v)", limRep)
	}

	// Pure silence stays silent with 0 gain.
	silentOut, silentRep := ProcessSamples(make([]float32, rate/2), rate, DefaultDSPParams())
	if silentRep.GainDB != 0 {
		t.Fatalf("silence gain = %.2f, want 0", silentRep.GainDB)
	}
	for i, v := range silentOut {
		if v != 0 {
			t.Fatalf("silent sample %d = %g, want 0", i, v)
		}
	}
}

func TestStreamingDSPProcessorConsistencyAndSilenceHold(t *testing.T) {
	const rate = 16000
	// Build PCM16 with 0.2 s quiet noise, 1 s quiet speech, then 0.5 s silence.
	pcm := make([]byte, 0, rate*2*2)
	pcm = append(pcm, make([]byte, rate/5*2)...)
	pcm = append(pcm, synthPCM16(rate, 440, 0.025, rate, 0.01)...)
	pcm = append(pcm, make([]byte, rate/2*2)...)

	// Process in odd-sized chunks to verify trailing-byte handling & HPF state continuity.
	proc := NewDSPProcessor(rate, DefaultDSPParams())
	var streamed []byte
	chunkSizes := []int{641, 319, 1025, 480, 999}
	ci := 0
	for off := 0; off < len(pcm); {
		sz := min(chunkSizes[ci%len(chunkSizes)], len(pcm)-off)
		ci++
		streamed = append(streamed, proc.ProcessPCM16(pcm[off:off+sz])...)
		off += sz
	}
	if len(streamed) != len(pcm) {
		t.Fatalf("streamed length = %d, want %d", len(streamed), len(pcm))
	}
	rep := proc.Report()
	if rep.MaxGainDB < 5 {
		t.Fatalf("expected streaming leveler to boost quiet speech, got %+v", rep)
	}
	// Gain held during trailing silence should stay close to speech gain (not creeping upward to +12).
	endGain := proc.GainDB()
	if endGain > rep.MaxGainDB+0.01 {
		t.Fatalf("gain crept up during silence: end=%.2f, max=%.2f", endGain, rep.MaxGainDB)
	}
	// All output samples must respect -1 dBFS ceiling.
	ceil := dbToGain(-1) + 2/dspFullScale
	for i := range len(streamed) / 2 {
		v := math.Abs(float64(int16(binary.LittleEndian.Uint16(streamed[i*2:])))) / dspFullScale
		if v > ceil {
			t.Fatalf("streamed sample %d exceeded -1 dBFS ceiling: %.4f > %.4f", i, v, ceil)
		}
	}
}
