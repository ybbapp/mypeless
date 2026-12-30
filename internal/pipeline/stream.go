package pipeline

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"hash"
	"log"
	"math"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/stt"
)

type dictationStream struct {
	pause *pauseChunker
	stop  context.CancelFunc
	done  chan struct{}

	mu      sync.Mutex
	session domain.StreamingSTTSession
	longest int
	pushed  int
	digest  hash.Hash
	format  domain.AudioFormat
}

// Hash PCM incrementally so confirming the selected track does not retain a second recording.
func hashPCM(h hash.Hash, samples []float32) {
	var block [4096]byte
	for len(samples) > 0 {
		n := min(len(samples), len(block)/4)
		for i, v := range samples[:n] {
			binary.LittleEndian.PutUint32(block[4*i:], math.Float32bits(v))
		}
		h.Write(block[:4*n])
		samples = samples[n:]
	}
}

func (s *dictationStream) matches(buf domain.AudioBuffer) bool {
	if s.format != buf.Format || s.pushed != len(buf.Samples) {
		return false
	}
	digest := sha256.New()
	hashPCM(digest, buf.Samples)
	return bytes.Equal(s.digest.Sum(nil), digest.Sum(nil))
}

func effectiveStreamOptions(settings domain.Settings, opts domain.TranscribeOptions) domain.TranscribeOptions {
	if opts.Config.Provider != domain.STTSGLangOmni {
		return opts
	}
	if strings.TrimSpace(opts.Config.Language) == "" && len(opts.Config.Languages) == 0 && settings.Language == domain.LanguageChinese {
		opts.Config.Language = "zh"
	}
	return opts
}

func (c *Controller) startDictationStream(rec *recordingSession, engine domain.StreamingSTTEngine, samples <-chan domain.AudioChunk) *dictationStream {
	ctx, stop := context.WithCancel(context.Background())
	ctx = c.withSTTMetricsObserver(ctx, rec.settings.STT, rec.engine, func() bool {
		return c.rec == rec && !rec.cancelled
	}, nil)
	stream := &dictationStream{digest: sha256.New(), stop: stop, done: make(chan struct{})}
	streamOpts := effectiveStreamOptions(rec.settings, rec.options)
	c.setCapsuleStageLocked(domain.StageSTTConnecting, sttStageDetail(rec.settings.STT, rec.engine))
	c.workersWg.Add(1)
	go func() {
		defer c.workersWg.Done()
		defer close(stream.done)
		clearConnecting := func() {
			c.mu.Lock()
			if c.rec == rec && !rec.stopping && !rec.cancelled && c.snapshot.Capsule.Stage == domain.StageSTTConnecting {
				c.setCapsuleStageLocked(domain.StageNone, "")
				c.publishLocked()
			}
			c.mu.Unlock()
		}
		session, err := engine.StartStream(ctx, streamOpts, func(partial domain.PartialTranscript) {
			stream.publishPartial(c, ctx, rec, partial)
		})
		stream.mu.Lock()
		if err != nil || session == nil || ctx.Err() != nil {
			stream.mu.Unlock()
			if session != nil {
				_ = session.Cancel()
			}
			clearConnecting()
			return
		}
		stream.session = session
		stream.mu.Unlock()
		clearConnecting()

		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return
			case chunk, ok := <-samples:
				if !ok {
					return
				}
				if stream.pushed > 0 && stream.format != chunk.Format {
					log.Printf("stt stream format changed (provider=%s, pushed_samples=%d, prev=%+v, next=%+v)",
						rec.options.Config.Provider, stream.pushed, stream.format, chunk.Format)
					stream.cancel()
					return
				}
				if err := session.PushAudio(chunk); err != nil {
					pushedSec := 0.0
					if rate := stream.format.SampleRate * stream.format.Channels; rate > 0 {
						pushedSec = float64(stream.pushed) / float64(rate)
					} else if rate := chunk.Format.SampleRate * chunk.Format.Channels; rate > 0 {
						pushedSec = float64(stream.pushed) / float64(rate)
					}
					log.Printf("stt stream push failed (provider=%s, pushed_samples=%d, pushed_sec=%.2f, chunk_samples=%d): %v",
						rec.options.Config.Provider, stream.pushed, pushedSec, len(chunk.Samples), err)
					stream.cancel()
					return
				}
				stream.format = chunk.Format
				stream.pushed += len(chunk.Samples)
				hashPCM(stream.digest, chunk.Samples)
			}
		}
	}()
	return stream
}

func (s *dictationStream) publishPartial(c *Controller, ctx context.Context, rec *recordingSession, partial domain.PartialTranscript) {
	if strings.TrimSpace(partial.Text) == "" {
		return
	}
	s.mu.Lock()
	s.longest = max(s.longest, utf8.RuneCountInString(partial.Text))
	s.mu.Unlock()
	var canvasTarget *canvasSession
	var canvasText string
	var canvasNow time.Time
	c.mu.Lock()
	if c.rec == rec && !rec.cancelled && ctx.Err() == nil {
		changed := partial.Text != rec.partial.Text
		if changed {
			now := c.now()
			rec.partial.Text = partial.Text
			rec.speechDetected = true
			rec.lastSpeechAt = now
			rec.lastPartialAt = now
		}
		if language := strings.TrimSpace(partial.Language); language != "" {
			rec.partial.Language = language
		}
		if changed && !rec.stopping {
			clearedStage := false
			if c.snapshot.Capsule.Stage == domain.StageSTTWaiting || c.snapshot.Capsule.Stage == domain.StageSTTConnecting {
				c.setCapsuleStageLocked(domain.StageNone, "")
				clearedStage = true
			}
			if rec.canvas != nil {
				canvasTarget = rec.canvas
				canvasText = partial.Text
				canvasNow = c.now()
				if language := strings.TrimSpace(partial.Language); language != "" {
					c.snapshot.Capsule.Language = language
				}
				if clearedStage {
					c.publishLocked()
				}
			} else if rec.live != nil {
				c.applyPartialLocked(rec)
				c.publishLocked()
				rec.live.notify()
			} else {
				c.applyPartialLocked(rec)
				c.publishLocked()
			}
		}
	}
	c.mu.Unlock()
	if canvasTarget != nil {
		canvasTarget.onPartial(canvasText, canvasNow)
	}
}

func dictationSTTPaths(settings domain.Settings, engine domain.STTEngine) (domain.StreamingSTTEngine, bool) {
	if engine == nil {
		return nil, false
	}
	if settings.LiveStreamingEnabled() {
		streaming, ok := engine.(domain.StreamingSTTEngine)
		if batch, ok := engine.(interface{ PreferBatch() bool }); ok && batch.PreferBatch() {
			streaming = nil
		}
		if ok && streaming != nil {
			return streaming, false
		}
	}
	return nil, settings.PauseChunkASREnabled()
}

// startPauseDictationLocked starts preview work with the same lifetime as the native stream.
func (c *Controller) startPauseDictationLocked(rec *recordingSession, samples <-chan domain.AudioChunk, onPartial func(domain.PartialTranscript)) *dictationStream {
	ctx, stop := context.WithCancel(context.Background())
	stream := &dictationStream{stop: stop}
	var publish func(domain.PartialTranscript)
	if rec.settings.LiveStreamingEnabled() {
		publish = func(partial domain.PartialTranscript) {
			rec.withPaperPartial(partial, func(frame domain.PartialTranscript) {
				stream.publishPartial(c, ctx, rec, frame)
				if onPartial != nil {
					onPartial(frame)
				}
			})
		}
	}
	stream.pause = newPauseChunker(ctx, rec.engine, effectiveStreamOptions(rec.settings, rec.options), samples, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.rec == rec && !rec.stopping && !rec.cancelled {
			c.snapshot.Capsule.PreparedChunks++
			c.snapshot.Capsule.PreparedChunkPulse++
			c.publishLocked()
		}
	}, publish)
	c.workersWg.Go(func() { <-stream.pause.done })
	return stream
}

func (s *dictationStream) isConnected() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	ok := s.session != nil
	s.mu.Unlock()
	return ok
}

func (s *dictationStream) cancel() {
	if s == nil {
		return
	}
	s.stop()
	s.mu.Lock()
	session := s.session
	s.session = nil
	s.mu.Unlock()
	if session != nil {
		_ = session.Cancel()
	}
}

func (s *dictationStream) finish(ctx context.Context, buf domain.AudioBuffer) (domain.Transcription, bool) {
	trans, streamed, _ := s.finishWithMode(ctx, buf, false)
	return trans, streamed
}

func (s *dictationStream) finishWithMode(ctx context.Context, buf domain.AudioBuffer, allowIncremental bool) (domain.Transcription, bool, bool) {
	if s == nil {
		return domain.Transcription{}, false, false
	}
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return domain.Transcription{}, false, false
	case <-timer.C:
		s.cancel()
		return domain.Transcription{}, false, false
	case <-s.done:
	}

	s.mu.Lock()
	session := s.session
	s.mu.Unlock()
	if session == nil || ctx.Err() != nil || !s.matches(buf) {
		s.cancel()
		return domain.Transcription{}, false, false
	}
	var (
		trans           domain.Transcription
		usedIncremental bool
		err             error
	)
	if allowIncremental {
		if inc, ok := session.(domain.IncrementalStreamingSTTSession); ok {
			trans, usedIncremental, err = inc.FinishIncremental(ctx)
		} else {
			trans, err = session.Finish(ctx)
		}
	} else {
		trans, err = session.Finish(ctx)
	}
	s.mu.Lock()
	shrank := stt.TranscriptShrank(s.longest, trans.Text)
	s.mu.Unlock()
	if err != nil || shrank || strings.TrimSpace(trans.Text) == "" {
		s.cancel()
		return domain.Transcription{}, false, false
	}
	s.mu.Lock()
	s.session = nil
	s.mu.Unlock()
	s.stop()
	return trans, true, usedIncremental
}

func (c *Controller) applyPartialLocked(rec *recordingSession) {
	if rec.canvas != nil {
		if rec.partial.Language != "" {
			c.snapshot.Capsule.Language = rec.partial.Language
		}
		return
	}
	if rec.partial.Text != "" {
		display := rec.partial.Text
		if rec.visual != nil && rec.visual.Count() > 0 {
			audioMS := int64(0)
			if !rec.startedAt.IsZero() {
				audioMS = max(int64(0), c.now().Sub(rec.startedAt).Milliseconds())
			}
			display = ProjectMarkersIntoTranscript(display, audioMS, rec.visual.Anchors())
		}
		c.snapshot.Capsule.PartialText = display
		if live := rec.live; live != nil && live.draft != "" {
			if rec.visual != nil && rec.visual.Count() > 0 {
				// Keep projected markers visible instead of letting an un-anchored live draft overwrite them.
				c.snapshot.Capsule.LiveRevision = nil
			} else {
				_, tail, keep := live.tails(rec.partial.Text)
				if !keep {
					// Display the revised raw text until the replacement is validated.
					c.snapshot.Capsule.LiveRevision = nil
				} else {
					if trimTrailingPunct(live.draft) != live.draft {
						tail = strings.TrimLeft(tail, livePunctuation)
					}
					c.snapshot.Capsule.PartialText = live.draft + tail
				}
			}
		}
	}
	if rec.partial.Language != "" {
		c.snapshot.Capsule.Language = rec.partial.Language
	}
}
