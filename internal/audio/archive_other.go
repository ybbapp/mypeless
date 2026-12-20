//go:build !darwin

package audio

import (
	"context"
	"encoding/binary"
	"time"

	"os"

	"github.com/ybbapp/mypeless/internal/domain"
)

// Earlier non-Darwin archives were canonical 16 kHz mono PCM16 WAV.
func loadLegacyArchive(ctx context.Context, path string) (domain.AudioBuffer, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return domain.AudioBuffer{}, err
	}
	if len(data) <= 44 || string(data[:4]) != "RIFF" || string(data[8:16]) != "WAVEfmt " || string(data[36:40]) != "data" || binary.LittleEndian.Uint32(data[40:]) != uint32(len(data)-44) || len(data)%2 != 0 {
		return domain.AudioBuffer{}, domain.ErrInvalidConfig
	}
	samples := make([]float32, (len(data)-44)/2)
	for i := range samples {
		samples[i] = float32(int16(binary.LittleEndian.Uint16(data[44+2*i:]))) / 32768
	}
	return domain.AudioBuffer{Format: domain.AudioFormat{SampleRate: 16000, Channels: 1}, Samples: samples, Duration: time.Duration(len(samples)) * time.Second / 16000}, ctx.Err()
}
