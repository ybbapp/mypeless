package phonemic

import (
	"context"
	"encoding/binary"
	"math"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"

	"github.com/ybbapp/mypeless/internal/domain"
)

var pcmFormat = domain.AudioFormat{SampleRate: sampleRate, Channels: 1}

const samplePeriod = time.Second / sampleRate

type recording struct {
	data    []float32
	samples chan domain.AudioChunk
	levels  chan float32
	timer   *time.Timer
	limit   int
	done    bool
}

func (r *recording) finish() {
	if r.done {
		return
	}
	r.done = true
	if r.timer != nil {
		r.timer.Stop()
	}
	close(r.samples)
	close(r.levels)
}

func (s *Service) receivePCM(room *pairing, p *peer, dc *webrtc.DataChannel, data []byte) {
	if len(data) == 0 || len(data)%2 != 0 {
		return
	}
	samples := make([]float32, len(data)/2)
	var sum float64
	for i := range samples {
		v := float32(int16(binary.LittleEndian.Uint16(data[i*2:]))) / 32768
		samples[i] = v
		sum += float64(v * v)
	}
	level := float32(math.Sqrt(sum / float64(len(samples))))
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.room != room || room.peer != p || p.pcm != dc || !s.state.Connected || s.state.Muted {
		return
	}
	s.lastPCM = now
	s.state.Packets++
	s.state.Level = level
	for ch := range s.monitors {
		sendLatest(ch, level)
	}
	if r := s.recording; r != nil && !r.done {
		offset := len(r.data)
		if r.limit >= 0 {
			samples = samples[:min(len(samples), r.limit-offset)]
		}
		if len(samples) > 0 {
			r.data = append(r.data, samples...)
			sendLatest(r.samples, domain.AudioChunk{Format: pcmFormat, Samples: samples, Offset: time.Duration(offset) * samplePeriod})
			sendLatest(r.levels, level)
		}
		if r.limit >= 0 && len(r.data) == r.limit {
			r.finish()
		}
	}
}

// silenceLocked updates displays when the phone mutes or stops sending PCM.
func (s *Service) silenceLocked() {
	s.state.Level = 0
	for ch := range s.monitors {
		sendLatest(ch, float32(0))
	}
	if r := s.recording; r != nil && !r.done {
		sendLatest(r.levels, float32(0))
	}
}

func (s *Service) Start(ctx context.Context, opts domain.RecordingOptions) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if opts.MaxDuration < 0 {
		return domain.ErrInvalidConfig
	}
	if s.recording != nil {
		return domain.ErrBusy
	}
	if !s.state.Connected {
		return errDisconnected
	}
	r := &recording{
		samples: make(chan domain.AudioChunk, 8),
		levels:  make(chan float32, 8),
		limit:   -1,
	}
	if opts.MaxDuration > 0 {
		r.limit = int(opts.MaxDuration / samplePeriod)
		r.timer = time.AfterFunc(opts.MaxDuration, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			r.finish()
		})
	}
	s.recording = r
	return nil
}

func (s *Service) Stop(ctx context.Context) (domain.AudioBuffer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.recording
	if r == nil {
		return domain.AudioBuffer{}, ctx.Err()
	}
	r.finish()
	s.recording = nil
	return domain.AudioBuffer{Format: pcmFormat, Samples: r.data, Duration: time.Duration(len(r.data)) * samplePeriod}, ctx.Err()
}

func (s *Service) Samples() <-chan domain.AudioChunk {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.recording == nil {
		return nil
	}
	return s.recording.samples
}

func (s *Service) LevelsChannel() <-chan float32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.recording == nil {
		return nil
	}
	return s.recording.levels
}

func (s *Service) IsRecording() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recording != nil && !s.recording.done
}

func (s *Service) ListDevices(ctx context.Context) ([]domain.AudioDevice, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !s.Snapshot().Connected {
		return nil, nil
	}
	return []domain.AudioDevice{{ID: DeviceID, Name: "Phone WebRTC Mic", Default: true, Remote: true}}, nil
}

func (s *Service) monitor(ctx context.Context) (<-chan float32, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if !s.state.Connected {
		return nil, nil, errDisconnected
	}
	ch := make(chan float32, 8)
	s.monitors[ch] = struct{}{}
	stop := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, exists := s.monitors[ch]; exists {
			delete(s.monitors, ch)
			close(ch)
		}
	}
	cancel := context.AfterFunc(ctx, stop)
	return ch, func() {
		cancel()
		stop()
	}, nil
}

func (s *Service) closeMonitorsLocked() {
	for ch := range s.monitors {
		delete(s.monitors, ch)
		close(ch)
	}
}

type deviceLister interface {
	ListDevices(context.Context) ([]domain.AudioDevice, error)
}

type deviceRouter struct {
	devices deviceLister
	phone   *Service
}

func hasLocalMic(devices []domain.AudioDevice) bool {
	for _, dev := range devices {
		if !dev.Virtual {
			return true
		}
	}
	return false
}

func (r deviceRouter) usePhone(ctx context.Context, id string) bool {
	if id != "" {
		return id == DeviceID
	}
	if !r.phone.Snapshot().Connected {
		return false
	}
	devs, _ := r.devices.ListDevices(ctx)
	return !hasLocalMic(devs)
}

type routerRecorder struct {
	deviceRouter
	local  domain.AudioRecorder
	mu     sync.Mutex
	active domain.AudioRecorder
}

func NewRouterRecorder(local domain.AudioRecorder, phone *Service) domain.AudioRecorder {
	return &routerRecorder{deviceRouter: deviceRouter{devices: local, phone: phone}, local: local}
}

func (r *routerRecorder) ListDevices(ctx context.Context) ([]domain.AudioDevice, error) {
	local, localErr := r.devices.ListDevices(ctx)
	phone, err := r.phone.ListDevices(ctx)
	if err != nil {
		return nil, err
	}
	if len(phone) == 0 {
		return local, localErr
	}
	local = append([]domain.AudioDevice(nil), local...)
	phone[0].Default = !hasLocalMic(local)
	if phone[0].Default {
		for i := range local {
			local[i].Default = false
		}
	}
	return append(local, phone...), nil
}

func (r *routerRecorder) Start(ctx context.Context, opts domain.RecordingOptions) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active != nil {
		return domain.ErrBusy
	}
	rec := r.local
	if r.usePhone(ctx, opts.DeviceID) {
		rec = r.phone
	}
	if err := rec.Start(ctx, opts); err != nil {
		return err
	}
	r.active = rec
	return nil
}

func (r *routerRecorder) Stop(ctx context.Context) (domain.AudioBuffer, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active == nil {
		return domain.AudioBuffer{}, ctx.Err()
	}
	buf, err := r.active.Stop(ctx)
	r.active = nil
	return buf, err
}

func (r *routerRecorder) Samples() <-chan domain.AudioChunk {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active == nil {
		return nil
	}
	return r.active.Samples()
}

func (r *routerRecorder) LevelsChannel() <-chan float32 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active == nil {
		return nil
	}
	return r.active.LevelsChannel()
}

func (r *routerRecorder) IsRecording() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active != nil && r.active.IsRecording()
}

type LevelMonitor interface {
	Start(context.Context, string) (<-chan float32, error)
	Stop()
}

type LocalLevelMonitor interface {
	LevelMonitor
	deviceLister
}

type routerLevelMonitor struct {
	deviceRouter
	localMonitor LevelMonitor
	mu           sync.Mutex
	stop         func()
}

// NewRouterLevelMonitor uses the same device-selection rules as the recorder.
func NewRouterLevelMonitor(local LocalLevelMonitor, phone *Service) LevelMonitor {
	return &routerLevelMonitor{deviceRouter: deviceRouter{devices: local, phone: phone}, localMonitor: local}
}

func (r *routerLevelMonitor) Start(ctx context.Context, id string) (<-chan float32, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.stopLocked()
	if r.usePhone(ctx, id) {
		levels, stop, err := r.phone.monitor(ctx)
		r.stop = stop
		return levels, err
	}
	levels, err := r.localMonitor.Start(ctx, id)
	if err == nil {
		r.stop = r.localMonitor.Stop
	}
	return levels, err
}

func (r *routerLevelMonitor) Stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopLocked()
}

func (r *routerLevelMonitor) stopLocked() {
	if r.stop != nil {
		r.stop()
		r.stop = nil
	}
}
