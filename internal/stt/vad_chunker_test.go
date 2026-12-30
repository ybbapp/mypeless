package stt

import (
	"math"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestComputeAdaptiveVAD(t *testing.T) {
	t.Run("empty series is silent at floor threshold", func(t *testing.T) {
		vad := ComputeAdaptiveVAD(nil)
		if !vad.AllSilent || vad.Threshold != adaptiveMinThreshold {
			t.Fatalf("got %+v, want AllSilent=true Threshold=%.5f", vad, adaptiveMinThreshold)
		}
	})

	t.Run("quiet noise only triggers AllSilent", func(t *testing.T) {
		rms := make([]float64, 40)
		for i := range rms {
			rms[i] = 0.00004
			if i >= 32 {
				rms[i] = 0.00008
			}
		}
		vad := ComputeAdaptiveVAD(rms)
		if !vad.AllSilent {
			t.Fatalf("expected AllSilent for pure noise floor, got %+v", vad)
		}
	})

	t.Run("quiet high-SNR speech stays voiced and tracks noise", func(t *testing.T) {
		rms := make([]float64, 40)
		for i := range rms {
			if i < 10 {
				rms[i] = 0.00003
			} else {
				rms[i] = 0.0045
			}
		}
		vad := ComputeAdaptiveVAD(rms)
		if vad.AllSilent {
			t.Fatalf("expected voiced speech, got %+v", vad)
		}
		if vad.Threshold < adaptiveMinThreshold || vad.Threshold > 0.0020 {
			t.Fatalf("unexpected threshold %.5f (p15=%.5f p90=%.5f)", vad.Threshold, vad.P15, vad.P90)
		}
	})

	t.Run("high gain mic clamps to max threshold", func(t *testing.T) {
		rms := []float64{0.002, 0.002, 0.12, 0.12, 0.12, 0.12}
		vad := ComputeAdaptiveVAD(rms)
		if vad.AllSilent || vad.Threshold != adaptiveMaxThreshold {
			t.Fatalf("got %+v, want AllSilent=false Threshold=%.5f", vad, adaptiveMaxThreshold)
		}
	})

	t.Run("speech cap prevents high p15 from masking continuous quiet speech", func(t *testing.T) {
		rms := make([]float64, 100)
		for i := range rms {
			if i < 5 {
				rms[i] = 0.00003
			} else if i < 50 {
				rms[i] = 0.0030
			} else {
				rms[i] = 0.0045
			}
		}
		vad := ComputeAdaptiveVAD(rms)
		if vad.AllSilent || vad.Threshold >= 0.0030 {
			t.Fatalf("threshold %.5f must stay below quiet speech 0.0030 (vad=%+v)", vad.Threshold, vad)
		}
	})
}

func TestFindPauseCutAndIsSilentSegment(t *testing.T) {
	const sr = 16000
	makeTone := func(sec float64, amp float32) []byte {
		return Float32ToPCM16(makeLoudChunk(sec, amp), sr)
	}

	// 2s speech + 0.6s pause + 2s speech => natural cut near 2.3s.
	pcm := append(makeTone(2.0, 0.08), makeTone(0.6, 0.0001)...)
	pcm = append(pcm, makeTone(2.0, 0.08)...)
	vad := ComputeAdaptiveVAD(WindowRMSSeries(pcm, sr))

	cut, natural, ok := FindPauseCut(pcm, sr, sr, 6*sr, 350*sr/1000, 50*sr/1000, vad)
	if !ok || !natural {
		t.Fatalf("expected natural pause cut, got cut=%d natural=%v ok=%v", cut, natural, ok)
	}
	cutSec := float64(cut) / sr
	if math.Abs(cutSec-2.3) > 0.1 {
		t.Fatalf("cutSec = %.2fs, want ~2.30s", cutSec)
	}

	// Continuous speech shorter than hi => wait (ok=false).
	cont := makeTone(3.0, 0.08)
	contVAD := ComputeAdaptiveVAD(WindowRMSSeries(cont, sr))
	if _, _, ok := FindPauseCut(cont, sr, sr, 5*sr, 350*sr/1000, 50*sr/1000, contVAD); ok {
		t.Fatal("expected FindPauseCut to wait while total < hi and no pause exists")
	}

	// Continuous speech reaching hi => forced non-natural cut at quietest sample.
	if _, natural, ok := FindPauseCut(cont, sr, sr, 3*sr, 350*sr/1000, 50*sr/1000, contVAD); !ok || natural {
		t.Fatalf("expected forced non-natural cut at hi, got natural=%v ok=%v", natural, ok)
	}

	// IsSilentSegment checks.
	if !IsSilentSegment(nil, sr, vad) || !IsSilentSegment([]byte{}, sr, vad) {
		t.Fatal("empty PCM must be silent")
	}
	if !IsSilentSegment(makeTone(1.0, 0.0001), sr, vad) {
		t.Fatal("noise segment below adaptive threshold must be silent")
	}
	if IsSilentSegment(makeTone(0.2, 0.08), sr, vad) {
		t.Fatal("voiced segment must not be silent")
	}
	if !IsSilentSegment(makeTone(0.2, 0.08), sr, AdaptiveVAD{AllSilent: true, Threshold: adaptiveMinThreshold}) {
		t.Fatal("AllSilent VAD must treat segment as silent")
	}
}

func TestQuietestSample(t *testing.T) {
	const sr = 16000
	samples := make([]float32, 3*sr)
	for i := range samples {
		amp := float32(0.1)
		if i >= sr && i < sr+sr/2 {
			amp = 0.001
		}
		if i%2 == 0 {
			samples[i] = amp
		} else {
			samples[i] = -amp
		}
	}
	pcm := Float32ToPCM16(domain.AudioChunk{
		Format:  domain.AudioFormat{SampleRate: sr, Channels: 1},
		Samples: samples,
	}, sr)
	got := QuietestSample(pcm, 0, 3*sr, 800)
	if got < sr || got > sr+sr/2 {
		t.Fatalf("QuietestSample = %d, want inside [%d, %d]", got, sr, sr+sr/2)
	}
	if edge := QuietestSample(pcm, 100, 100, 10); edge != 100 {
		t.Fatalf("empty range returned %d, want 100", edge)
	}
}

func TestJoinTranscriptPartsAndOverlap(t *testing.T) {
	cases := []struct {
		name  string
		parts []string
		want  string
	}{
		{"cjk joined without space", []string{"今天天气真不错", "我们去散步吧"}, "今天天气真不错我们去散步吧"},
		{"latin joined with single space", []string{"hello world", "how are you"}, "hello world how are you"},
		{"mixed cjk then latin", []string{"我用", "Go 写代码"}, "我用Go 写代码"},
		{"mixed latin then cjk", []string{"using Go", "来写语音输入"}, "using Go来写语音输入"},
		{"skips empty and trims", []string{"  ", "first", "", "  second  "}, "first second"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := JoinTranscriptParts(tc.parts); got != tc.want {
				t.Fatalf("JoinTranscriptParts(%q) = %q, want %q", tc.parts, got, tc.want)
			}
		})
	}

	overlapCases := []struct {
		name        string
		left, right string
		want        string
	}{
		{"english boundary overlap", "hello world foo bar", "foo bar baz", "hello world foo bar baz"},
		{"english case insensitive", "Hello World", "world again", "Hello World again"},
		{"no mid-word corruption", "testing", "ingenuous", "testing ingenuous"},
		{"cjk overlap dedup", "今天天气真不错", "真不错我们去散步", "今天天气真不错我们去散步"},
		{"cjk non-overlap kept", "第一段内容。", "第二段内容。", "第一段内容。第二段内容。"},
		{"single char ignored", "我", "我们走吧", "我我们走吧"},
		{"punctuated boundary mismatch kept", "今天真不错。", "不错，走吧", "今天真不错。不错，走吧"},
	}
	for _, tc := range overlapCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := JoinOverlappingTranscript(tc.left, tc.right); got != tc.want {
				t.Fatalf("JoinOverlappingTranscript(%q, %q) = %q, want %q", tc.left, tc.right, got, tc.want)
			}
		})
	}
}

func TestFloat32ToPCM16(t *testing.T) {
	if got := Float32ToPCM16(domain.AudioChunk{}, 16000); got != nil {
		t.Fatalf("empty chunk = %v, want nil", got)
	}
	if got := Float32ToPCM16(domain.AudioChunk{Format: domain.AudioFormat{SampleRate: 16000, Channels: 2}, Samples: []float32{0.1, 0.2, 0.3}}, 16000); got != nil {
		t.Fatalf("misaligned stereo chunk = %v, want nil", got)
	}
	// Stereo downmix + 48kHz -> 16kHz resample + clamping.
	samples := make([]float32, 480*2)
	for i := range 480 {
		samples[i*2] = 2.0
		samples[i*2+1] = 2.0
	}
	pcm := Float32ToPCM16(domain.AudioChunk{
		Format:  domain.AudioFormat{SampleRate: 48000, Channels: 2},
		Samples: samples,
	}, 16000)
	if len(pcm) != 160*2 {
		t.Fatalf("resampled bytes = %d, want %d", len(pcm), 160*2)
	}
	if sample := int16(uint16(pcm[0]) | uint16(pcm[1])<<8); sample != 32767 {
		t.Fatalf("clamped sample = %d, want 32767", sample)
	}
}
