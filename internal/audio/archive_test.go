package audio

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestArchiveStoreSavesLosslessAudio(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "audio")
	store := NewArchiveStore(dir)

	// Synthesize 2 seconds of 48 kHz stereo speech-like sine tone to verify
	// exact float samples and channel order.
	const (
		inRate   = 48000
		channels = 2
		seconds  = 2
	)
	frames := inRate * seconds
	samples := make([]float32, frames*channels)
	for i := range frames {
		v := float32(0.25 * math.Sin(2*math.Pi*440*float64(i)/inRate))
		samples[i*2] = v
		samples[i*2+1] = -v
	}

	path, err := store.Save(context.Background(), domain.AudioBuffer{
		Format:   domain.AudioFormat{SampleRate: inRate, Channels: channels},
		Samples:  samples,
		Duration: seconds * time.Second,
	})
	if err != nil {
		t.Fatalf("ArchiveStore.Save: %v", err)
	}
	if !strings.HasPrefix(path, dir+string(filepath.Separator)) {
		t.Fatalf("path = %q, want under %q", path, dir)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat archived file: %v", err)
	}
	if info.Size() == 0 {
		t.Fatalf("archived file is empty")
	}

	got, err := store.Load(t.Context(), path)
	if err != nil || got.Format.SampleRate != inRate || got.Format.Channels != channels || !slices.Equal(samples, got.Samples) {
		t.Fatal(got.Format, len(got.Samples), err)
	}
	if err := os.Truncate(path, info.Size()-8); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(t.Context(), path); err == nil {
		t.Fatal("accepted truncated recording")
	}
}

func TestArchiveStoreRejectsEmptyOrInvalidBuffer(t *testing.T) {
	store := NewArchiveStore(t.TempDir())
	if _, err := store.Save(context.Background(), domain.AudioBuffer{}); err == nil {
		t.Fatal("expected error for empty audio buffer")
	}
	if _, err := store.Save(context.Background(), domain.AudioBuffer{
		Format:  domain.AudioFormat{SampleRate: 0, Channels: 1},
		Samples: []float32{0.1, 0.2},
	}); err == nil {
		t.Fatal("expected error for invalid sample rate")
	}
}

func TestLongArchiveWithDroppedPreview(t *testing.T) {
	mic := &fakeCapture{}
	rec := fakeRecorder(mic)
	if err := rec.Start(t.Context(), domain.RecordingOptions{}); err != nil {
		t.Fatal(err)
	}
	// Leave the optional preview queue unread for the whole recording.
	samples := make([]float32, sampleRate)
	for second := range 600 {
		samples[0] = float32(second+1) / 600
		mic.push(samples)
	}
	buf, err := rec.Stop(t.Context())
	if err != nil || buf.Duration != 10*time.Minute || len(buf.Samples) != 600*sampleRate {
		t.Fatal(buf.Duration, err)
	}
	store := NewArchiveStore(t.TempDir())
	path, err := store.Save(t.Context(), buf)
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.Load(t.Context(), path)
	if err != nil || !slices.Equal(buf.Samples, got.Samples) {
		t.Fatal(got.Duration, err)
	}
	for second := range 600 {
		if got.Samples[second*sampleRate] != float32(second+1)/600 {
			t.Fatal("missing second", second)
		}
	}
}
