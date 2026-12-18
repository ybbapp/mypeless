package audio

import (
	"encoding/binary"
	"math"
	"slices"
)

const (
	// DefaultDSPRate is the sample rate used when callers pass rate <= 0.
	DefaultDSPRate = 16000
	// DefaultHighPassHz is the corner frequency of the 4th-order Butterworth high-pass filter.
	DefaultHighPassHz = 80

	dspMinDB            = -120.0
	dspDigitalSilenceDB = -96.0
	dspFullScale        = 32768.0
	dspMinGainDB        = 0.5
	dspSpeechPercentile = 0.99
	dspMinSpeechFrames  = 3

	// Lightweight energy VAD defaults (20 ms frames), aligned with Voxt's design.
	vadFrameMS          = 20
	vadOnsetDB          = 10.0
	vadOffsetDB         = 6.0
	vadMinLevelDB       = -60.0
	vadOnsetMS          = 60
	vadHangoverMS       = 300
	vadInitFloorDB      = -50.0
	vadRiseTauMS        = 750.0
	vadFallRate         = 0.5
	vadFloorPercentile  = 0.10
	vadStationaryOffMS  = 500
	vadStationaryMS     = 2500
	vadStationarySpread = 4.0
	vadStationaryCeilDB = -24.0
)

// butterworthQ are the quality factors of the two cascaded second-order sections
// forming a 4th-order Butterworth filter: 1/(2*cos(pi/8)) and 1/(2*cos(3*pi/8)).
var butterworthQ = [2]float64{0.5411961001461970, 1.3065629648763766}

// DSPParams tunes the voice preprocessing chain. Zero or out-of-range fields
// take their tuned defaults via Resolved. Levels are in dBFS; gains are in dB.
type DSPParams struct {
	HighPassOff bool
	LevelOff    bool
	HighPassHz  float64 // default 80 Hz

	TargetDB    float64 // quiet speech raised toward -23 dBFS
	MaxGainDB   float64 // max upward gain +12 dB
	LoudDB      float64 // loud speech lowered toward -12 dBFS
	MaxCutDB    float64 // max downward cut 6 dB
	NoiseCeilDB float64 // max noise floor after boost -50 dBFS
	CeilingDB   float64 // peak limiter ceiling -1 dBFS
	LimitDB     float64 // max peak reduction allowed when computing boost 6 dB

	RiseMS    int // streaming gain rise time constant (500 ms)
	FallMS    int // streaming gain fall time constant (100 ms)
	TrackMS   int // streaming speech power tracking window (3000 ms)
	ReleaseMS int // peak limiter release time constant (50 ms)
}

// DefaultDSPParams returns the tuned speech DSP parameters.
func DefaultDSPParams() DSPParams {
	return DSPParams{
		HighPassHz:  DefaultHighPassHz,
		TargetDB:    -23,
		MaxGainDB:   12,
		LoudDB:      -12,
		MaxCutDB:    6,
		NoiseCeilDB: -50,
		CeilingDB:   -1,
		LimitDB:     6,
		RiseMS:      500,
		FallMS:      100,
		TrackMS:     3000,
		ReleaseMS:   50,
	}
}

// Resolved returns a copy with zero or out-of-range fields set to defaults.
func (p DSPParams) Resolved() DSPParams {
	d := DefaultDSPParams()
	pos := func(v *float64, def, hi float64) {
		if !(*v > 0) || *v > hi {
			*v = def
		}
	}
	neg := func(v *float64, def float64) {
		if !(*v < 0) || *v < dspMinDB {
			*v = def
		}
	}
	ms := func(v *int, def int) {
		if *v <= 0 {
			*v = def
		}
	}
	pos(&p.HighPassHz, d.HighPassHz, 1000)
	neg(&p.TargetDB, d.TargetDB)
	pos(&p.MaxGainDB, d.MaxGainDB, 40)
	neg(&p.LoudDB, d.LoudDB)
	p.LoudDB = max(p.LoudDB, p.TargetDB)
	pos(&p.MaxCutDB, d.MaxCutDB, 40)
	neg(&p.NoiseCeilDB, d.NoiseCeilDB)
	neg(&p.CeilingDB, d.CeilingDB)
	pos(&p.LimitDB, d.LimitDB, 40)
	ms(&p.RiseMS, d.RiseMS)
	ms(&p.FallMS, d.FallMS)
	ms(&p.TrackMS, d.TrackMS)
	ms(&p.ReleaseMS, d.ReleaseMS)
	return p
}

// GainFor computes the gain in dB for speech at speechDB over noise floorDB
// with 99th-percentile speech peak peakDB. Call on a Resolved DSPParams.
func (p DSPParams) GainFor(speechDB, floorDB, peakDB float64) float64 {
	var g float64
	switch {
	case speechDB <= dspMinDB || math.IsNaN(speechDB):
		return 0
	case speechDB < p.TargetDB:
		g = min(p.TargetDB-speechDB, p.MaxGainDB, p.NoiseCeilDB-floorDB, p.CeilingDB+p.LimitDB-peakDB)
		g = max(g, 0)
	case speechDB > p.LoudDB:
		g = max(p.LoudDB-speechDB, -p.MaxCutDB)
	}
	if math.Abs(g) < dspMinGainDB {
		return 0
	}
	return g
}

// DSPReport summarizes what the DSP chain did to an utterance or stream.
type DSPReport struct {
	HighPass  bool
	Level     bool
	GainDB    float64
	MinGainDB float64
	MaxGainDB float64
	SpeechDB  float64
	PeakDB    float64
	FloorDB   float64
	Limited   int
	Clipped   int
}

func dbToGain(db float64) float64 { return math.Pow(10, db/20) }

// biquad is a second-order section in transposed direct form II (normalized by a0).
type biquad struct {
	b0, b1, b2, a1, a2 float64
	s1, s2             float64
}

func highPassBiquad(rate, hz, q float64) biquad {
	w := 2 * math.Pi * hz / rate
	cw, alpha := math.Cos(w), math.Sin(w)/(2*q)
	a0 := 1 + alpha
	return biquad{
		b0: (1 + cw) / 2 / a0,
		b1: -(1 + cw) / a0,
		b2: (1 + cw) / 2 / a0,
		a1: -2 * cw / a0,
		a2: (1 - alpha) / a0,
	}
}

func (f *biquad) step(x float64) float64 {
	y := f.b0*x + f.s1
	f.s1 = f.b1*x - f.a1*y + f.s2
	f.s2 = f.b2*x - f.a2*y
	return y
}

// settle initializes the section to steady-state for constant DC input x0
// so the high-pass filter does not ring on the initial offset.
func (f *biquad) settle(x0 float64) {
	f.s2 = f.b2 * x0
	f.s1 = f.b1*x0 + f.s2
}

func (f *biquad) response(rate, hz float64) float64 {
	w := 2 * math.Pi * hz / rate
	z1 := complex(math.Cos(w), -math.Sin(w))
	z2 := z1 * z1
	num := complex(f.b0, 0) + complex(f.b1, 0)*z1 + complex(f.b2, 0)*z2
	den := 1 + complex(f.a1, 0)*z1 + complex(f.a2, 0)*z2
	q := num / den
	return math.Hypot(real(q), imag(q))
}

// HighPass is a stateful 4th-order Butterworth high-pass filter (-24 dB/oct).
// Not safe for concurrent use.
type HighPass struct {
	rate, hz float64
	s        [2]biquad
	primed   bool
	Clipped  int
}

// NewHighPass creates a 4th-order Butterworth high-pass filter at hz for rate Hz.
func NewHighPass(rate int, hz float64) *HighPass {
	if rate <= 0 {
		rate = DefaultDSPRate
	}
	if !(hz > 0) {
		hz = DefaultHighPassHz
	}
	hz = min(hz, float64(rate)/5)
	h := &HighPass{rate: float64(rate), hz: hz}
	for i, q := range butterworthQ {
		h.s[i] = highPassBiquad(h.rate, hz, q)
	}
	return h
}

// Response returns the filter's magnitude gain at hz (1.0 = 0 dB).
func (h *HighPass) Response(hz float64) float64 {
	return h.s[0].response(h.rate, hz) * h.s[1].response(h.rate, hz)
}

// ProcessPCM16 filters mono little-endian PCM16 bytes into a new slice.
// An odd trailing byte is ignored. The input slice is never mutated.
func (h *HighPass) ProcessPCM16(pcm []byte) []byte {
	n := len(pcm) / 2
	out := make([]byte, n*2)
	if n == 0 {
		return out
	}
	if !h.primed {
		k := min(n, max(1, int(h.rate*0.02)))
		var sum float64
		for i := range k {
			sum += float64(int16(binary.LittleEndian.Uint16(pcm[i*2:])))
		}
		h.primed = true
		h.s[0].settle(sum / float64(k))
	}
	for i := range n {
		x := float64(int16(binary.LittleEndian.Uint16(pcm[i*2:])))
		y := h.s[1].step(h.s[0].step(x))
		v, clipped := toPCM16(y)
		if clipped {
			h.Clipped++
		}
		binary.LittleEndian.PutUint16(out[i*2:], uint16(v))
	}
	return out
}

// ProcessFloat32 filters mono float32 samples in [-1, 1] into a new slice.
// The input slice is never mutated.
func (h *HighPass) ProcessFloat32(samples []float32) []float32 {
	out := make([]float32, len(samples))
	if len(samples) == 0 {
		return out
	}
	if !h.primed {
		k := min(len(samples), max(1, int(h.rate*0.02)))
		var sum float64
		for _, v := range samples[:k] {
			sum += float64(normalize(v))
		}
		h.primed = true
		h.s[0].settle(sum / float64(k))
	}
	for i, v := range samples {
		y := h.s[1].step(h.s[0].step(float64(normalize(v))))
		if y > 1 {
			y = 1
			h.Clipped++
		} else if y < -1 {
			y = -1
			h.Clipped++
		} else if y != y {
			y = 0
			h.Clipped++
		}
		out[i] = float32(y)
	}
	return out
}

func toPCM16(v float64) (int16, bool) {
	v = math.Round(v)
	switch {
	case v > math.MaxInt16:
		return math.MaxInt16, true
	case v < math.MinInt16:
		return math.MinInt16, true
	case v != v:
		return 0, true
	}
	return int16(v), false
}

// peakLimiter is a feed-forward peak limiter without look-ahead.
type peakLimiter struct {
	ceil, rel, g float64
	n            int
}

func newPeakLimiter(rate int, ceilDB float64, releaseMS int) peakLimiter {
	return peakLimiter{
		ceil: dbToGain(ceilDB),
		rel:  math.Exp(-1000 / (float64(releaseMS) * float64(rate))),
		g:    1,
	}
}

func (l *peakLimiter) doNormalized(x float64) float64 {
	l.g = 1 - (1-l.g)*l.rel
	if a := math.Abs(x); a*l.g > l.ceil {
		l.g = l.ceil / a
		l.n++
	}
	return x * l.g
}

func pcm16ToFloat64(pcm []byte) []float64 {
	n := len(pcm) / 2
	out := make([]float64, n)
	for i := range n {
		out[i] = float64(int16(binary.LittleEndian.Uint16(pcm[i*2:]))) / dspFullScale
	}
	return out
}

func float64ToPCM16(samples []float64) []byte {
	out := make([]byte, len(samples)*2)
	for i, x := range samples {
		v, _ := toPCM16(x * dspFullScale)
		binary.LittleEndian.PutUint16(out[i*2:], uint16(v))
	}
	return out
}

func frameLevelAndPeakDB(frame []float64) (levelDB, peakDB float64) {
	if len(frame) == 0 {
		return dspMinDB, dspMinDB
	}
	var sumSq, maxAbs float64
	for _, x := range frame {
		ax := math.Abs(x)
		sumSq += x * x
		if ax > maxAbs {
			maxAbs = ax
		}
	}
	if sumSq == 0 {
		levelDB = dspMinDB
	} else {
		levelDB = max(10*math.Log10(sumSq/float64(len(frame))), dspMinDB)
	}
	if maxAbs == 0 {
		peakDB = dspMinDB
	} else {
		peakDB = max(20*math.Log10(maxAbs), dspMinDB)
	}
	return levelDB, peakDB
}

func isSpeechFrame(levelDB, floorDB float64) bool {
	return levelDB >= floorDB+vadOffsetDB && levelDB > vadMinLevelDB
}

// speechVAD is a lightweight energy-based voice activity detector used
// internally by the leveler so gain never creeps up during silence.
type speechVAD struct {
	frame     int
	onsetN    int
	hangN     int
	riseAlpha float64

	floor     float64
	recent    []float64
	recentPos int
	recentN   int
	speaking  bool
	run       int
	hang      int
	runStart  int
	segStart  int
	lastEnd   int
	pos       int
	segs      []vadSeg
}

type vadSeg struct{ start, end int }

func newSpeechVAD(rate int) *speechVAD {
	frames := func(ms int) int { return max((ms+vadFrameMS/2)/vadFrameMS, 1) }
	return &speechVAD{
		frame:     max(rate*vadFrameMS/1000, 1),
		onsetN:    frames(vadOnsetMS),
		hangN:     frames(vadHangoverMS),
		riseAlpha: 1 - math.Exp(-float64(vadFrameMS)/vadRiseTauMS),
		floor:     vadInitFloorDB,
		recent:    make([]float64, frames(vadStationaryMS)),
	}
}

func (d *speechVAD) step(e float64) {
	start, end := d.pos, d.pos+d.frame
	d.pos = end
	if len(d.recent) > 0 {
		d.recent[d.recentPos] = e
		d.recentPos = (d.recentPos + 1) % len(d.recent)
		if d.recentN < len(d.recent) {
			d.recentN++
		}
	}
	if d.speaking {
		if winMin, ok := d.stationaryFloor(); ok && winMin > d.floor {
			d.floor = winMin
		}
		if isSpeechFrame(e, d.floor) {
			d.lastEnd, d.hang = end, 0
		} else if d.hang++; d.hang >= d.hangN {
			d.segs = append(d.segs, vadSeg{d.segStart, d.lastEnd})
			d.speaking, d.run = false, 0
		}
		if e < d.floor && e > dspDigitalSilenceDB {
			d.floor += (e - d.floor) * vadFallRate
		}
		return
	}
	if e > d.floor+vadOnsetDB && e > vadMinLevelDB {
		if d.run == 0 {
			d.runStart = start
		}
		if d.run++; d.run >= d.onsetN {
			d.speaking = true
			d.segStart, d.lastEnd, d.hang = d.runStart, end, 0
		}
		return
	}
	d.run = 0
	switch {
	case e <= dspDigitalSilenceDB:
	case e < d.floor:
		d.floor += (e - d.floor) * vadFallRate
	default:
		d.floor += (e - d.floor) * d.riseAlpha
	}
}

func (d *speechVAD) stationaryFloor() (float64, bool) {
	if len(d.recent) == 0 || d.recentN < len(d.recent) {
		return 0, false
	}
	lo, hi := d.recent[0], d.recent[0]
	for _, v := range d.recent[1:] {
		if v < lo {
			lo = v
		}
		if v > hi {
			hi = v
		}
	}
	if lo <= dspDigitalSilenceDB || hi > vadStationaryCeilDB || hi-lo > vadStationarySpread {
		return 0, false
	}
	return lo, true
}

func initialNoiseFloor(levels []float64, minFlat int) float64 {
	var nonSilent []float64
	for _, e := range levels {
		if e > dspDigitalSilenceDB {
			nonSilent = append(nonSilent, e)
		}
	}
	if len(nonSilent) == 0 {
		return vadInitFloorDB
	}
	slices.Sort(nonSilent)
	p10 := nonSilent[int(float64(len(nonSilent)-1)*vadFloorPercentile)]
	p90 := nonSilent[int(float64(len(nonSilent)-1)*0.90)]
	if len(nonSilent) >= minFlat && p90-p10 <= vadStationarySpread && p90 <= vadStationaryCeilDB {
		return p10
	}
	return min(p10, vadInitFloorDB)
}

func measureWholeSpeech(samples []float64, rate int) (speechDB, peakDB, floorDB float64, hasSpeech bool) {
	d := newSpeechVAD(rate)
	n := len(samples)
	levels := make([]float64, 0, n/d.frame)
	peaks := make([]float64, 0, n/d.frame)
	for off := 0; off+d.frame <= n; off += d.frame {
		e, pk := frameLevelAndPeakDB(samples[off : off+d.frame])
		levels = append(levels, e)
		peaks = append(peaks, pk)
	}
	minFlat := max((vadStationaryOffMS+vadFrameMS/2)/vadFrameMS, 1)
	d.floor = initialNoiseFloor(levels, minFlat)
	for _, e := range levels {
		d.step(e)
	}
	segs := d.segs
	if d.speaking {
		segs = append(segs, vadSeg{d.segStart, n})
	}
	floorDB = d.floor
	if len(segs) == 0 {
		return dspMinDB, dspMinDB, floorDB, false
	}
	var sumPow float64
	var speechPeaks []float64
	for _, s := range segs {
		for at := max(s.start, 0); at+d.frame <= min(s.end, n); at += d.frame {
			idx := at / d.frame
			e := levels[idx]
			if !isSpeechFrame(e, floorDB) {
				continue
			}
			sumPow += math.Pow(10, e/10)
			speechPeaks = append(speechPeaks, peaks[idx])
		}
	}
	if len(speechPeaks) == 0 {
		return dspMinDB, dspMinDB, floorDB, false
	}
	slices.Sort(speechPeaks)
	avgPow := sumPow / float64(len(speechPeaks))
	speechDB = dspMinDB
	if avgPow > 0 {
		speechDB = max(10*math.Log10(avgPow), dspMinDB)
	}
	peakDB = speechPeaks[int(float64(len(speechPeaks)-1)*dspSpeechPercentile)]
	return speechDB, peakDB, floorDB, true
}

// ProcessSamples applies one-shot DSP processing (80 Hz 4th-order Butterworth
// high-pass, single utterance gain from speech frames, and -1 dBFS peak limiter)
// to mono float32 samples in [-1, 1]. Input is never mutated.
func ProcessSamples(samples []float32, rate int, params DSPParams) ([]float32, DSPReport) {
	if rate <= 0 {
		rate = DefaultDSPRate
	}
	p := params.Resolved()
	var rep DSPReport
	rep.SpeechDB, rep.PeakDB, rep.FloorDB = dspMinDB, dspMinDB, vadInitFloorDB

	work := make([]float64, len(samples))
	if !p.HighPassOff {
		hp := NewHighPass(rate, p.HighPassHz)
		filtered := hp.ProcessFloat32(samples)
		rep.HighPass = true
		rep.Clipped = hp.Clipped
		for i, v := range filtered {
			work[i] = float64(v)
		}
	} else {
		for i, v := range samples {
			work[i] = float64(normalize(v))
		}
	}

	speechDB, peakDB, floorDB, _ := measureWholeSpeech(work, rate)
	rep.SpeechDB, rep.PeakDB, rep.FloorDB = speechDB, peakDB, floorDB

	out := make([]float32, len(work))
	if !p.LevelOff {
		rep.Level = true
		rep.GainDB = p.GainFor(speechDB, floorDB, peakDB)
		rep.MinGainDB, rep.MaxGainDB = rep.GainDB, rep.GainDB
		g := dbToGain(rep.GainDB)
		lim := newPeakLimiter(rate, p.CeilingDB, p.ReleaseMS)
		for i, x := range work {
			y := lim.doNormalized(x * g)
			if y > 1 {
				y = 1
			} else if y < -1 {
				y = -1
			}
			out[i] = float32(y)
		}
		rep.Limited = lim.n
	} else {
		for i, x := range work {
			out[i] = float32(x)
		}
	}
	return out, rep
}

// ProcessPCM16 applies one-shot DSP processing to mono little-endian PCM16
// bytes. Input is never mutated. An odd trailing byte is ignored.
func ProcessPCM16(pcm []byte, rate int, params DSPParams) ([]byte, DSPReport) {
	if rate <= 0 {
		rate = DefaultDSPRate
	}
	p := params.Resolved()
	n := len(pcm) / 2
	var rep DSPReport
	rep.SpeechDB, rep.PeakDB, rep.FloorDB = dspMinDB, dspMinDB, vadInitFloorDB
	if n == 0 {
		return make([]byte, 0), rep
	}

	src := pcm[:n*2]
	if !p.HighPassOff {
		hp := NewHighPass(rate, p.HighPassHz)
		src = hp.ProcessPCM16(src)
		rep.HighPass = true
		rep.Clipped = hp.Clipped
	}

	work := pcm16ToFloat64(src)
	speechDB, peakDB, floorDB, _ := measureWholeSpeech(work, rate)
	rep.SpeechDB, rep.PeakDB, rep.FloorDB = speechDB, peakDB, floorDB

	if !p.LevelOff {
		rep.Level = true
		rep.GainDB = p.GainFor(speechDB, floorDB, peakDB)
		rep.MinGainDB, rep.MaxGainDB = rep.GainDB, rep.GainDB
		g := dbToGain(rep.GainDB)
		lim := newPeakLimiter(rate, p.CeilingDB, p.ReleaseMS)
		for i, x := range work {
			work[i] = lim.doNormalized(x * g)
		}
		rep.Limited = lim.n
		return float64ToPCM16(work), rep
	}
	if !rep.HighPass {
		return append([]byte(nil), src...), rep
	}
	return src, rep
}

// DSPProcessor is a stateful streaming DSP pipeline: 4th-order Butterworth
// high-pass, speech-aware slow AGC leveler (holds gain through silence,
// ~500 ms rise / ~100 ms fall), and -1 dBFS peak limiter.
// Not safe for concurrent use.
type DSPProcessor struct {
	p    DSPParams
	rate int
	hp   *HighPass

	vad       *speechVAD
	pend      []float64
	recentE   []float64
	recentPk  []float64
	onsetN    int
	speaking  bool
	n         int
	initN     int
	pow       float64
	track     float64
	peakFall  float64
	peak      float64
	want      float64
	g         float64
	started   bool
	hasMin    bool
	rise      float64
	fall      float64
	fast      float64
	lim       peakLimiter
	rep       DSPReport
	remByte   []byte // holds an odd trailing byte across PCM16 stream writes
}

// NewDSPProcessor creates a stateful streaming DSP processor for mono audio at rate Hz.
func NewDSPProcessor(rate int, params DSPParams) *DSPProcessor {
	if rate <= 0 {
		rate = DefaultDSPRate
	}
	p := params.Resolved()
	coef := func(ms float64) float64 { return 1 - math.Exp(-1000/(ms*float64(rate))) }
	var hp *HighPass
	if !p.HighPassOff {
		hp = NewHighPass(rate, p.HighPassHz)
	}
	return &DSPProcessor{
		p:        p,
		rate:     rate,
		hp:       hp,
		vad:      newSpeechVAD(rate),
		onsetN:   max((vadOnsetMS+vadFrameMS/2)/vadFrameMS, 1),
		initN:    max(int(1000/vadFrameMS), 1),
		track:    1 - math.Exp(-float64(vadFrameMS)/float64(p.TrackMS)),
		peakFall: float64(vadFrameMS) / 1000.0,
		peak:     dspMinDB,
		rise:     coef(float64(p.RiseMS)),
		fall:     coef(float64(p.FallMS)),
		fast:     coef(10),
		lim:      newPeakLimiter(rate, p.CeilingDB, p.ReleaseMS),
		rep: DSPReport{
			HighPass: !p.HighPassOff,
			Level:    !p.LevelOff,
			SpeechDB: dspMinDB,
			PeakDB:   dspMinDB,
			FloorDB:  vadInitFloorDB,
		},
	}
}

// ProcessFloat32 processes a streaming chunk of mono float32 samples in [-1, 1]
// and returns a newly allocated slice. Input is never mutated.
func (d *DSPProcessor) ProcessFloat32(chunk []float32) []float32 {
	if len(chunk) == 0 {
		return nil
	}
	work := make([]float64, len(chunk))
	if d.hp != nil {
		if !d.hp.primed {
			k := min(len(chunk), max(1, int(d.hp.rate*0.02)))
			var sum float64
			for _, v := range chunk[:k] {
				sum += float64(normalize(v))
			}
			d.hp.primed = true
			d.hp.s[0].settle(sum / float64(k))
		}
		for i, v := range chunk {
			y := d.hp.s[1].step(d.hp.s[0].step(float64(normalize(v))))
			if y > 1 {
				y = 1
				d.hp.Clipped++
			} else if y < -1 {
				y = -1
				d.hp.Clipped++
			} else if y != y {
				y = 0
				d.hp.Clipped++
			}
			work[i] = y
		}
		d.rep.Clipped = d.hp.Clipped
	} else {
		for i, v := range chunk {
			work[i] = float64(normalize(v))
		}
	}

	out := make([]float32, len(work))
	if d.p.LevelOff {
		for i, x := range work {
			out[i] = float32(x)
		}
		return out
	}

	d.applyLevel(work)
	for i, x := range work {
		if x > 1 {
			x = 1
		} else if x < -1 {
			x = -1
		}
		out[i] = float32(x)
	}
	return out
}

// ProcessPCM16 processes a streaming chunk of mono little-endian PCM16 bytes
// and returns a newly allocated slice. Input is never mutated.
func (d *DSPProcessor) ProcessPCM16(chunk []byte) []byte {
	if len(d.remByte) > 0 {
		combined := make([]byte, len(d.remByte)+len(chunk))
		copy(combined, d.remByte)
		copy(combined[len(d.remByte):], chunk)
		chunk = combined
		d.remByte = d.remByte[:0]
	}
	if len(chunk)%2 == 1 {
		d.remByte = append(d.remByte[:0], chunk[len(chunk)-1])
		chunk = chunk[:len(chunk)-1]
	}
	n := len(chunk) / 2
	if n == 0 {
		return make([]byte, 0)
	}
	src := chunk
	if d.hp != nil {
		src = d.hp.ProcessPCM16(chunk)
		d.rep.Clipped = d.hp.Clipped
	}
	work := pcm16ToFloat64(src)
	if !d.p.LevelOff {
		d.applyLevel(work)
	}
	return float64ToPCM16(work)
}

func (d *DSPProcessor) applyLevel(work []float64) {
	d.measure(work)
	fast := false
	if !d.started && d.n >= dspMinSpeechFrames {
		d.started, fast = true, true
	}
	for i, x := range work {
		c := d.rise
		switch {
		case fast:
			c = d.fast
		case d.want < d.g:
			c = d.fall
		}
		d.g += (d.want - d.g) * c
		work[i] = d.lim.doNormalized(x * dbToGain(d.g))
	}
	if d.started {
		if !d.hasMin {
			d.rep.MinGainDB, d.rep.MaxGainDB, d.hasMin = d.g, d.g, true
		}
		d.rep.MinGainDB = min(d.rep.MinGainDB, d.g)
		d.rep.MaxGainDB = max(d.rep.MaxGainDB, d.g)
	}
}

func (d *DSPProcessor) measure(chunk []float64) {
	d.pend = append(d.pend, chunk...)
	frame := d.vad.frame
	off := 0
	for ; off+frame <= len(d.pend); off += frame {
		f := d.pend[off : off+frame]
		e, pk := frameLevelAndPeakDB(f)
		d.vad.step(e)
		sp := d.vad.speaking
		floor := d.vad.floor
		if sp && !d.speaking {
			for i, re := range d.recentE {
				if isSpeechFrame(re, floor) {
					d.addSpeechFrame(re, d.recentPk[i])
				}
			}
		}
		d.speaking = sp
		if sp {
			d.recentE, d.recentPk = d.recentE[:0], d.recentPk[:0]
			if isSpeechFrame(e, floor) {
				d.addSpeechFrame(e, pk)
			}
		} else {
			d.recentE = append(d.recentE, e)
			d.recentPk = append(d.recentPk, pk)
			if len(d.recentE) > d.onsetN {
				d.recentE = d.recentE[1:]
				d.recentPk = d.recentPk[1:]
			}
		}
	}
	d.pend = d.pend[:copy(d.pend, d.pend[off:])]
	d.rep.FloorDB = d.vad.floor
	if d.n >= dspMinSpeechFrames {
		speechDB := dspMinDB
		if d.pow > 0 {
			speechDB = max(10*math.Log10(d.pow), dspMinDB)
		}
		d.rep.SpeechDB, d.rep.PeakDB = speechDB, d.peak
		d.want = d.p.GainFor(speechDB, d.rep.FloorDB, d.peak)
	}
}

func (d *DSPProcessor) addSpeechFrame(e, pk float64) {
	p := math.Pow(10, e/10)
	d.n++
	if d.n <= d.initN {
		d.pow += (p - d.pow) / float64(d.n)
	} else {
		d.pow += (p - d.pow) * d.track
	}
	d.peak = max(pk, d.peak-d.peakFall)
}

// Report returns a summary of the processing performed so far.
func (d *DSPProcessor) Report() DSPReport {
	r := d.rep
	r.GainDB = d.g
	r.Limited = d.lim.n
	return r
}

// GainDB returns the current applied gain in dB.
func (d *DSPProcessor) GainDB() float64 { return d.g }
