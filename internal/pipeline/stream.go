package pipeline

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

type dictationStream struct {
	stop context.CancelFunc
	done chan struct{}

	mu      sync.Mutex
	session domain.StreamingSTTSession
	pushed  int
}

func (c *Controller) startDictationStream(rec *recordingSession, engine domain.StreamingSTTEngine, samples <-chan domain.AudioChunk) *dictationStream {
	ctx, stop := context.WithCancel(context.Background())
	stream := &dictationStream{stop: stop, done: make(chan struct{})}
	c.workersWg.Add(1)
	go func() {
		defer c.workersWg.Done()
		defer close(stream.done)
		session, err := engine.StartStream(ctx, rec.options, func(partial domain.PartialTranscript) {
			if strings.TrimSpace(partial.Text) == "" {
				return
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.rec == rec && !rec.cancelled && ctx.Err() == nil {
				changed := partial.Text != rec.partial.Text
				if changed {
					rec.partial.Text = partial.Text
					rec.speechDetected = true
					rec.lastSpeechAt = c.now()
				}
				if language := strings.TrimSpace(partial.Language); language != "" {
					rec.partial.Language = language
				}
				if changed && rec.live != nil && !rec.stopping {
					if !strings.HasPrefix(partial.Text, rec.live.appliedRaw) {
						rec.live.appliedRaw, rec.live.draft = "", ""
						c.snapshot.Capsule.LiveRevision = nil
					}
					c.applyPartialLocked(rec)
					c.publishLocked()
					select {
					case rec.live.wake <- struct{}{}:
					default:
					}
				}
			}
		})
		stream.mu.Lock()
		if err != nil || session == nil || ctx.Err() != nil {
			stream.mu.Unlock()
			if session != nil {
				_ = session.Cancel()
			}
			return
		}
		stream.session = session
		stream.mu.Unlock()

		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return
			case chunk, ok := <-samples:
				if !ok {
					return
				}
				if err := session.PushAudio(chunk); err != nil {
					stream.cancel()
					return
				}
				stream.pushed += len(chunk.Samples)
			}
		}
	}()
	return stream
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
	if s == nil {
		return domain.Transcription{}, false
	}
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return domain.Transcription{}, false
	case <-timer.C:
		s.cancel()
		return domain.Transcription{}, false
	case <-s.done:
	}

	s.mu.Lock()
	session := s.session
	s.mu.Unlock()
	if session == nil || s.pushed != len(buf.Samples) || ctx.Err() != nil {
		s.cancel()
		return domain.Transcription{}, false
	}
	trans, err := session.Finish(ctx)
	if err != nil || strings.TrimSpace(trans.Text) == "" {
		s.cancel()
		return domain.Transcription{}, false
	}
	s.mu.Lock()
	s.session = nil
	s.mu.Unlock()
	s.stop()
	return trans, true
}

func (c *Controller) applyPartialLocked(rec *recordingSession) {
	if rec.partial.Text != "" {
		c.snapshot.Capsule.PartialText = rec.partial.Text
		if live := rec.live; live != nil && strings.HasPrefix(rec.partial.Text, live.appliedRaw) {
			c.snapshot.Capsule.PartialText = live.draft + rec.partial.Text[len(live.appliedRaw):]
		}
	}
	if rec.partial.Language != "" {
		c.snapshot.Capsule.Language = rec.partial.Language
	}
}
