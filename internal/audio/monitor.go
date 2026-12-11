package audio

import (
	"context"
	"errors"
	"sync"

	"github.com/ybbapp/mypeless/internal/domain"
)

// LevelMonitor opens a microphone exclusively to stream normalized live input
// energy levels [0, 1] for UI diagnostics without retaining recorded audio.
type LevelMonitor struct {
	mu      sync.Mutex
	open    openCapture
	capture capture
	levels  chan float32
	done    chan struct{}
}

// NewLevelMonitor creates a real-time microphone level monitor.
func NewLevelMonitor() *LevelMonitor {
	return &LevelMonitor{open: openMicrophone}
}

// ListDevices returns the local inputs that this monitor can open.
func (m *LevelMonitor) ListDevices(ctx context.Context) ([]domain.AudioDevice, error) {
	return listDevices(ctx)
}

// Start begins monitoring deviceID (empty for system default) and returns a
// channel of normalized [0, 1] RMS levels. Any previous monitoring session is
// stopped first. The monitor also stops automatically when ctx is cancelled.
func (m *LevelMonitor) Start(ctx context.Context, deviceID string) (<-chan float32, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.Stop()

	levels := make(chan float32, 8)
	done := make(chan struct{})

	accept := func(samples []float32) {
		if len(samples) == 0 {
			return
		}
		select {
		case levels <- rms(samples):
		default:
		}
	}

	c, err := m.open(ctx, deviceID, accept)
	if err != nil {
		close(levels)
		close(done)
		return nil, err
	}
	if err := c.start(); err != nil {
		_ = c.stop()
		close(levels)
		close(done)
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = c.stop()
		close(levels)
		close(done)
		return nil, err
	}

	m.mu.Lock()
	m.capture = c
	m.levels = levels
	m.done = done
	m.mu.Unlock()

	go func() {
		select {
		case <-ctx.Done():
			m.stopSession(c, levels, done)
		case <-done:
		}
	}()

	return levels, nil
}

// Stop halts the active monitoring session, if any.
func (m *LevelMonitor) Stop() {
	m.mu.Lock()
	c, levels, done := m.capture, m.levels, m.done
	m.capture, m.levels, m.done = nil, nil, nil
	m.mu.Unlock()
	if c == nil {
		return
	}
	_ = errors.Join(c.stop())
	close(done)
	close(levels)
}

func (m *LevelMonitor) stopSession(target capture, levels chan float32, done chan struct{}) {
	m.mu.Lock()
	if m.capture != target {
		m.mu.Unlock()
		return
	}
	m.capture, m.levels, m.done = nil, nil, nil
	m.mu.Unlock()
	_ = target.stop()
	close(done)
	close(levels)
}
