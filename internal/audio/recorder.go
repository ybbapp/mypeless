// Package audio captures microphone input and exposes optional live previews.
package audio

import (
	"context"
	"errors"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	sampleRate        = 16000
	maxConcurrentMics = 4
)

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

type trackCapture struct {
	id      string
	name    string
	capture capture
	samples []float32
	stopErr error
}

type recording struct {
	mu       sync.Mutex
	tracks   []*trackCapture
	selector *LiveSourceSelector
	timer    *time.Timer
	done     bool
	err      error

	preview chan domain.AudioChunk
	levels  chan float32
	limit   int
}

// NewRecorder creates a microphone recorder. It opens a device on Start.
func NewRecorder() domain.AudioRecorder {
	return &recorder{open: openMicrophone, devices: listDevices}
}

func (r *recorder) resolveTargets(ctx context.Context, requestedID string) []domain.AudioDevice {
	if requestedID != "" || r.devices == nil {
		return []domain.AudioDevice{{ID: requestedID, Name: requestedID}}
	}
	devs, err := r.devices(ctx)
	if err != nil || len(devs) == 0 {
		return []domain.AudioDevice{{ID: ""}}
	}
	var physical []domain.AudioDevice
	seen := make(map[string]struct{}, len(devs))
	// Put the system default first. Waking a secondary Continuity mic can block Start for seconds.
	for _, wantDefault := range []bool{true, false} {
		for _, d := range devs {
			if d.Virtual || d.Remote || (d.Continuity && !d.Default) || d.ID == "" || d.Default != wantDefault {
				continue
			}
			if _, dup := seen[d.ID]; dup {
				continue
			}
			seen[d.ID] = struct{}{}
			physical = append(physical, d)
			if len(physical) >= maxConcurrentMics {
				return physical
			}
		}
	}
	if len(physical) <= 1 {
		// Single or no physical device: keep default empty ID so CoreAudio uses system default directly.
		if len(physical) == 1 {
			return physical
		}
		return []domain.AudioDevice{{ID: ""}}
	}
	return physical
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

	targets := r.resolveTargets(ctx, opts.DeviceID)
	s := &recording{
		preview:  make(chan domain.AudioChunk, 128),
		levels:   make(chan float32, 8),
		selector: NewLiveSourceSelector(len(targets)),
	}
	if opts.MaxDuration > 0 {
		s.limit = int(opts.MaxDuration / (time.Second / sampleRate))
	} else {
		s.limit = -1
	}

	var firstErr error
	for _, target := range targets {
		if ctx.Err() != nil {
			firstErr = ctx.Err()
			break
		}
		idx := len(s.tracks)
		tc := &trackCapture{id: target.ID, name: target.Name}
		c, err := r.open(ctx, target.ID, func(samples []float32) {
			s.acceptTrack(idx, samples)
		})
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			if len(targets) > 1 {
				log.Printf("audio: skip input %q (%s): %v", target.Name, target.ID, err)
			}
			continue
		}
		tc.capture = c
		s.mu.Lock()
		s.tracks = append(s.tracks, tc)
		s.mu.Unlock()
		if err = ctx.Err(); err == nil {
			err = c.start()
		}
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			stopErr := c.stop()
			s.mu.Lock()
			s.tracks = s.tracks[:len(s.tracks)-1]
			s.mu.Unlock()
			if firstErr == nil {
				firstErr = errors.Join(err, stopErr)
			}
			if len(targets) > 1 {
				log.Printf("audio: start input %q (%s) failed: %v", target.Name, target.ID, err)
			}
			continue
		}
	}
	if len(s.tracks) == 0 {
		if firstErr == nil {
			firstErr = domain.ErrNotFound
		}
		return firstErr
	}
	if len(s.tracks) > 1 {
		names := make([]string, len(s.tracks))
		for i, tc := range s.tracks {
			names[i] = tc.name
		}
		log.Printf("audio: multi-mic local capture active across %d inputs: %v", len(s.tracks), names)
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

func (s *recording) acceptTrack(idx int, samples []float32) {
	if len(samples) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done || idx < 0 || idx >= len(s.tracks) {
		return
	}
	tc := s.tracks[idx]
	offset := len(tc.samples)
	if s.limit >= 0 {
		samples = samples[:min(len(samples), s.limit-offset)]
	}
	if len(samples) == 0 {
		return
	}
	tc.samples = append(tc.samples, samples...)

	emitPreview := len(s.tracks) == 1 || s.selector.Observe(idx, samples, time.Now())
	if emitPreview && len(s.preview) < cap(s.preview) {
		chunk := domain.AudioChunk{
			Format: format, Samples: append([]float32(nil), samples...), Offset: duration(offset),
		}
		select {
		case s.preview <- chunk:
		default:
		}
	}
	if emitPreview || len(s.tracks) == 1 {
		select {
		case s.levels <- rms(samples):
		default:
		}
	}
}

func (s *recording) finish() {
	s.mu.Lock()
	if s.done {
		s.mu.Unlock()
		return
	}
	if s.timer != nil {
		s.timer.Stop()
	}
	tracks := append([]*trackCapture(nil), s.tracks...)
	s.mu.Unlock()

	var stopErr error
	for _, tc := range tracks {
		if tc.capture != nil {
			tc.stopErr = tc.capture.stop()
			stopErr = errors.Join(stopErr, tc.stopErr)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done {
		return
	}
	// Prefer complete tracks. Keep damaged audio for recovery if all inputs failed.
	if stopErr != nil {
		var healthy []*trackCapture
		for _, tc := range tracks {
			if tc.stopErr == nil && len(tc.samples) > 0 {
				healthy = append(healthy, tc)
			}
		}
		if len(healthy) > 0 {
			log.Printf("audio: ignoring failed inputs: %v", stopErr)
			s.tracks = healthy
			stopErr = nil
		}
	}
	s.err = stopErr
	s.done = true
	close(s.preview)
	close(s.levels)
}

func (s *recording) bestSamples() []float32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.tracks) == 0 {
		return nil
	}
	if len(s.tracks) == 1 {
		return s.tracks[0].samples
	}
	bestIdx := 0
	bestQ := ScoreTrack(s.tracks[0].samples, sampleRate)
	for i := 1; i < len(s.tracks); i++ {
		q := ScoreTrack(s.tracks[i].samples, sampleRate)
		if q.Score > bestQ.Score || (q.Score == bestQ.Score && len(s.tracks[i].samples) > len(s.tracks[bestIdx].samples)) {
			bestIdx = i
			bestQ = q
		}
	}
	log.Printf("audio: selected local mic %q (score=%.2f, snr=%.1fdB, speech=%.0f%%) among %d inputs",
		s.tracks[bestIdx].name, bestQ.Score, bestQ.SNRdB, bestQ.ActiveRatio*100, len(s.tracks))
	return s.tracks[bestIdx].samples
}

func (r *recorder) Stop(ctx context.Context) (domain.AudioBuffer, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current == nil {
		return domain.AudioBuffer{}, ctx.Err()
	}
	// Release all microphones even if the caller's context expired.
	s := r.current
	s.finish()
	r.current = nil
	best := s.bestSamples()
	return domain.AudioBuffer{Format: format, Samples: best, Duration: duration(len(best))},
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
	if r.current == nil {
		return false
	}
	r.current.mu.Lock()
	defer r.current.mu.Unlock()
	return !r.current.done
}

func (r *recorder) ListDevices(ctx context.Context) ([]domain.AudioDevice, error) {
	return r.devices(ctx)
}

func duration(frames int) time.Duration {
	return time.Duration(frames) * (time.Second / sampleRate)
}
