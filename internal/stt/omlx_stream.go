package stt

import (
	"context"
	"math"
	"strings"
	"sync"
	"time"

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

	last      domain.Transcription
	previewed int
}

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
		session.mu.Unlock()
		rate := audio.Format.SampleRate * audio.Format.Channels
		count := len(audio.Samples)
		activeEnd := activeAudioEnd(audio, lastSpeech)
		if lastSpeech == 0 || sent >= activeEnd || count*2 < rate || (count-sent)*5 < rate*2 || session.ctx.Err() != nil {
			continue
		}
		sent = activeEnd
		audio.Samples = append([]float32(nil), audio.Samples[:activeEnd]...)
		ctx, cancel := context.WithTimeout(session.ctx, 8*time.Second)
		result, err := session.transcribe(ctx, audio)
		cancel()
		if err != nil || session.ctx.Err() != nil || strings.TrimSpace(result.Text) == "" {
			continue
		}
		changed := result.Text != session.last.Text
		session.last, session.previewed = result, activeEnd
		if changed && session.onPartial != nil {
			session.onPartial(domain.PartialTranscript{Text: result.Text, Language: result.Language})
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
	rate := audio.Format.SampleRate * audio.Format.Channels
	if result.Text == "" || (activeAudioEnd(audio, lastSpeech)-session.previewed)*20 >= rate*3 {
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
