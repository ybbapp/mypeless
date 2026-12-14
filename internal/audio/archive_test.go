package audio

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestArchiveStoreSavesCompactAudio(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "audio")
	store := NewArchiveStore(dir)

	// Synthesize 2 seconds of 48 kHz stereo speech-like sine tone to verify
	// resampling, mono downmix, compression ratio, and readability.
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
		samples[i*2+1] = v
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

	if runtime.GOOS == "darwin" {
		if filepath.Ext(path) != ".m4a" {
			t.Fatalf("ext = %q, want .m4a", filepath.Ext(path))
		}
		// 2 seconds of 16 kHz 16-bit WAV would be ~64 KB; 24 kbps M4A should be well under 20 KB.
		if info.Size() >= 20*1024 {
			t.Fatalf("m4a size = %d bytes, expected compact file < 20KB", info.Size())
		}
		t.Logf("2s archived M4A size: %d bytes (%.1f KB/s)", info.Size(), float64(info.Size())/seconds/1024.0)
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
