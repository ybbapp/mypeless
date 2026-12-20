//go:build darwin

package audio

import (
	"context"
	"math"
	"os/exec"

	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestDarwinCAFArchiveReadableByAVAudioPlayer(t *testing.T) {
	store := NewArchiveStore(t.TempDir())
	const (
		rate    = 16000
		seconds = 125
	)
	samples := make([]float32, rate*seconds)
	for i := range samples {
		samples[i] = float32(0.2 * math.Sin(2*math.Pi*330*float64(i)/rate))
	}

	path, err := store.Save(context.Background(), domain.AudioBuffer{
		Format:   domain.AudioFormat{SampleRate: rate, Channels: 1},
		Samples:  samples,
		Duration: seconds * time.Second,
	})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	dur, err := probeAudioFileDuration(path)
	if err != nil {
		t.Fatalf("probeAudioFileDuration: %v", err)
	}
	if dur < seconds-0.1 || dur > seconds+0.1 {
		t.Fatalf("probed duration = %.3fs, want ~125s", dur)
	}
}

func TestLegacyM4ARetranscriptionInput(t *testing.T) {
	store := NewArchiveStore(t.TempDir())
	samples := make([]float32, 16000*3)
	for i := range samples {
		samples[i] = float32(0.2 * math.Sin(2*math.Pi*330*float64(i)/16000))
	}
	path, err := store.Save(t.Context(), domain.AudioBuffer{Format: domain.AudioFormat{SampleRate: 16000, Channels: 1}, Samples: samples})
	if err != nil {
		t.Fatal(err)
	}
	legacy := path + ".m4a"
	if out, err := exec.CommandContext(t.Context(), "/usr/bin/afconvert", "-f", "m4af", "-d", "aac", path, legacy).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	got, err := store.Load(t.Context(), legacy)
	if err != nil || got.Duration < 2900*time.Millisecond || got.Duration > 3200*time.Millisecond || rms(got.Samples) < 0.05 {
		t.Fatal(got.Duration, err)
	}
}
