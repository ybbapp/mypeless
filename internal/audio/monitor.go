package audio

import (
	"context"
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
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.stopLocked()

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

	m.capture = c
	m.levels = levels
	m.done = done

	go func() {
		select {
		case <-ctx.Done():
			m.mu.Lock()
			if m.done == done {
				m.stopLocked()
			}
			m.mu.Unlock()
		case <-done:
		}
	}()

	return levels, nil
}

// Stop halts the active monitoring session, if any.
func (m *LevelMonitor) Stop() { m.StopAndWait() }

// StopAndWait serializes with Start and cancellation through the final callback.
func (m *LevelMonitor) StopAndWait() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopLocked()
}

func (m *LevelMonitor) stopLocked() {
	if m.capture == nil {
		return
	}
	_ = m.capture.stop()
	close(m.done)
	close(m.levels)
	m.capture, m.done, m.levels = nil, nil, nil
}
