package audio

import (
	"math"
	"testing"
	"time"
)

func synthSpeechTrack(rate int, durationSec float64, speechAmp, noiseAmp float64, clip bool) []float32 {
	total := int(float64(rate) * durationSec)
	out := make([]float32, total)
	for i := range out {
		t := float64(i) / float64(rate)
		// Deterministic pseudo-noise.
		noise := noiseAmp * math.Sin(2*math.Pi*1731*t+float64(i%7))
		// Active speech occupies middle 60% of the track.
		sig := 0.0
		if t >= durationSec*0.2 && t <= durationSec*0.8 {
			sig = speechAmp * (0.7*math.Sin(2*math.Pi*220*t) + 0.3*math.Sin(2*math.Pi*660*t))
		}
		v := sig + noise
		if clip {
			if v > 1 {
				v = 1
			} else if v < -1 {
				v = -1
			}
		}
		out[i] = float32(v)
	}
	return out
}

func TestScoreTrackPrefersCleanerHigherSNRSource(t *testing.T) {
	cleanClose := synthSpeechTrack(16000, 1.5, 0.22, 0.002, false)
	noisyFar := synthSpeechTrack(16000, 1.5, 0.04, 0.018, false)
	silent := synthSpeechTrack(16000, 1.5, 0.0, 0.001, false)
	clipped := synthSpeechTrack(16000, 1.5, 2.5, 0.005, true)

	qClean := ScoreTrack(cleanClose, 16000)
	qNoisy := ScoreTrack(noisyFar, 16000)
	qSilent := ScoreTrack(silent, 16000)
	qClipped := ScoreTrack(clipped, 16000)

	if qSilent.Score != 0 {
		t.Fatalf("expected silent track score=0, got %+v", qSilent)
	}
	if qClean.Score <= qNoisy.Score {
		t.Fatalf("expected clean close mic (%.2f, snr=%.1fdB) > noisy far mic (%.2f, snr=%.1fdB)",
			qClean.Score, qClean.SNRdB, qNoisy.Score, qNoisy.SNRdB)
	}
	if qClean.Score <= qClipped.Score {
		t.Fatalf("expected clean mic (%.2f) > heavily clipped mic (%.2f, clip=%.2f)",
			qClean.Score, qClipped.Score, qClipped.ClipRatio)
	}
}

func TestLiveSourceSelectorSwitchesToStrongerMicWithHysteresis(t *testing.T) {
	sel := NewLiveSourceSelector(2)
	now := time.Now()
	quietFrame := synthSpeechTrack(16000, 0.02, 0.02, 0.002, false)
	loudFrame := synthSpeechTrack(16000, 0.02, 0.24, 0.002, false)
	silentFrame := make([]float32, 320)

	// Source 0 starts speaking first.
	if !sel.Observe(0, loudFrame, now) {
		t.Fatal("expected source 0 to become initial active source")
	}
	// Source 1 starts speaking loudly while source 0 drops quiet -> hysteresis delays immediate flip.
	now = now.Add(40 * time.Millisecond)
	sel.Observe(0, quietFrame, now)
	if sel.Observe(1, loudFrame, now) {
		t.Fatal("should not flip before hysteresis window")
	}
	// After 200ms of sustained advantage, source 1 takes over.
	now = now.Add(220 * time.Millisecond)
	sel.Observe(0, quietFrame, now)
	if !sel.Observe(1, loudFrame, now) {
		t.Fatal("expected source 1 to win after hysteresis window")
	}
	// If source 1 goes silent, source 0 recovers immediately when speaking.
	now = now.Add(40 * time.Millisecond)
	sel.Observe(1, silentFrame, now)
	sel.Observe(1, silentFrame, now.Add(20*time.Millisecond))
	sel.Observe(1, silentFrame, now.Add(40*time.Millisecond))
	sel.Observe(1, silentFrame, now.Add(60*time.Millisecond))
	if !sel.Observe(0, loudFrame, now.Add(80*time.Millisecond)) {
		t.Fatal("expected immediate switch back when active source drops silent")
	}
}
