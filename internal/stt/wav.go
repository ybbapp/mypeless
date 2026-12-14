package stt

import (
	"encoding/binary"
	"fmt"
	"math"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	wavRate       = 16000
	wavPadding    = wavRate * 150 / 1000
	wavHeaderSize = 44
	minAudioMS    = 20
)

// EncodeWAV converts interleaved PCM to mono, 16 kHz, signed 16-bit PCM WAV.
// The frame count and sample rate determine duration.
func EncodeWAV(audio domain.AudioBuffer) ([]byte, error) {
	if len(audio.Samples) == 0 {
		return nil, domain.ErrNoSpeech
	}
	rate, channels := audio.Format.SampleRate, audio.Format.Channels
	if rate <= 0 || channels <= 0 || len(audio.Samples)%channels != 0 {
		return nil, fmt.Errorf("%w: invalid PCM format", domain.ErrInvalidConfig)
	}

	inputFrames := len(audio.Samples) / channels
	outputFrames := math.Round(float64(inputFrames) * wavRate / float64(rate))
	if float64(inputFrames)/float64(rate) < minAudioMS/1000.0 {
		return nil, domain.ErrNoSpeech
	}
	maxDataBytes := min(uint64(math.MaxUint32-36), uint64(math.MaxInt-wavHeaderSize))
	if outputFrames+2*wavPadding > float64(maxDataBytes/2) {
		return nil, fmt.Errorf("%w: audio exceeds the RIFF size limit", domain.ErrInvalidConfig)
	}

	filtered := make([]float32, int(outputFrames))
	const alpha = 1 / (1 + 2*math.Pi*80/wavRate)
	var previous, high, peak, energy, inputEnergy float64
	for frame := range int(outputFrames) {
		position := float64(frame) * float64(rate) / wavRate
		left := min(int(position), inputFrames-1)
		right := min(left+1, inputFrames-1)
		first := monoFrame(audio.Samples[left*channels:][:channels])
		second := monoFrame(audio.Samples[right*channels:][:channels])
		sample := first + (second-first)*(position-float64(left))
		inputEnergy += sample * sample
		high = alpha * (high + sample - previous)
		previous = sample
		filtered[frame] = float32(high)
		peak = max(peak, math.Abs(high))
		energy += high * high
	}
	if peak < 0.5/32768 {
		return nil, domain.ErrNoSpeech
	}
	rms := math.Sqrt(energy / outputFrames)
	gain := min(1.0, 1/peak)
	if energy >= .25*inputEnergy && peak >= .008 && rms >= .001 && rms < .06 && peak < .9 {
		gain = min(4.0, .06/rms, .9/peak)
	}
	wav := newWAV(len(filtered) + 2*wavPadding)
	for frame, value := range filtered {
		sample := max(-1.0, min(1.0, float64(value)*gain))
		scale := 32767.0
		if sample < 0 {
			scale = 32768
		}
		pcm := int16(math.Round(sample * scale))
		binary.LittleEndian.PutUint16(wav[wavHeaderSize+(frame+wavPadding)*2:], uint16(pcm))
	}
	return wav, nil
}

func monoFrame(samples []float32) float64 {
	var sum float64
	for _, sample := range samples {
		value := float64(sample)
		if !math.IsNaN(value) {
			sum += max(-1, min(1, value))
		}
	}
	return sum / float64(len(samples))
}

func newWAV(frames int) []byte {
	wav := make([]byte, wavHeaderSize+2*frames)
	order := binary.LittleEndian
	copy(wav, "RIFF")
	order.PutUint32(wav[4:], uint32(len(wav)-8))
	copy(wav[8:], "WAVEfmt ")
	order.PutUint32(wav[16:], 16) // PCM format chunk size
	order.PutUint16(wav[20:], 1)  // PCM
	order.PutUint16(wav[22:], 1)  // mono
	order.PutUint32(wav[24:], wavRate)
	order.PutUint32(wav[28:], wavRate*2)
	order.PutUint16(wav[32:], 2)  // block alignment
	order.PutUint16(wav[34:], 16) // bits per sample
	copy(wav[36:], "data")
	order.PutUint32(wav[40:], uint32(len(wav)-wavHeaderSize))
	return wav
}
