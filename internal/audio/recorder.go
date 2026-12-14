// Package audio captures microphone input and exposes optional live previews.
package audio

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

const sampleRate = 16000

var format = domain.AudioFormat{SampleRate: sampleRate, Channels: 1}

type capture interface {
	// start may call accept before returning. stop waits for all callbacks.
	start() error
	stop() error
}

type openCapture func(ctx context.Context, deviceID string, accept func([]float32)) (capture, error)

type recorder struct {
	mu       sync.Mutex
	starting atomic.Bool
	open     openCapture
	devices  func(context.Context) ([]domain.AudioDevice, error)
	current  *recording
}

type recording struct {
	capture capture
	timer   *time.Timer
	done    bool
	err     error

	samples []float32
	preview chan domain.AudioChunk
	levels  chan float32
	limit   int
}

// NewRecorder creates a microphone recorder. It opens a device on Start.
func NewRecorder() domain.AudioRecorder {
	return &recorder{open: openMicrophone, devices: listDevices}
}

func (r *recorder) Start(ctx context.Context, opts domain.RecordingOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !r.starting.CompareAndSwap(false, true) {
		return domain.ErrBusy
	}
	defer r.starting.Store(false)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current != nil {
		return domain.ErrBusy
	}
	if opts.MaxDuration < 0 {
		return domain.ErrInvalidConfig
	}

	s := &recording{
		preview: make(chan domain.AudioChunk, 128),
		levels:  make(chan float32, 8),
	}
	if opts.MaxDuration > 0 {
		s.limit = int(opts.MaxDuration / (time.Second / sampleRate))
	} else {
		s.limit = -1
	}
	c, err := r.open(ctx, opts.DeviceID, s.accept)
	if err != nil {
		return err
	}
	s.capture = c
	if err = ctx.Err(); err == nil {
		err = c.start()
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return errors.Join(err, c.stop())
	}
	r.current = s
	if opts.MaxDuration > 0 {
		s.timer = time.AfterFunc(opts.MaxDuration, func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.current == s {
				s.finish()
			}
		})
	}
	return nil
}

func (s *recording) accept(samples []float32) {
	offset := len(s.samples)
	if s.limit >= 0 {
		samples = samples[:min(len(samples), s.limit-offset)]
	}
	if len(samples) == 0 {
		return
	}
	s.samples = append(s.samples, samples...)
	// Only the producer writes to these channels. If there is room now,
	// there will still be room when the copy is ready.
	if len(s.preview) < cap(s.preview) {
		chunk := domain.AudioChunk{
			Format: format, Samples: append([]float32(nil), samples...), Offset: duration(offset),
		}
		select {
		case s.preview <- chunk:
		default:
		}
	}
	select {
	case s.levels <- rms(samples):
	default:
	}
}

func (s *recording) finish() {
	if s.done {
		return
	}
	if s.timer != nil {
		s.timer.Stop()
	}
	s.err = s.capture.stop()
	s.done = true
	close(s.preview)
	close(s.levels)
}

func (r *recorder) Stop(ctx context.Context) (domain.AudioBuffer, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current == nil {
		return domain.AudioBuffer{}, ctx.Err()
	}
	// Release the microphone even if the caller's context expired.
	s := r.current
	s.finish()
	r.current = nil
	return domain.AudioBuffer{Format: format, Samples: s.samples, Duration: duration(len(s.samples))},
		errors.Join(s.err, ctx.Err())
}

func (r *recorder) Samples() <-chan domain.AudioChunk {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current == nil {
		return nil
	}
	return r.current.preview
}

func (r *recorder) LevelsChannel() <-chan float32 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current == nil {
		return nil
	}
	return r.current.levels
}

func (r *recorder) IsRecording() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.current != nil && !r.current.done
}

func (r *recorder) ListDevices(ctx context.Context) ([]domain.AudioDevice, error) {
	return r.devices(ctx)
}

func duration(frames int) time.Duration {
	return time.Duration(frames) * (time.Second / sampleRate)
}
