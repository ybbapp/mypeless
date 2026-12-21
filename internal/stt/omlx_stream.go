package stt

import (
	"context"
	"math"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
)

var (
	_ domain.StreamingSTTEngine             = (*OMLX)(nil)
	_ domain.IncrementalStreamingSTTSession = (*omlxStreamSession)(nil)
)

type omlxStreamSession struct {
	ctx        context.Context
	stop       context.CancelFunc
	done       chan struct{}
	transcribe func(context.Context, domain.AudioBuffer) (domain.Transcription, error)
	onPartial  func(domain.PartialTranscript)

	mu               sync.Mutex
	audio            domain.AudioBuffer
	baseSample       int
	committedPrefix  string
	longest          int
	lastSpeechSample int
	noiseFloor       float64

	last           domain.Transcription
	previewed      int
	forceFromStart bool
	checkpoints    []streamCheckpoint
}

type streamCheckpoint struct {
	sample int
	text   string
}

const (
	omlxOverlapMs                 = 450
	omlxMaxReplaySeconds          = 25
	omlxMaxIncrementalTailSeconds = 8
	omlxMaxBufferSeconds          = 90
	omlxTrimKeepSeconds           = 45
	omlxTailSilencePeak           = 0.003
)

func (e *OMLX) StartStream(ctx context.Context, opts domain.TranscribeOptions, onPartial func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
	base, headers, err := e.connection(ctx, opts.Config)
	if err != nil {
		return nil, err
	}
	endpoint := endpointAt(base, "/v1", openAIRoute, openAIRoute)
	managed := opts.Config.EffectiveOMLXMode() == domain.OMLXModeManaged && strings.TrimSpace(opts.Config.BaseURL) == ""
	ctx, stop := context.WithCancel(ctx)
	session := &omlxStreamSession{
		ctx: ctx, stop: stop, done: make(chan struct{}), onPartial: onPartial,
		transcribe: func(ctx context.Context, audio domain.AudioBuffer) (domain.Transcription, error) {
			wav, err := EncodeWAV(audio)
			if err != nil {
				return domain.Transcription{}, err
			}
			curEndpoint, curHeaders := endpoint, headers
			if managed {
				if freshBase, freshHeaders, connErr := e.connection(ctx, opts.Config); connErr == nil {
					curEndpoint = endpointAt(freshBase, "/v1", openAIRoute, openAIRoute)
					curHeaders = freshHeaders
				}
			}
			return e.transcribeWAV(ctx, curEndpoint, curHeaders, wav, opts)
		},
	}
	interval := e.streamInterval
	if interval <= 0 {
		interval = 650 * time.Millisecond
	}
	go session.preview(interval)
	return session, nil
}

func (session *omlxStreamSession) PushAudio(chunk domain.AudioChunk) error {
	session.mu.Lock()
	defer session.mu.Unlock()
	if err := session.ctx.Err(); err != nil {
		return err
	}
	if chunk.Format.SampleRate > 0 {
		session.audio.Format = chunk.Format
	}
	format := session.audio.Format
	rate := format.SampleRate * format.Channels
	if rate <= 0 {
		session.stop()
		return domain.ErrInvalidConfig
	}
	session.audio.Samples = append(session.audio.Samples, chunk.Samples...)
	if len(chunk.Samples) > 0 {
		var energy float64
		var peak float32
		for _, sample := range chunk.Samples {
			a := sample
			if a < 0 {
				a = -a
			}
			if a > peak {
				peak = a
			}
			energy += float64(sample * sample)
		}
		rms := math.Sqrt(energy / float64(len(chunk.Samples)))
		if session.noiseFloor <= 0 {
			session.noiseFloor = min(rms, 0.002)
			if session.noiseFloor < 0.0003 {
				session.noiseFloor = 0.0003
			}
		}
		// Detect speech reliably across normal mics as well as low-gain routes
		// (e.g. iOS CallKit earpiece/near-field routing or quiet Bluetooth mics)
		// while still rejecting pure digital silence and steady low ambient hum.
		speech := peak >= 0.018 || rms >= 0.006 || (rms >= 0.0012 && (peak >= 0.006 || rms >= session.noiseFloor*2.5))
		if speech {
			session.lastSpeechSample = session.baseSample + len(session.audio.Samples)
			return nil
		}
		if rms < session.noiseFloor {
			session.noiseFloor = 0.85*session.noiseFloor + 0.15*rms
		} else {
			session.noiseFloor = 0.98*session.noiseFloor + 0.02*min(rms, 0.004)
		}
		if session.noiseFloor < 0.0003 {
			session.noiseFloor = 0.0003
		}
	}
	return nil
}

func activeAudioEnd(audio domain.AudioBuffer, baseSample, lastSpeechSample int) int {
	if lastSpeechSample <= baseSample {
		return baseSample
	}
	tailPad := audio.Format.SampleRate * audio.Format.Channels * 35 / 100
	return min(baseSample+len(audio.Samples), lastSpeechSample+tailPad)
}

func isPureSilence(samples []float32) bool {
	for _, sample := range samples {
		if sample < 0 {
			sample = -sample
		}
		if sample >= omlxTailSilencePeak {
			return false
		}
	}
	return true
}

func overlapSamples(rate int) int {
	if rate <= 0 {
		return 0
	}
	return rate * omlxOverlapMs / 1000
}

// Only the preview worker advances the base. Slide to an actual checkpoint
// near 45s. If recognition is behind, retain PCM until catch-up succeeds.
func (s *omlxStreamSession) trimLocked(rate int) {
	if len(s.audio.Samples) <= omlxMaxBufferSeconds*rate {
		return
	}
	target := s.baseSample + omlxTrimKeepSeconds*rate
	var boundary streamCheckpoint
	for _, cp := range s.checkpoints {
		if cp.sample > target {
			break
		}
		if strings.HasPrefix(s.last.Text, cp.text) {
			boundary = cp
		}
	}
	if boundary.sample <= s.baseSample {
		return
	}
	drop := boundary.sample - s.baseSample
	s.committedPrefix = boundary.text
	s.baseSample = boundary.sample
	keptSamples := copy(s.audio.Samples, s.audio.Samples[drop:])
	s.audio.Samples = s.audio.Samples[:keptSamples]
	kept := s.checkpoints[:0]
	for _, cp := range s.checkpoints {
		if cp.sample >= boundary.sample && strings.HasPrefix(cp.text, boundary.text) {
			kept = append(kept, cp)
		}
	}
	clear(s.checkpoints[len(kept):])
	s.checkpoints = kept
}

// A replay revises its endpoint, not the history it replayed.
func (s *omlxStreamSession) recordLocked(end int, result domain.Transcription) {
	s.previewed = end
	s.last = result
	s.longest = max(s.longest, utf8.RuneCountInString(result.Text))
	n := len(s.checkpoints)
	if n > 0 && s.checkpoints[n-1].sample == end {
		s.checkpoints = s.checkpoints[:n-1]
	}
	s.checkpoints = append(s.checkpoints, streamCheckpoint{end, result.Text})
}

type omlxWindow struct {
	clip       domain.AudioBuffer
	start, end int
	prefix     string
	replay     bool
}

func (s *omlxStreamSession) windowLocked(end, rate int, replay bool) omlxWindow {
	limit := omlxMaxReplaySeconds * rate
	start := max(s.baseSample, s.previewed-overlapSamples(rate))
	prefix := s.last.Text
	if replay || end-start > limit || start == s.baseSample {
		replay = true
		start, prefix = s.baseSample, s.committedPrefix
		for _, cp := range s.checkpoints {
			if cp.sample > end-limit {
				break
			}
			start, prefix = cp.sample, cp.text
		}
		// Sparse checkpoints or a stalled server: cover any backlog in order.
		if end-start > limit+5*rate {
			// Prefer the next nearby checkpoint to a very short tail request.
			for _, cp := range s.checkpoints {
				if cp.sample > start && cp.sample < end && end-cp.sample <= limit {
					start, prefix = cp.sample, cp.text
					break
				}
			}
			if end-start > limit+5*rate {
				start, prefix = s.previewed, s.last.Text
				end = min(end, start+limit)
			}
		}
	}
	clip := s.audio
	clip.Samples = append([]float32(nil), s.audio.Samples[start-s.baseSample:end-s.baseSample]...)
	return omlxWindow{clip, start, end, prefix, replay}
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func (w omlxWindow) merge(current, next domain.Transcription) (domain.Transcription, string, bool) {
	addition := strings.TrimSpace(next.Text)
	if addition == "" {
		return domain.Transcription{}, "", false
	}
	// Only deduplicate overlapping PCM. Replays start after their checkpoint.
	if !w.replay {
		var ok bool
		addition, ok = takeNewText(w.prefix, addition)
		if !ok {
			return domain.Transcription{}, "", false
		}
		if addition == "" {
			return domain.Transcription{Text: w.prefix, Language: firstNonEmpty(next.Language, current.Language)}, "", true
		}
	}
	return domain.Transcription{Text: appendTranscript(w.prefix, addition), Language: firstNonEmpty(next.Language, current.Language)}, addition, true
}

func takeNewText(prev, window string) (string, bool) {
	prev, window = strings.TrimSpace(prev), strings.TrimSpace(window)
	if window == "" {
		return "", false
	}
	if prev == "" {
		return window, true
	}
	rest, matched := strings.CutPrefix(window, prev)
	// Only the last 16 runes can participate in an overlap.
	tail := prev[max(0, len(prev)-17*utf8.UTFMax):]
	runes := []rune(tail)
	for n := min(len(runes)-1, 16); n >= 2; n-- {
		if tail, ok := strings.CutPrefix(window, string(runes[len(runes)-n:])); ok {
			// Multiple possible seams can hide a real repetition. Replay instead.
			if matched {
				return "", false
			}
			rest, matched = tail, true
		}
	}
	if !matched {
		return "", false
	}
	return strings.TrimSpace(rest), true
}

func appendTranscript(prev, add string) string {
	add = strings.TrimSpace(add)
	if add == "" {
		return prev
	}
	if prev == "" {
		return add
	}
	last, _ := utf8.DecodeLastRuneInString(prev)
	first, _ := utf8.DecodeRuneInString(add)
	if unicode.Is(unicode.Latin, last) && unicode.Is(unicode.Latin, first) {
		return prev + " " + add
	}
	return prev + add
}

func spokenCorrection(text string) bool {
	lower := strings.ToLower(text)
	for _, cue := range []string{"不对", "改成", "改到", "改为", "scratch that"} {
		if strings.Contains(lower, cue) {
			return true
		}
	}
	return false
}

// If revisions made every old checkpoint incompatible, reconstruct the
// boundary and the covered tail before releasing any PCM. Only this worker
// changes checkpoints, so concurrent pushes may safely extend the endpoint.
func (s *omlxStreamSession) repairBoundary(rate int) error {
	s.mu.Lock()
	start, end := s.baseSample, s.previewed
	boundary := start + omlxTrimKeepSeconds*rate
	result := domain.Transcription{Text: s.committedPrefix, Language: s.last.Language}
	s.mu.Unlock()
	var rebuilt []streamCheckpoint
	for start < end {
		stop := min(start+omlxMaxReplaySeconds*rate, end)
		if start < boundary {
			stop = min(stop, boundary)
		}
		s.mu.Lock()
		clip := s.audio
		clip.Samples = append([]float32(nil), clip.Samples[start-s.baseSample:stop-s.baseSample]...)
		s.mu.Unlock()
		ctx, cancel := context.WithTimeout(s.ctx, TranscriptionTimeout)
		part, err := s.transcribe(ctx, clip)
		cancel()
		if err != nil {
			return err
		}
		if strings.TrimSpace(part.Text) == "" {
			return domain.ErrNoSpeech
		}
		result.Text = appendTranscript(result.Text, part.Text)
		result.Language = firstNonEmpty(part.Language, result.Language)
		rebuilt = append(rebuilt, streamCheckpoint{stop, result.Text})
		start = stop
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if TranscriptShrank(s.longest, result.Text) {
		return domain.ErrNoSpeech
	}
	s.checkpoints = rebuilt
	s.recordLocked(end, result)
	s.trimLocked(rate)
	return nil
}

// A large input gap may contain whole silent windows. Advance only over
// verified digital silence so the next spoken frame can reach the engine.
func (s *omlxStreamSession) skipSilenceLocked(end, rate int) {
	const seconds = omlxMaxReplaySeconds
	for end-s.previewed > seconds*rate {
		start := s.previewed - s.baseSample
		for _, sample := range s.audio.Samples[start : start+seconds*rate] {
			if sample != 0 {
				return
			}
		}
		s.recordLocked(s.previewed+seconds*rate, s.last)
		s.trimLocked(rate)
	}
}

func (s *omlxStreamSession) preview(interval time.Duration) {
	defer close(s.done)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
		}
		s.mu.Lock()
		rate := s.audio.Format.SampleRate * s.audio.Format.Channels
		s.trimLocked(rate)
		if len(s.audio.Samples) > omlxMaxBufferSeconds*rate && s.previewed >= s.baseSample+omlxTrimKeepSeconds*rate {
			s.mu.Unlock()
			// A failed boundary repair must not block newer previews. Keep
			// the original PCM and let later checkpoints establish a safe cut.
			_ = s.repairBoundary(rate)
			s.mu.Lock()
		}
		total := s.baseSample + len(s.audio.Samples)
		end := activeAudioEnd(s.audio, s.baseSample, s.lastSpeechSample)
		if end <= s.baseSample || (!s.forceFromStart && (end <= s.previewed || total*2 < rate || (total-s.previewed)*5 < rate*2)) {
			s.mu.Unlock()
			continue
		}
		s.skipSilenceLocked(end, rate)
		w := s.windowLocked(end, rate, s.forceFromStart)
		current := s.last
		s.mu.Unlock()
		if w.end <= w.start {
			continue
		}
		timeout := 8 * time.Second
		if w.replay {
			timeout = TranscriptionTimeout
		}
		ctx, cancel := context.WithTimeout(s.ctx, timeout)
		result, err := s.transcribe(ctx, w.clip)
		cancel()
		if err != nil || s.ctx.Err() != nil || strings.TrimSpace(result.Text) == "" {
			continue
		}
		merged, addition, ok := w.merge(current, result)
		s.mu.Lock()
		if !ok || TranscriptShrank(s.longest, merged.Text) {
			s.forceFromStart = true
			s.mu.Unlock()
			continue
		}
		s.forceFromStart = !w.replay && spokenCorrection(addition)
		s.recordLocked(w.end, merged)
		s.trimLocked(rate)
		s.mu.Unlock()
		if merged.Text != current.Text && s.onPartial != nil {
			s.onPartial(domain.PartialTranscript{Text: merged.Text, Language: merged.Language})
		}
	}
}

// TranscriptShrank flags a large regression in a cumulative transcript.
func TranscriptShrank(longest int, text string) bool {
	return longest >= 48 && utf8.RuneCountInString(text)*3 < longest*2
}

func (s *omlxStreamSession) Cancel() error {
	s.stop()
	<-s.done
	return nil
}

func (s *omlxStreamSession) Finish(ctx context.Context) (domain.Transcription, error) {
	trans, _, err := s.finish(ctx, true)
	return trans, err
}

func (s *omlxStreamSession) FinishIncremental(ctx context.Context) (domain.Transcription, bool, error) {
	return s.finish(ctx, false)
}

func (s *omlxStreamSession) finish(ctx context.Context, forceReplay bool) (domain.Transcription, bool, error) {
	s.stop()
	<-s.done
	// PushAudio rejects new input after stop. Wait for any in-flight push.
	s.mu.Lock()
	rate := s.audio.Format.SampleRate * s.audio.Format.Channels
	end := s.baseSample + len(s.audio.Samples)
	s.mu.Unlock()
	if rate <= 0 || s.lastSpeechSample == 0 || s.previewed < s.baseSample || s.previewed > end {
		return domain.Transcription{}, false, domain.ErrNoSpeech
	}
	if err := ctx.Err(); err != nil {
		return domain.Transcription{}, false, err
	}
	if !forceReplay && !s.forceFromStart && s.previewed > s.baseSample {
		activeEnd := activeAudioEnd(s.audio, s.baseSample, s.lastSpeechSample)
		tail := s.audio.Samples[s.previewed-s.baseSample : end-s.baseSample]
		if len(tail) == 0 || (activeEnd <= s.previewed && isPureSilence(tail)) {
			if strings.TrimSpace(s.last.Text) != "" && !TranscriptShrank(s.longest, s.last.Text) && strings.HasPrefix(s.last.Text, s.committedPrefix) {
				s.previewed = end
				if s.onPartial != nil {
					s.onPartial(domain.PartialTranscript{Text: s.last.Text, Language: s.last.Language, Final: true})
				}
				return s.last, true, nil
			}
		} else if targetEnd := end; targetEnd-s.previewed <= omlxMaxIncrementalTailSeconds*rate {
			s.mu.Lock()
			w := s.windowLocked(targetEnd, rate, false)
			s.mu.Unlock()
			if w.end > w.start {
				next, err := s.transcribe(ctx, w.clip)
				if err != nil {
					if ctx.Err() != nil {
						return domain.Transcription{}, false, err
					}
				} else if merged, _, ok := w.merge(s.last, next); ok && !TranscriptShrank(s.longest, merged.Text) && strings.HasPrefix(merged.Text, s.committedPrefix) {
					s.recordLocked(end, merged)
					if s.onPartial != nil {
						s.onPartial(domain.PartialTranscript{Text: merged.Text, Language: merged.Language, Final: true})
					}
					return merged, true, nil
				}
			}
		}
	}
	for s.previewed < end || s.forceFromStart {
		s.mu.Lock()
		s.skipSilenceLocked(end, rate)
		w := s.windowLocked(end, rate, true)
		s.mu.Unlock()
		if w.start > s.previewed || w.end <= w.start {
			return domain.Transcription{}, false, domain.ErrNoSpeech
		}
		next, err := s.transcribe(ctx, w.clip)
		if err != nil {
			return domain.Transcription{}, false, err
		}
		merged, _, ok := w.merge(s.last, next)
		if !ok || TranscriptShrank(s.longest, merged.Text) || !strings.HasPrefix(merged.Text, s.committedPrefix) {
			return domain.Transcription{}, false, domain.ErrNoSpeech
		}
		s.recordLocked(w.end, merged)
		s.forceFromStart = false
	}
	if s.previewed != end || s.last.Text == "" || TranscriptShrank(s.longest, s.last.Text) || !strings.HasPrefix(s.last.Text, s.committedPrefix) {
		return domain.Transcription{}, false, domain.ErrNoSpeech
	}
	if s.onPartial != nil {
		s.onPartial(domain.PartialTranscript{Text: s.last.Text, Language: s.last.Language, Final: true})
	}
	return s.last, false, nil
}
