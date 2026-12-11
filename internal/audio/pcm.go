package audio

import "math"

// resampler averages the part of each input frame that overlaps an output
// frame. This filters the input when reducing the sample rate and preserves
// the fractional phase across callback boundaries.
type resampler struct {
	channels int
	inRate   float64
	phase    float64
	area     float64
}

func (r *resampler) appendMono(dst, src []float32) []float32 {
	for len(src) >= r.channels {
		var mono float64
		for _, sample := range src[:r.channels] {
			mono += float64(normalize(sample))
		}
		mono /= float64(r.channels)
		src = src[r.channels:]

		remaining := float64(sampleRate)
		for remaining >= r.inRate-r.phase {
			weight := r.inRate - r.phase
			dst = append(dst, float32((r.area+mono*weight)/r.inRate))
			remaining -= weight
			r.phase, r.area = 0, 0
		}
		r.phase += remaining
		r.area += mono * remaining
	}
	return dst
}

func normalize(sample float32) float32 {
	if sample != sample {
		return 0
	}
	return min(1, max(-1, sample))
}

func rms(samples []float32) float32 {
	if len(samples) == 0 {
		return 0
	}
	var energy float64
	for _, sample := range samples {
		value := float64(normalize(sample))
		energy += value * value
	}
	return float32(math.Sqrt(energy / float64(len(samples))))
}
