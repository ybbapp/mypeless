package audio

import (
	"math"
	"slices"
	"time"
)

// TrackQuality summarizes objective acoustic clarity metrics for a mono PCM track.
type TrackQuality struct {
	Score        float64
	SNRdB        float64
	SpeechRMS    float64
	NoiseFloor   float64
	ActiveRatio  float64
	ClipRatio    float64
	ActiveFrames int
	TotalFrames  int
}

// ScoreTrack evaluates a mono float32 audio buffer (values in [-1, 1]) and
// returns objective quality metrics suitable for selecting the clearest
// microphone among simultaneous recordings of the same utterance.
func ScoreTrack(samples []float32, rate int) TrackQuality {
	if len(samples) == 0 {
		return TrackQuality{}
	}
	if rate <= 0 {
		rate = sampleRate
	}
	frameSize := max(1, rate/50) // 20ms frame
	totalFrames := (len(samples) + frameSize - 1) / frameSize
	frameRMS := make([]float64, 0, totalFrames)

	var clipped int
	for start := 0; start < len(samples); start += frameSize {
		end := min(len(samples), start+frameSize)
		var sumSq float64
		for _, v := range samples[start:end] {
			av := math.Abs(float64(v))
			if av >= 0.985 {
				clipped++
			}
			sumSq += av * av
		}
		frameRMS = append(frameRMS, math.Sqrt(sumSq/float64(end-start)))
	}
	if len(frameRMS) == 0 {
		return TrackQuality{}
	}

	sorted := append([]float64(nil), frameRMS...)
	slices.Sort(sorted)
	noiseFloor := percentile(sorted, 0.15)
	speechRMS := percentile(sorted, 0.90)

	// A frame counts as active speech if it exceeds both an absolute floor
	// (preventing silence/quantization hiss from scoring) and 2.2x the track's
	// ambient noise floor.
	speechThreshold := math.Max(0.012, noiseFloor*2.2)
	var activeFrames int
	var activeSum float64
	for _, r := range frameRMS {
		if r >= speechThreshold {
			activeFrames++
			activeSum += r
		}
	}
	activeRatio := float64(activeFrames) / float64(len(frameRMS))
	clipRatio := float64(clipped) / float64(len(samples))

	if activeFrames == 0 || speechRMS < 0.010 {
		return TrackQuality{
			NoiseFloor:  noiseFloor,
			SpeechRMS:   speechRMS,
			ClipRatio:   clipRatio,
			TotalFrames: len(frameRMS),
		}
	}

	meanActiveRMS := activeSum / float64(activeFrames)
	effectiveSpeech := math.Max(speechRMS, meanActiveRMS)
	snrDB := 20 * math.Log10((effectiveSpeech+1e-4)/(noiseFloor+1e-4))
	snrClamped := math.Max(0, math.Min(40, snrDB))

	// Healthy speech loudness peaks around 0.04..0.35 RMS; whisper-quiet distant
	// pickup (<0.025) is penalized, as is heavy clipping (>1% clipped samples).
	loudnessFactor := 1.0
	if effectiveSpeech < 0.04 {
		loudnessFactor = 0.45 + 0.55*(effectiveSpeech/0.04)
	} else if effectiveSpeech > 0.45 {
		loudnessFactor = math.Max(0.65, 1.0-(effectiveSpeech-0.45)*0.7)
	}
	clipPenalty := math.Max(0.25, 1.0-clipRatio*15.0)
	// Reward tracks that actually sustained speech rather than a single transient click.
	continuityFactor := 0.55 + 0.45*math.Min(1.0, activeRatio/0.25)
	if activeFrames == 1 && len(frameRMS) >= 10 {
		continuityFactor *= 0.4
	}

	score := (snrClamped + effectiveSpeech*25.0) * loudnessFactor * clipPenalty * continuityFactor

	return TrackQuality{
		Score:        score,
		SNRdB:        snrDB,
		SpeechRMS:    effectiveSpeech,
		NoiseFloor:   noiseFloor,
		ActiveRatio:  activeRatio,
		ClipRatio:    clipRatio,
		ActiveFrames: activeFrames,
		TotalFrames:  len(frameRMS),
	}
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Round(p * float64(len(sorted)-1)))
	idx = max(0, min(len(sorted)-1, idx))
	return sorted[idx]
}

// LiveSourceSelector tracks rolling RMS & estimated noise floor per input source
// and chooses which source should drive live preview streaming without rapid
// flip-flopping.
type LiveSourceSelector struct {
	activeIdx      int
	hasActive      bool
	challengerIdx  int
	challengerFrom time.Time
	hysteresis     time.Duration
	sources        []liveSourceStats
}

type liveSourceStats struct {
	noiseFloor float64
	smoothRMS  float64
	lastSeen   time.Time
	samples    int
}

// NewLiveSourceSelector creates a selector for n concurrent audio sources.
func NewLiveSourceSelector(n int) *LiveSourceSelector {
	return &LiveSourceSelector{
		challengerIdx: -1,
		hysteresis:    180 * time.Millisecond,
		sources:       make([]liveSourceStats, n),
	}
}

// Observe updates the stats for source idx and returns whether idx is currently
// the preferred live preview source.
func (s *LiveSourceSelector) Observe(idx int, samples []float32, now time.Time) bool {
	if idx < 0 || idx >= len(s.sources) {
		return false
	}
	level := float64(rms(samples))
	st := &s.sources[idx]
	if st.samples == 0 {
		st.smoothRMS = level
		st.noiseFloor = math.Min(level, 0.015)
	} else {
		if level < st.smoothRMS {
			st.smoothRMS = 0.45*st.smoothRMS + 0.55*level
		} else {
			st.smoothRMS = 0.65*st.smoothRMS + 0.35*level
		}
		if level < st.noiseFloor {
			st.noiseFloor = 0.85*st.noiseFloor + 0.15*level
		} else {
			// Very slow upward drift so sustained background noise adapts
			// without pulling the floor up during normal speech.
			st.noiseFloor = 0.995*st.noiseFloor + 0.005*math.Min(level, st.noiseFloor*1.8+0.002)
		}
	}
	st.lastSeen = now
	st.samples += len(samples)

	if !s.hasActive {
		if level >= 0.012 || st.samples >= sampleRate/10 {
			s.activeIdx = idx
			s.hasActive = true
			return true
		}
		return false
	}

	if idx == s.activeIdx {
		if s.challengerIdx >= 0 && now.Sub(s.sources[s.challengerIdx].lastSeen) > 350*time.Millisecond {
			s.challengerIdx = -1
		}
		return true
	}

	activeSt := &s.sources[s.activeIdx]
	activeStale := now.Sub(activeSt.lastSeen) > 350*time.Millisecond
	candScore := s.liveScore(st)
	actScore := s.liveScore(activeSt)

	// Switch immediately if the current source went stale/silent while this
	// source carries clear speech.
	if (activeStale || activeSt.smoothRMS < 0.008) && st.smoothRMS >= 0.016 {
		s.activeIdx = idx
		s.challengerIdx = -1
		return true
	}

	// Otherwise require a clear margin held across the hysteresis window.
	if candScore > actScore*1.30+0.15 && st.smoothRMS >= 0.015 {
		if s.challengerIdx != idx {
			s.challengerIdx = idx
			s.challengerFrom = now
			return false
		}
		if now.Sub(s.challengerFrom) >= s.hysteresis {
			s.activeIdx = idx
			s.challengerIdx = -1
			return true
		}
		return false
	}
	if s.challengerIdx == idx {
		s.challengerIdx = -1
	}
	return false
}

func (s *LiveSourceSelector) liveScore(st *liveSourceStats) float64 {
	if st.smoothRMS < 0.010 {
		return 0
	}
	snr := (st.smoothRMS + 1e-4) / (st.noiseFloor + 5e-3)
	return math.Log1p(snr) * math.Min(1.2, st.smoothRMS*12.0)
}
