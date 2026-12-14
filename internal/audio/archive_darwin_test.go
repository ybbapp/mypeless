//go:build darwin

package audio

import (
	"context"
	"math"
	"os"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestDarwinM4AArchiveReadableByAVAudioPlayer(t *testing.T) {
	store := NewArchiveStore(t.TempDir())
	const (
		rate    = 16000
		seconds = 10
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

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Size() >= 40*1024 {
		t.Fatalf("10s M4A size = %d bytes, want < 40KB", info.Size())
	}

	dur, err := probeAudioFileDuration(path)
	if err != nil {
		t.Fatalf("probeAudioFileDuration: %v", err)
	}
	if dur < 9.5 || dur > 10.5 {
		t.Fatalf("probed duration = %.3fs, want ~10.0s", dur)
	}
}
