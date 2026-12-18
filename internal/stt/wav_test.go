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
	if len(wav) != 44+(320+2*wavPadding)*2 {
		t.Fatalf("WAV size = %d", len(wav))
	}
	checkWAVHeader(t, wav)
	// Verify stereo downmix, NaN handling, 4th-order HPF, and -1 dBFS limiter ceiling.
	first := int16(binary.LittleEndian.Uint16(wav[44+wavPadding*2:]))
	if first >= 0 {
		t.Errorf("expected negative first PCM frame, got %d", first)
	}
	ceil := int16(math.Ceil(math.Pow(10, -1.0/20.0) * 32768))
	for i := range 320 {
		got := int16(binary.LittleEndian.Uint16(wav[44+(wavPadding+i)*2:]))
		if got > ceil || got < -ceil {
			t.Errorf("PCM frame %d = %d exceeded -1 dBFS ceiling ±%d", i, got, ceil)
		}
	}
	for offset := range 2 * wavPadding {
		if wav[44+offset] != 0 || wav[len(wav)-1-offset] != 0 {
			t.Fatal("nonzero padding")
		}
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
	if got := len(wav); got != 44+(320+2*wavPadding)*2 {
		t.Fatalf("WAV size = %d", got)
	}
	// Output frame 1 interpolates source frames 2 and 3, limited to -1 dBFS ceiling.
	ceil := int16(math.Ceil(math.Pow(10, -1.0/20.0) * 32768))
	got := int16(binary.LittleEndian.Uint16(wav[46+2*wavPadding:]))
	if got < 25000 || got > ceil {
		t.Errorf("interpolated PCM = %d, want in [25000, %d]", got, ceil)
	}
}

func TestWAVGainAndHighPass(t *testing.T) {
	for _, test := range []struct {
		name      string
		amplitude float64
		frequency float64
		modulated bool
		low, high float64
	}{
		{"quiet speech boosted", .02, 440, true, .04, .10},
		{"ultra-quiet floor protected", .0003, 440, false, .0002, .0004},
		{"10Hz hum strongly attenuated by 4th-order HPF", .3, 10, false, 0, .002},
	} {
		audio := domain.AudioBuffer{Format: domain.AudioFormat{SampleRate: wavRate, Channels: 1}, Samples: make([]float32, wavRate)}
		for index := range audio.Samples {
			env := 1.0
			if test.modulated {
				// Alternating 160 ms syllables and 160 ms pauses so VAD distinguishes speech from flat noise.
				if (index/2560)%2 == 0 {
					env = 0
				}
			}
			audio.Samples[index] = float32(env * test.amplitude * math.Sin(2*math.Pi*test.frequency*float64(index)/wavRate))
		}
		wav, err := EncodeWAV(audio)
		if err != nil {
			t.Fatal(err)
		}
		var peak float64
		for frame := wavRate / 2; frame < wavRate; frame++ {
			value := int16(binary.LittleEndian.Uint16(wav[44+2*(wavPadding+frame):]))
			peak = max(peak, math.Abs(float64(value)/32768))
		}
		if peak < test.low || peak > test.high {
			t.Errorf("%s: peak=%f, want in [%f, %f]", test.name, peak, test.low, test.high)
		}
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
