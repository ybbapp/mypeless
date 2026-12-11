package stt

import (
	"encoding/binary"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestEncodeWAVHeaderAndStereoInterpolation(t *testing.T) {
	audio := domain.AudioBuffer{
		Format:   domain.AudioFormat{SampleRate: 8000, Channels: 2},
		Samples:  make([]float32, 320),
		Duration: time.Nanosecond, // the frame count is authoritative
	}
	copy(audio.Samples, []float32{-1, -1, 1, 0, 2, 1, float32(math.NaN()), 0})
	audio.Samples[len(audio.Samples)-1] = 1
	wav, err := EncodeWAV(audio)
	if err != nil {
		t.Fatal(err)
	}
	if len(wav) != 44+320*2 {
		t.Fatalf("WAV size = %d", len(wav))
	}
	checkWAVHeader(t, wav)
	for i, want := range []int16{-32768, -8192, 16384, 24575, 32767, 16384, 0} {
		if got := int16(binary.LittleEndian.Uint16(wav[44+i*2:])); got != want {
			t.Errorf("PCM frame %d = %d, want %d", i, got, want)
		}
	}
	if got := binary.LittleEndian.Uint16(wav[len(wav)-2:]); got != 16384 {
		t.Errorf("final frame = %d, want final source frame repeated", got)
	}
}

func TestEncodeWAVNonIntegerRate(t *testing.T) {
	audio := domain.AudioBuffer{
		Format:  domain.AudioFormat{SampleRate: 44100, Channels: 1},
		Samples: make([]float32, 882),
	}
	audio.Samples[2], audio.Samples[3] = .5, 1
	wav, err := EncodeWAV(audio)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(wav); got != 44+320*2 {
		t.Fatalf("WAV size = %d", got)
	}
	// Output frame 1 interpolates source frames 2 and 3 at 2.75625.
	if got := binary.LittleEndian.Uint16(wav[46:]); got != 28774 {
		t.Errorf("interpolated PCM = %d", got)
	}
}

func TestEncodeWAVRejectsUnusableAudio(t *testing.T) {
	mono := domain.AudioFormat{SampleRate: 16000, Channels: 1}
	stereo := domain.AudioFormat{SampleRate: 16000, Channels: 2}
	for _, test := range []struct {
		name    string
		format  domain.AudioFormat
		samples []float32
		want    error
	}{
		{"empty", mono, nil, domain.ErrNoSpeech},
		{"silent", mono, make([]float32, 320), domain.ErrNoSpeech},
		{"short", mono, []float32{1, 1}, domain.ErrNoSpeech},
		{"incomplete frame", stereo, []float32{1}, domain.ErrInvalidConfig},
		{"missing format", domain.AudioFormat{}, []float32{1}, domain.ErrInvalidConfig},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := EncodeWAV(domain.AudioBuffer{Format: test.format, Samples: test.samples})
			if !errors.Is(err, test.want) {
				t.Fatalf("EncodeWAV error = %v, want %v", err, test.want)
			}
		})
	}
}

func checkWAVHeader(t *testing.T, wav []byte) {
	t.Helper()
	if len(wav) < 44 || string(wav[:4]) != "RIFF" || string(wav[8:16]) != "WAVEfmt " || string(wav[36:40]) != "data" {
		t.Errorf("invalid RIFF/WAVE header")
		return
	}
	order := binary.LittleEndian
	if order.Uint32(wav[4:]) != uint32(len(wav)-8) || order.Uint32(wav[40:]) != uint32(len(wav)-44) {
		t.Errorf("invalid RIFF/data length")
	}
	if order.Uint32(wav[16:]) != 16 || order.Uint16(wav[20:]) != 1 || order.Uint16(wav[22:]) != 1 ||
		order.Uint32(wav[24:]) != 16000 || order.Uint32(wav[28:]) != 32000 ||
		order.Uint16(wav[32:]) != 2 || order.Uint16(wav[34:]) != 16 {
		t.Errorf("invalid 16 kHz / mono / 16-bit PCM format")
	}
}
