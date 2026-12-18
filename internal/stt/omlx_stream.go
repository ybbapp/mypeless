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

var _ domain.StreamingSTTEngine = (*OMLX)(nil)

type omlxStreamSession struct {
	ctx        context.Context
	stop       context.CancelFunc
	done       chan struct{}
	transcribe func(context.Context, domain.AudioBuffer) (domain.Transcription, error)
	onPartial  func(domain.PartialTranscript)

	mu               sync.Mutex
	audio            domain.AudioBuffer
	baseSample       int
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
	omlxOverlapMs        = 450
	omlxMaxReplaySeconds = 25
	omlxMaxBufferSeconds = 90
	omlxTrimKeepSeconds  = 45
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
	maxBuf := omlxMaxBufferSeconds * rate
	keep := omlxTrimKeepSeconds * rate
	if len(session.audio.Samples) > maxBuf && keep > 0 && len(session.audio.Samples) > keep {
		drop := len(session.audio.Samples) - keep
		copy(session.audio.Samples, session.audio.Samples[drop:])
		session.audio.Samples = session.audio.Samples[:keep]
		session.baseSample += drop
		if session.previewed < session.baseSample {
			session.previewed = session.baseSample
		}
		session.pruneCheckpointsLocked(session.baseSample)
	}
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

func overlapSamples(rate int) int {
	if rate <= 0 {
		return 0
	}
	return rate * omlxOverlapMs / 1000
}

func (session *omlxStreamSession) pruneCheckpointsLocked(baseSample int) {
	keepFrom := 0
	for i, cp := range session.checkpoints {
		if cp.sample <= baseSample {
			keepFrom = i
		} else {
			break
		}
	}
	if keepFrom > 0 {
		copy(session.checkpoints, session.checkpoints[keepFrom:])
		session.checkpoints = session.checkpoints[:len(session.checkpoints)-keepFrom]
	}
}

func (session *omlxStreamSession) recordCheckpointLocked(sample, replaceAfter int, text string) {
	for len(session.checkpoints) > 0 && session.checkpoints[len(session.checkpoints)-1].sample > replaceAfter {
		session.checkpoints = session.checkpoints[:len(session.checkpoints)-1]
	}
	if len(session.checkpoints) > 0 && session.checkpoints[len(session.checkpoints)-1].sample == sample {
		session.checkpoints[len(session.checkpoints)-1].text = text
		return
	}
	session.checkpoints = append(session.checkpoints, streamCheckpoint{sample: sample, text: text})
}

func selectReplayCheckpoint(baseSample, targetStart int, checkpoints []streamCheckpoint) (int, string) {
	if targetStart <= 0 {
		return 0, ""
	}
	var chosen streamCheckpoint
	for _, cp := range checkpoints {
		if cp.sample <= targetStart {
			chosen = cp
		} else {
			break
		}
	}
	if chosen.sample < baseSample {
		return baseSample, chosen.text
	}
	return chosen.sample, chosen.text
}

// computeStreamWindow selects the absolute start sample and the committed prefix
// for the next transcription request, capping replay windows to omlxMaxReplaySeconds.
func computeStreamWindow(baseSample, activeEnd, previewed int, forceReplay bool, rate int, currentText string, checkpoints []streamCheckpoint) (start int, prefix string, replay bool) {
	if forceReplay {
		maxReplay := omlxMaxReplaySeconds * rate
		targetStart := baseSample
		if maxReplay > 0 && activeEnd-maxReplay > targetStart {
			targetStart = activeEnd - maxReplay
		}
		if targetStart == 0 {
			return 0, "", true
		}
		cpStart, cpText := selectReplayCheckpoint(baseSample, targetStart, checkpoints)
		if cpStart == 0 && baseSample > 0 {
			cpStart = baseSample
		}
		if cpStart > activeEnd {
			cpStart = baseSample
		}
		return cpStart, cpText, true
	}
	start = max(baseSample, previewed-overlapSamples(rate))
	if start > activeEnd {
		start = baseSample
	}
	if start == 0 {
		return 0, "", false
	}
	return start, currentText, false
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func mergeStreamResult(start int, prefix string, replay bool, current, next domain.Transcription) (domain.Transcription, string, bool) {
	if start == 0 {
		return next, next.Text, true
	}
	addition, aligned := takeNewText(prefix, next.Text)
	if aligned {
		return domain.Transcription{
			Text:     appendTranscript(prefix, addition),
			Language: firstNonEmpty(next.Language, current.Language),
		}, addition, true
	}
	if replay {
		// Bounded replay started at a checkpoint boundary without overlap;
		// append directly to the committed prefix so we don't loop on forceFromStart.
		return domain.Transcription{
			Text:     appendTranscript(prefix, next.Text),
			Language: firstNonEmpty(next.Language, current.Language),
		}, next.Text, true
	}
	return domain.Transcription{}, "", false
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
	runes := []rune(prev)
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

func (session *omlxStreamSession) preview(interval time.Duration) {
	defer close(session.done)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	sent := 0
	for {
		select {
		case <-session.ctx.Done():
			return
		case <-ticker.C:
		}
		session.mu.Lock()
		audio := session.audio
		baseSample := session.baseSample
		lastSpeech := session.lastSpeechSample
		replay := session.forceFromStart
		previewed := session.previewed
		current := session.last
		checkpoints := append([]streamCheckpoint(nil), session.checkpoints...)
		session.mu.Unlock()
		rate := audio.Format.SampleRate * audio.Format.Channels
		totalSamples := baseSample + len(audio.Samples)
		activeEnd := activeAudioEnd(audio, baseSample, lastSpeech)
		if sent < baseSample {
			sent = baseSample
		}
		if lastSpeech == 0 || activeEnd <= baseSample || (!replay && (sent >= activeEnd || totalSamples*2 < rate || (totalSamples-sent)*5 < rate*2)) || session.ctx.Err() != nil {
			continue
		}
		start, prefixText, isReplay := computeStreamWindow(baseSample, activeEnd, previewed, replay, rate, current.Text, checkpoints)
		if activeEnd <= start {
			continue
		}
		clip := audio
		clip.Samples = append([]float32(nil), audio.Samples[start-baseSample:activeEnd-baseSample]...)
		timeout := 8 * time.Second
		if isReplay {
			timeout = TranscriptionTimeout
		}
		ctx, cancel := context.WithTimeout(session.ctx, timeout)
		result, err := session.transcribe(ctx, clip)
		cancel()
		if err != nil || session.ctx.Err() != nil || strings.TrimSpace(result.Text) == "" {
			continue
		}
		merged, addition, aligned := mergeStreamResult(start, prefixText, isReplay, current, result)
		session.mu.Lock()
		if !aligned || (start > 0 && !isReplay && addition == "" && lastSpeech > session.previewed) {
			session.forceFromStart = true
			session.mu.Unlock()
			continue
		}
		session.forceFromStart = !isReplay && start > 0 && spokenCorrection(addition)
		changed := merged.Text != session.last.Text
		session.last = merged
		session.previewed = activeEnd
		replaceAfter := activeEnd - 1
		if isReplay {
			replaceAfter = start
		}
		session.recordCheckpointLocked(activeEnd, replaceAfter, merged.Text)
		session.mu.Unlock()
		sent = activeEnd
		if changed && session.onPartial != nil {
			session.onPartial(domain.PartialTranscript{Text: merged.Text, Language: merged.Language})
		}
	}
}

func (session *omlxStreamSession) shutdown() (domain.AudioBuffer, int, int, int, bool, domain.Transcription, []streamCheckpoint) {
	session.stop()
	<-session.done
	session.mu.Lock()
	defer session.mu.Unlock()
	audio := session.audio
	session.audio = domain.AudioBuffer{}
	checkpoints := append([]streamCheckpoint(nil), session.checkpoints...)
	session.checkpoints = nil
	return audio, session.baseSample, session.lastSpeechSample, session.previewed, session.forceFromStart, session.last, checkpoints
}

func (session *omlxStreamSession) Cancel() error {
	session.shutdown()
	return nil
}

func (session *omlxStreamSession) Finish(ctx context.Context) (domain.Transcription, error) {
	audio, baseSample, lastSpeech, previewed, forceFromStart, result, checkpoints := session.shutdown()
	if lastSpeech == 0 || (len(audio.Samples) == 0 && strings.TrimSpace(result.Text) == "") {
		return domain.Transcription{}, domain.ErrNoSpeech
	}
	if err := ctx.Err(); err != nil {
		return domain.Transcription{}, err
	}
	if forceFromStart || result.Text == "" || lastSpeech > previewed {
		rate := audio.Format.SampleRate * audio.Format.Channels
		maxReplay := omlxMaxReplaySeconds * rate
		if baseSample == 0 && (maxReplay <= 0 || len(audio.Samples) <= maxReplay) {
			final, err := session.transcribe(ctx, audio)
			if err != nil {
				return domain.Transcription{}, err
			}
			result = final
		} else {
			end := activeAudioEnd(audio, baseSample, lastSpeech)
			if end > baseSample {
				start, prefixText, isReplay := computeStreamWindow(baseSample, end, previewed, forceFromStart, rate, result.Text, checkpoints)
				if end > start {
					clip := audio
					clip.Samples = append([]float32(nil), audio.Samples[start-baseSample:end-baseSample]...)
					final, err := session.transcribe(ctx, clip)
					if err != nil {
						return domain.Transcription{}, err
					}
					if strings.TrimSpace(final.Text) != "" {
						if merged, _, aligned := mergeStreamResult(start, prefixText, isReplay, result, final); aligned {
							result = merged
						} else {
							rStart, rPrefix, _ := computeStreamWindow(baseSample, end, previewed, true, rate, result.Text, checkpoints)
							if rStart < start && end > rStart {
								rClip := audio
								rClip.Samples = append([]float32(nil), audio.Samples[rStart-baseSample:end-baseSample]...)
								rFinal, rErr := session.transcribe(ctx, rClip)
								if rErr != nil {
									return domain.Transcription{}, rErr
								}
								if strings.TrimSpace(rFinal.Text) != "" {
									if rMerged, _, ok := mergeStreamResult(rStart, rPrefix, true, result, rFinal); ok {
										result = rMerged
									}
								}
							} else {
								result = domain.Transcription{
									Text:     appendTranscript(prefixText, final.Text),
									Language: firstNonEmpty(final.Language, result.Language),
								}
							}
						}
					}
				}
			}
		}
	}
	if session.onPartial != nil {
		session.onPartial(domain.PartialTranscript{Text: result.Text, Language: result.Language, Final: true})
	}
	return result, nil
}
