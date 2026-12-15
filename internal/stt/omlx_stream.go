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
	lastSpeechSample int
	noiseFloor       float64

	last           domain.Transcription
	previewed      int
	forceFromStart bool
}

const omlxOverlapMs = 450

func (e *OMLX) StartStream(ctx context.Context, opts domain.TranscribeOptions, onPartial func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
	base, headers, err := e.connection(ctx, opts.Config)
	if err != nil {
		return nil, err
	}
	endpoint := endpointAt(base, "/v1", openAIRoute, openAIRoute)
	ctx, stop := context.WithCancel(ctx)
	session := &omlxStreamSession{
		ctx: ctx, stop: stop, done: make(chan struct{}), onPartial: onPartial,
		transcribe: func(ctx context.Context, audio domain.AudioBuffer) (domain.Transcription, error) {
			wav, err := EncodeWAV(audio)
			if err != nil {
				return domain.Transcription{}, err
			}
			return e.transcribeWAV(ctx, endpoint, headers, wav, opts)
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
	if rate <= 0 || len(chunk.Samples) > 300*rate-len(session.audio.Samples) {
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
			session.lastSpeechSample = len(session.audio.Samples)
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

func activeAudioEnd(audio domain.AudioBuffer, lastSpeechSample int) int {
	tailPad := audio.Format.SampleRate * audio.Format.Channels * 35 / 100
	return min(len(audio.Samples), lastSpeechSample+tailPad)
}

func overlapSamples(rate int) int {
	if rate <= 0 {
		return 0
	}
	return rate * omlxOverlapMs / 1000
}

// A failed seam or spoken correction needs the original audio context.
func (session *omlxStreamSession) windowStart(rate int) int {
	if session.forceFromStart {
		return 0
	}
	return max(0, session.previewed-overlapSamples(rate))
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
		audio, lastSpeech := session.audio, session.lastSpeechSample
		replay := session.forceFromStart
		session.mu.Unlock()
		rate := audio.Format.SampleRate * audio.Format.Channels
		count := len(audio.Samples)
		activeEnd := activeAudioEnd(audio, lastSpeech)
		if lastSpeech == 0 || (!replay && (sent >= activeEnd || count*2 < rate || (count-sent)*5 < rate*2)) || session.ctx.Err() != nil {
			continue
		}
		start := session.windowStart(rate)
		if start > activeEnd {
			start = 0
		}
		clip := audio
		clip.Samples = append([]float32(nil), audio.Samples[start:activeEnd]...)
		timeout := 8 * time.Second
		if replay {
			timeout = TranscriptionTimeout
		}
		ctx, cancel := context.WithTimeout(session.ctx, timeout)
		result, err := session.transcribe(ctx, clip)
		cancel()
		if err != nil || session.ctx.Err() != nil || strings.TrimSpace(result.Text) == "" {
			continue
		}
		fromStart := start == 0
		addition, aligned := result.Text, true
		if !fromStart {
			addition, aligned = takeNewText(session.last.Text, result.Text)
		}
		session.mu.Lock()
		if !aligned || (!fromStart && addition == "" && lastSpeech > session.previewed) {
			session.forceFromStart = true
			session.mu.Unlock()
			continue
		}
		text := result.Text
		if !fromStart {
			text = appendTranscript(session.last.Text, addition)
		}
		session.forceFromStart = !fromStart && spokenCorrection(addition)
		changed := text != session.last.Text
		session.last = domain.Transcription{Text: text, Language: result.Language}
		session.previewed = activeEnd
		session.mu.Unlock()
		sent = activeEnd
		if changed && session.onPartial != nil {
			session.onPartial(domain.PartialTranscript{Text: text, Language: result.Language})
		}
	}
}

func (session *omlxStreamSession) shutdown() (domain.AudioBuffer, int) {
	session.stop()
	<-session.done
	session.mu.Lock()
	defer session.mu.Unlock()
	audio := session.audio
	session.audio = domain.AudioBuffer{}
	return audio, session.lastSpeechSample
}

func (session *omlxStreamSession) Cancel() error {
	session.shutdown()
	return nil
}

func (session *omlxStreamSession) Finish(ctx context.Context) (domain.Transcription, error) {
	audio, lastSpeech := session.shutdown()
	if lastSpeech == 0 || len(audio.Samples) == 0 {
		return domain.Transcription{}, domain.ErrNoSpeech
	}
	if err := ctx.Err(); err != nil {
		return domain.Transcription{}, err
	}
	result := session.last
	if session.forceFromStart || result.Text == "" || lastSpeech > session.previewed {
		final, err := session.transcribe(ctx, audio)
		if err != nil {
			return domain.Transcription{}, err
		}
		result = final
	}
	if session.onPartial != nil {
		session.onPartial(domain.PartialTranscript{Text: result.Text, Language: result.Language, Final: true})
	}
	return result, nil
}
