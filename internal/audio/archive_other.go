//go:build !darwin

package audio

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"os"

	"github.com/ybbapp/mypeless/internal/domain"
)

func archiveExtension() string {
	return ".wav"
}

func encodeArchiveFile(_ context.Context, path string, buf domain.AudioBuffer) error {
	rate, channels := buf.Format.SampleRate, buf.Format.Channels
	inputFrames := len(buf.Samples) / channels
	outputFrames := max(1, int(math.Round(float64(inputFrames)*archiveSampleRate/float64(rate))))
	const headerSize = 44
	wav := make([]byte, headerSize+outputFrames*2)
	order := binary.LittleEndian
	copy(wav, "RIFF")
	order.PutUint32(wav[4:], uint32(len(wav)-8))
	copy(wav[8:], "WAVEfmt ")
	order.PutUint32(wav[16:], 16)
	order.PutUint16(wav[20:], 1)
	order.PutUint16(wav[22:], 1)
	order.PutUint32(wav[24:], archiveSampleRate)
	order.PutUint32(wav[28:], archiveSampleRate*2)
	order.PutUint16(wav[32:], 2)
	order.PutUint16(wav[34:], 16)
	copy(wav[36:], "data")
	order.PutUint32(wav[40:], uint32(len(wav)-headerSize))

	for frame := range outputFrames {
		pos := float64(frame) * float64(rate) / archiveSampleRate
		idx := min(int(pos), inputFrames-1)
		var sum float64
		for ch := range channels {
			sum += float64(normalize(buf.Samples[idx*channels+ch]))
		}
		sample := sum / float64(channels)
		scale := 32767.0
		if sample < 0 {
			scale = 32768.0
		}
		pcm := int16(math.Round(sample * scale))
		order.PutUint16(wav[headerSize+frame*2:], uint16(pcm))
	}
	if err := os.WriteFile(path, wav, 0o600); err != nil {
		return fmt.Errorf("write wav archive: %w", err)
	}
	return nil
}
