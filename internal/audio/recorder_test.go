package audio

import (
	"context"
	"errors"
	"math"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestResamplerPreservesPhaseAndMixesChannels(t *testing.T) {
	// Two 48 kHz stereo callbacks break the first 16 kHz frame in half.
	r := resampler{channels: 2, inRate: 48000}
	chunks := r.appendMono(nil, []float32{1, 0, 0, 0})
	if len(chunks) != 0 {
		t.Fatalf("output before a complete frame: %v", chunks)
	}
	chunks = r.appendMono(chunks, []float32{1, 0.5, -1, 1, 0, 1, 0, 1})
	if want := []float32{1.25 / 3, 1.0 / 3}; !slices.Equal(chunks, want) {
		t.Fatalf("frames = %v, want %v", chunks, want)
	}

	// Dividing a 44.1 kHz source into small callbacks must not cause drift.
	r = resampler{channels: 1, inRate: 44100}
	chunks = nil
	for range 441 {
		chunks = r.appendMono(chunks, make([]float32, 100))
	}
	if got := len(chunks); got != sampleRate {
		t.Fatalf("one second produced %d frames, want %d", got, sampleRate)
	}
}

func TestRMSClampsAndIgnoresNaN(t *testing.T) {
	if level := rms([]float32{-2, 2, float32(math.NaN()), 0}); math.Abs(float64(level)-math.Sqrt(0.5)) > 1e-6 {
		t.Fatalf("RMS = %f", level)
	}
	if level := rms(nil); level != 0 {
		t.Fatalf("RMS of empty input = %f", level)
	}
}

type fakeCapture struct {
	mu       sync.Mutex
	accept   func([]float32)
	running  bool
	startErr error
	stopErr  error
	stops    int
}

func (f *fakeCapture) start() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running = f.startErr == nil
	return f.startErr
}

func (f *fakeCapture) stop() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running = false
	f.stops++
	return f.stopErr
}

func (f *fakeCapture) push(samples []float32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.running {
		f.accept(samples)
	}
}

func fakeRecorder(mic *fakeCapture) *recorder {
	return &recorder{open: func(_ context.Context, _ string, accept func([]float32)) (capture, error) {
		mic.accept = accept
		return mic, nil
	}}
}

func TestRecorderKeepsCompleteAudioWithUnreadPreviews(t *testing.T) {
	mic := &fakeCapture{}
	r := fakeRecorder(mic)
	ctx := t.Context()
	r.open = func(_ context.Context, id string, accept func([]float32)) (capture, error) {
		if id != "USB-input" {
			t.Fatalf("device ID = %q", id)
		}
		mic.accept = accept
		return mic, nil
	}
	if err := r.Start(ctx, domain.RecordingOptions{DeviceID: "USB-input"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Start(ctx, domain.RecordingOptions{}); !errors.Is(err, domain.ErrBusy) {
		t.Fatalf("concurrent Start = %v", err)
	}
	previews, levels := r.Samples(), r.LevelsChannel()
	pushed := make(chan struct{})
	go func() {
		for range 1000 {
			mic.push([]float32{0.5, -0.5})
		}
		close(pushed)
	}()
	select {
	case <-pushed:
	case <-time.After(time.Second):
		t.Fatal("unread preview blocked capture")
	}
	buffer, err := r.Stop(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if mic.stops != 1 || r.IsRecording() || r.Samples() != nil || r.LevelsChannel() != nil {
		t.Fatal("Stop did not release the session")
	}
	if buffer.Format != (domain.AudioFormat{SampleRate: 16000, Channels: 1}) ||
		len(buffer.Samples) != 2000 || buffer.Duration != 125*time.Millisecond {
		t.Fatalf("buffer format %v, frames %d, duration %v", buffer.Format, len(buffer.Samples), buffer.Duration)
	}
	var i int
	for preview := range previews {
		if preview.Offset != duration(2*i) || !slices.Equal(preview.Samples, []float32{0.5, -0.5}) {
			t.Fatalf("preview %d: %+v", i, preview)
		}
		preview.Samples[0] = 0
		i++
	}
	if i != 128 || buffer.Samples[0] != 0.5 {
		t.Fatalf("previews = %d, complete buffer first sample = %v", i, buffer.Samples[0])
	}
	i = 0
	for level := range levels {
		if level != 0.5 {
			t.Fatalf("preview RMS = %v", level)
		}
		i++
	}
	if i != 8 {
		t.Fatalf("level updates = %d", i)
	}
}

func TestRecorderAutomaticallyStopsAndReturnsCappedAudio(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mic := &fakeCapture{}
		r := fakeRecorder(mic)
		ctx := t.Context()
		const limit = 20 * time.Millisecond
		if err := r.Start(ctx, domain.RecordingOptions{MaxDuration: limit}); err != nil {
			t.Fatal(err)
		}
		mic.push(make([]float32, 500))
		time.Sleep(limit)
		synctest.Wait()
		if r.IsRecording() || mic.stops != 1 {
			t.Fatal("duration limit did not release the microphone")
		}
		if err := r.Start(ctx, domain.RecordingOptions{}); !errors.Is(err, domain.ErrBusy) {
			t.Fatalf("Start before retrieving the finished buffer = %v", err)
		}
		buffer, err := r.Stop(ctx)
		if err != nil || buffer.Duration != limit || len(buffer.Samples) != 320 || mic.stops != 1 {
			t.Fatalf("Stop duration = %v, frames = %d, stops = %d, err = %v", buffer.Duration, len(buffer.Samples), mic.stops, err)
		}
		if err := r.Start(ctx, domain.RecordingOptions{}); err != nil {
			t.Fatal(err)
		}
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := r.Stop(cancelled); !errors.Is(err, context.Canceled) || mic.stops != 2 {
			t.Fatalf("Stop on cancelled context: %v, stops = %d", err, mic.stops)
		}
	})
}

func TestFailedStartCleansUpAndCanRetry(t *testing.T) {
	mic := &fakeCapture{startErr: domain.ErrPermissionRequired}
	r := fakeRecorder(mic)
	if err := r.Start(t.Context(), domain.RecordingOptions{}); !errors.Is(err, mic.startErr) || mic.stops != 1 || r.IsRecording() {
		t.Fatalf("failed Start: %v, stops = %d", err, mic.stops)
	}
	mic.startErr = nil
	if err := r.Start(t.Context(), domain.RecordingOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentStartReturnsBusyWhileOpening(t *testing.T) {
	mic := &fakeCapture{}
	r := fakeRecorder(mic)
	open := r.open
	opening, proceed := make(chan struct{}), make(chan struct{})
	r.open = func(ctx context.Context, id string, accept func([]float32)) (capture, error) {
		close(opening)
		<-proceed
		return open(ctx, id, accept)
	}
	ctx := t.Context()
	first := make(chan error, 1)
	go func() { first <- r.Start(ctx, domain.RecordingOptions{}) }()
	<-opening
	second := make(chan error, 1)
	go func() { second <- r.Start(ctx, domain.RecordingOptions{}) }()
	select {
	case err := <-second:
		close(proceed)
		if !errors.Is(err, domain.ErrBusy) {
			t.Fatalf("concurrent Start = %v", err)
		}
	case <-time.After(time.Second):
		close(proceed)
		t.Fatal("concurrent Start waited on a device that is still opening")
	}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if _, err := r.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestRecorderOpensSelectedInputs(t *testing.T) {
	builtin := domain.AudioDevice{ID: "builtin", Default: true}
	iphone := domain.AudioDevice{ID: "iphone", Continuity: true}
	for _, tc := range []struct {
		name      string
		devices   []domain.AudioDevice
		requested string
		want      []string
	}{
		{"skip non-default Continuity", []domain.AudioDevice{builtin, iphone}, "", []string{"builtin"}},
		{"explicit Continuity", []domain.AudioDevice{builtin, iphone}, "iphone", []string{"iphone"}},
		{"default Continuity", []domain.AudioDevice{{ID: "builtin"}, {ID: "iphone", Continuity: true, Default: true}}, "", []string{"iphone", "builtin"}},
		{"local microphones", []domain.AudioDevice{builtin, {ID: "usb"}}, "", []string{"builtin", "usb"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var opened []string
			r := &recorder{
				devices: func(context.Context) ([]domain.AudioDevice, error) {
					return tc.devices, nil
				},
				open: func(_ context.Context, id string, accept func([]float32)) (capture, error) {
					opened = append(opened, id)
					return &fakeCapture{accept: accept}, nil
				},
			}
			if err := r.Start(t.Context(), domain.RecordingOptions{DeviceID: tc.requested}); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(opened, tc.want) {
				t.Errorf("opened %q, want %q", opened, tc.want)
			}
			if _, err := r.Stop(t.Context()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRecorderCapturesMultipleLocalMicsAndSelectsHighestQuality(t *testing.T) {
	mics := map[string]*fakeCapture{
		"builtin": {},
		"usb":     {},
	}
	r := &recorder{
		devices: func(context.Context) ([]domain.AudioDevice, error) {
			return []domain.AudioDevice{
				{ID: "eqMac", Name: "eqMac", Virtual: true},
				{ID: "builtin", Name: "MacBook Mic", Default: true},
				{ID: "usb", Name: "USB Mic"},
			}, nil
		},
		open: func(_ context.Context, id string, accept func([]float32)) (capture, error) {
			m, ok := mics[id]
			if !ok {
				t.Fatalf("unexpected device opened: %q", id)
			}
			m.accept = accept
			return m, nil
		},
	}

	if err := r.Start(t.Context(), domain.RecordingOptions{}); err != nil {
		t.Fatal(err)
	}
	if !mics["builtin"].running || !mics["usb"].running {
		t.Fatalf("expected both physical mics running, got builtin=%v usb=%v", mics["builtin"].running, mics["usb"].running)
	}

	noisyFar := synthSpeechTrack(16000, 1.0, 0.03, 0.015, false)
	cleanClose := synthSpeechTrack(16000, 1.0, 0.25, 0.002, false)
	mics["builtin"].push(noisyFar)
	mics["usb"].push(cleanClose)

	buf, err := r.Stop(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if mics["builtin"].stops != 1 || mics["usb"].stops != 1 {
		t.Fatalf("expected both mics stopped, got stops=%d/%d", mics["builtin"].stops, mics["usb"].stops)
	}
	if !slices.Equal(buf.Samples, cleanClose) {
		t.Fatalf("expected recorder to pick higher-quality USB track")
	}
}

func TestConcurrentStartupAndTrackFailure(t *testing.T) {
	first := &fakeCapture{}
	broken := &fakeCapture{stopErr: errors.New("render failed")}
	pushed := make(chan struct{})
	r := &recorder{devices: func(context.Context) ([]domain.AudioDevice, error) {
		return []domain.AudioDevice{{ID: "first"}, {ID: "failed-start"}, {ID: "broken"}}, nil
	}, open: func(_ context.Context, id string, accept func([]float32)) (capture, error) {
		switch id {
		case "first":
			first.accept = accept
			return first, nil
		case "failed-start":
			go func() {
				defer close(pushed)
				for range 1000 {
					first.push([]float32{.2})
				}
			}()
			return &fakeCapture{startErr: errors.New("busy")}, nil
		default:
			broken.accept = accept
			return broken, nil
		}
	}}
	if err := r.Start(t.Context(), domain.RecordingOptions{}); err != nil {
		t.Fatal(err)
	}
	<-pushed
	broken.push(synthSpeechTrack(16000, 1, .25, .002, false))
	got, err := r.Stop(t.Context())
	if err != nil || len(got.Samples) != 1000 || got.Samples[0] != .2 {
		t.Fatalf("got %d samples, %v", len(got.Samples), err)
	}
}
