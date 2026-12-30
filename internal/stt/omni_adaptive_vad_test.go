package stt

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ybbapp/mypeless/internal/domain"
)

func makeQuietToneChunk(seconds float64, amp float32) domain.AudioChunk {
	return makeLoudChunk(seconds, amp)
}

func makeQuietMicRecordingPCM(totalSec, pauseStartSec, pauseDurSec float64, noiseAmp, speechAmp float32) []byte {
	n := int(totalSec * omniSampleRate)
	pauseStart := int(pauseStartSec * omniSampleRate)
	pauseEnd := int((pauseStartSec + pauseDurSec) * omniSampleRate)
	samples := make([]float32, n)
	for i := range samples {
		amp := speechAmp
		if (i >= pauseStart && i < pauseEnd) || i < int(1.5*omniSampleRate) || (i%(3*omniSampleRate) < int(0.4*omniSampleRate) && (i < int(10*omniSampleRate) || i > int(20*omniSampleRate))) {
			amp = noiseAmp
		}
		if i%2 == 0 {
			samples[i] = amp
		} else {
			samples[i] = -amp
		}
	}
	return convertChunkToPCM16(domain.AudioChunk{
		Format:  domain.AudioFormat{SampleRate: omniSampleRate, Channels: 1},
		Samples: samples,
	})
}

func TestOmniAdaptiveVADQuietHighSNRMic(t *testing.T) {
	// Simulate quiet high-SNR mic: noise floor ~0.00003, speech ~0.0045 (peak < 0.010).
	// Place a real 0.8s pause at [17.6s, 18.4s] (midpoint 18.0s), NOT at the 15.00s geometric midpoint.
	pcm := makeQuietMicRecordingPCM(26.0, 17.6, 0.8, 0.00003, 0.0045)
	series := testOmniWindowRMSSeries(pcm)
	vad := ComputeAdaptiveVAD(series)

	if vad.AllSilent {
		t.Fatalf("quiet high-SNR speech misclassified as AllSilent: %+v", vad)
	}
	if vad.P90 < 0.003 || vad.P90 >= 0.010 {
		t.Fatalf("unexpected P90=%.5f, want in [0.003, 0.010)", vad.P90)
	}
	if vad.Threshold < 0.0005 || vad.Threshold > 0.0020 {
		t.Fatalf("unexpected adaptive threshold=%.5f for quiet mic (p15=%.5f p90=%.5f)", vad.Threshold, vad.P15, vad.P90)
	}

	lo := 10 * omniSampleRate
	hi := 25 * omniSampleRate
	pauseMin := int(0.3 * omniSampleRate)
	window := int(0.1 * omniSampleRate)

	cut, ok := testOmniFindPieceCut(pcm[:20*omniSampleRate*2], lo, hi, pauseMin, window, vad)
	if !ok {
		t.Fatal("expected piece cut at real pause")
	}
	cutSec := float64(cut) / float64(omniSampleRate)
	if math.Abs(cutSec-18.0) > 0.15 {
		t.Fatalf("cutSec = %.2fs, want ~18.00s real pause (not 15.00s midpoint)", cutSec)
	}

	// Voiced quiet-mic tail after cut [18.0s, 26.0s] must NOT be classified as silent.
	tail := pcm[cut*2:]
	if testOmniSilentTail(tail, vad) {
		t.Fatalf("quiet-mic voiced tail falsely marked silent (vad=%+v)", vad)
	}

	// Trailing 2s pure noise floor after quiet-mic speech MUST still be skipped as silent.
	silentTail := convertChunkToPCM16(makeQuietToneChunk(2.0, 0.00003))
	if !testOmniSilentTail(silentTail, vad) {
		t.Fatalf("2s pure noise tail after quiet-mic speech should be silent (vad=%+v)", vad)
	}
}

func TestOmniAdaptiveVADTrueSilenceGuardrail(t *testing.T) {
	// Pure noise floor: p15=0.00003, p90=0.00005 -> AllSilent=true.
	noiseRMS := make([]float64, 200)
	for i := range noiseRMS {
		if i < 150 {
			noiseRMS[i] = 0.00003
		} else {
			noiseRMS[i] = 0.00005
		}
	}
	vad := ComputeAdaptiveVAD(noiseRMS)
	if !vad.AllSilent {
		t.Fatalf("pure noise floor should trigger AllSilent guardrail: %+v", vad)
	}
	if !testOmniSilentTail(convertChunkToPCM16(makeQuietToneChunk(1.5, 0.00005)), vad) {
		t.Fatal("AllSilent VAD must treat noise tail as silent")
	}

	// Zero-amplitude silence -> AllSilent=true.
	zeroVAD := ComputeAdaptiveVAD(testOmniWindowRMSSeries(convertChunkToPCM16(makeSilentChunk(2.0))))
	if !zeroVAD.AllSilent {
		t.Fatalf("zero silence should trigger AllSilent: %+v", zeroVAD)
	}
}

func TestOmniAdaptiveVADHighGainLoudMic(t *testing.T) {
	// High-gain mic: p15=0.002, p90=0.12 -> clamped to upper bound 0.015.
	rms := make([]float64, 200)
	for i := range rms {
		if i < 50 {
			rms[i] = 0.002
		} else {
			rms[i] = 0.12
		}
	}
	vad := ComputeAdaptiveVAD(rms)
	if vad.AllSilent {
		t.Fatalf("loud mic should not be AllSilent: %+v", vad)
	}
	if vad.Threshold != adaptiveMaxThreshold {
		t.Fatalf("loud mic threshold = %.5f, want upper cap %.5f", vad.Threshold, adaptiveMaxThreshold)
	}

	// Ambient noise (0.0071) is still skipped as silent; loud speech (0.08) is voiced.
	if !testOmniSilentTail(convertChunkToPCM16(makeAmbientNoiseChunk(1.0)), vad) {
		t.Fatal("ambient noise tail should be silent on loud mic")
	}
	if testOmniSilentTail(convertChunkToPCM16(makeLoudChunk(0.5, 0.08)), vad) {
		t.Fatal("voiced tail should not be silent on loud mic")
	}
}

func TestOmniAdaptiveVADContinuousQuietSpeechNoFalseSilent(t *testing.T) {
	// Continuous quiet speech with <15% pauses: p15=0.0030, p90=0.0045.
	// p15*2.5 would be 0.0075 (> p90) without speechCap, which must not mark speech silent.
	rms := make([]float64, 200)
	for i := range rms {
		if i < 10 {
			rms[i] = 0.00003
		} else if i < 100 {
			rms[i] = 0.0030
		} else {
			rms[i] = 0.0045
		}
	}
	vad := ComputeAdaptiveVAD(rms)
	if vad.AllSilent {
		t.Fatalf("continuous quiet speech must not be AllSilent: %+v", vad)
	}
	if vad.Threshold >= 0.0030 {
		t.Fatalf("threshold %.5f must remain below quiet speech RMS 0.0030", vad.Threshold)
	}
	if testOmniSilentTail(convertChunkToPCM16(makeQuietToneChunk(1.0, 0.0035)), vad) {
		t.Fatal("continuous quiet speech tail must not be marked silent")
	}
	if !testOmniSilentTail(convertChunkToPCM16(makeQuietToneChunk(1.0, 0.00003)), vad) {
		t.Fatal("pure noise floor tail must still be marked silent")
	}
}

func TestOmniQuietMicStreamReusesSessionForVoicedTail(t *testing.T) {
	var (
		mu         sync.Mutex
		finalCalls atomic.Int32
		finalForms []map[string]string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/realtime":
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer conn.CloseNow()
			for {
				_, data, err := conn.Read(r.Context())
				if err != nil {
					return
				}
				var msg map[string]any
				if json.Unmarshal(data, &msg) == nil && msg["type"] == "session.update" {
					_ = writeOmniWSJSON(r.Context(), conn, map[string]string{"type": "transcription_session.updated", "session_id": "quiet-sess"})
				}
			}
		case "/v1/audio/transcriptions":
			_ = r.ParseMultipartForm(16 << 20)
			n := finalCalls.Add(1)
			mu.Lock()
			finalForms = append(finalForms, map[string]string{
				"realtime_session":   r.FormValue("realtime_session"),
				"realtime_piece_end": r.FormValue("realtime_piece_end"),
			})
			mu.Unlock()
			text := "前段内容。"
			if n > 1 {
				text = "尾段人声完整保留。"
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "data: {\"type\":\"transcript.text.done\",\"text\":%q,\"generation_metadata\":{\"generated_token_count\":8,\"language\":\"zh\",\"finish_reason\":\"stop\"}}\n\ndata: [DONE]\n\n", text)
		}
	}))
	defer srv.Close()

	var port int
	_, _ = fmt.Sscanf(strings.TrimPrefix(srv.URL, "http://127.0.0.1:"), "%d", &port)
	engine := NewOmni(nil)
	engine.earlyAfter = 1000 * time.Millisecond
	engine.pieceMin = 400 * time.Millisecond
	engine.pieceTarget = 600 * time.Millisecond
	engine.pieceMax = 1200 * time.Millisecond
	engine.pauseMin = 200 * time.Millisecond
	engine.endpointFn = func(context.Context, string) (*omniLease, error) {
		return &omniLease{
			mgr: NewOmniManager(WithOmniManagerHome(func() (string, error) { return t.TempDir(), nil })),
			ep:  OmniEndpoint{Host: "127.0.0.1", Port: port, ModelID: "Qwen3-ASR-1.7B-4bit", Model: "Qwen3-ASR-1.7B-4bit"},
		}, nil
	}

	session, err := engine.StartStream(t.Context(), defaultOmniOpts(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Cancel()

	// Quiet high-SNR speech (amp=0.0045, well below old 0.012) + 0.35s quiet pause (0.00003) + 0.7s quiet voiced tail (0.0040).
	_ = session.PushAudio(makeQuietToneChunk(0.5, 0.0045))
	_ = session.PushAudio(makeQuietToneChunk(0.35, 0.00003))
	_ = session.PushAudio(makeQuietToneChunk(0.7, 0.0040))

	s := session.(*omniStreamSession)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		committed := s.pieceCommitted
		s.mu.Unlock()
		if committed > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if finalCalls.Load() < 1 {
		t.Fatal("timed out waiting for early piece")
	}

	tr, incremental, err := session.(domain.IncrementalStreamingSTTSession).FinishIncremental(t.Context())
	if err != nil || !incremental {
		t.Fatalf("FinishIncremental: incremental=%v err=%v", incremental, err)
	}
	if tr.Text != "前段内容。尾段人声完整保留。" {
		t.Fatalf("text = %q, want %q", tr.Text, "前段内容。尾段人声完整保留。")
	}
	if got := finalCalls.Load(); got != 2 {
		t.Fatalf("expected 2 final HTTP calls (early piece + voiced tail), got %d", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if finalForms[1]["realtime_session"] != "quiet-sess" || finalForms[1]["realtime_piece_end"] != "" {
		t.Fatalf("expected tail to reuse realtime_session, got %+v", finalForms[1])
	}
}

func TestTranscriptShrankTightenedThresholds(t *testing.T) {
	cases := []struct {
		name    string
		longest int
		text    string
		want    bool
	}{
		{
			name:    "11 percent shrink on 100 runes does not false-trigger",
			longest: 100,
			text:    strings.Repeat("字", 89),
			want:    false,
		},
		{
			name:    "18 percent shrink on 50 runes triggers fallback",
			longest: 50,
			text:    strings.Repeat("字", 41),
			want:    true,
		},
		{
			name:    "18 runes absolute loss on 150 runes (12 percent) triggers fallback",
			longest: 150,
			text:    strings.Repeat("字", 132),
			want:    true,
		},
		{
			name:    "replay #15 pattern: 134 -> 116 (18 runes lost, 13.4 percent) triggers fallback",
			longest: 134,
			text:    strings.Repeat("字", 116),
			want:    true,
		},
		{
			name:    "14 runes loss on 120 runes (11.7 percent) does not false-trigger",
			longest: 120,
			text:    strings.Repeat("字", 106),
			want:    false,
		},
		{
			name:    "exact 15 runes loss on 120 runes triggers fallback",
			longest: 120,
			text:    strings.Repeat("字", 105),
			want:    true,
		},
		{
			name:    "very short sentence (20 -> 12) does not false-trigger",
			longest: 20,
			text:    strings.Repeat("字", 12),
			want:    false,
		},
		{
			name:    "normal punctuation cleanup on 40-rune sentence (40 -> 36) does not false-trigger",
			longest: 40,
			text:    strings.Repeat("字", 36),
			want:    false,
		},
		{
			name:    "identical English sentence with spaces and punctuation does not false-trigger",
			longest: len("Hello, world! This is a normal English dictation test sentence with punctuation."),
			text:    "Hello, world! This is a normal English dictation test sentence with punctuation.",
			want:    false,
		},
		{
			name:    "padded trailing spaces cannot mask truncation",
			longest: 50,
			text:    strings.Repeat("字", 30) + strings.Repeat(" ", 25),
			want:    true,
		},
		{
			name:    "empty final on long stream triggers fallback",
			longest: 40,
			text:    "   ",
			want:    true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := TranscriptShrank(tc.longest, tc.text); got != tc.want {
				t.Fatalf("TranscriptShrank(%d, len=%d) = %v, want %v", tc.longest, len([]rune(tc.text)), got, tc.want)
			}
		})
	}
}

func loadReplayCAFAsPCM16(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if len(raw) <= 68 || string(raw[:4]) != "caff" {
		t.Fatalf("invalid caf header in %s", path)
	}
	rate := int(math.Float64frombits(binary.BigEndian.Uint64(raw[20:28])))
	ch := int(binary.BigEndian.Uint32(raw[44:48]))
	data := raw[68:]
	if len(data)%4 != 0 {
		t.Fatalf("unexpected caf sample byte len %d in %s", len(data), path)
	}
	samples := make([]float32, len(data)/4)
	for i := range samples {
		samples[i] = math.Float32frombits(binary.LittleEndian.Uint32(data[i*4:]))
	}
	return convertChunkToPCM16(domain.AudioChunk{
		Format:  domain.AudioFormat{SampleRate: rate, Channels: ch},
		Samples: samples,
	})
}

// TestOmniAdaptiveVADRealReplay verifies the real Go adaptive VAD, piece cutting,
// and silent-tail detection against a local replay directory when MYPELESS_REPLAY_DIR is set.
func TestOmniAdaptiveVADRealReplay(t *testing.T) {
	replayDir := strings.TrimSpace(os.Getenv("MYPELESS_REPLAY_DIR"))
	if replayDir == "" {
		t.Skip("set MYPELESS_REPLAY_DIR to run real replay verification")
	}
	manifestBytes, err := os.ReadFile(filepath.Join(replayDir, "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	var manifest struct {
		Samples []struct {
			File string `json:"file"`
		} `json:"samples"`
	}
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatalf("parse manifest.json: %v", err)
	}
	if len(manifest.Samples) == 0 {
		t.Fatal("manifest has 0 samples")
	}

	afterSamples := int(omniEarlyPiecesAfter.Seconds() * omniSampleRate)
	minSamples := int(omniEarlyPieceMin.Seconds() * omniSampleRate)
	targetSamples := int(omniEarlyPieceTarget.Seconds() * omniSampleRate)
	maxSamples := int(omniEarlyPieceMax.Seconds() * omniSampleRate)
	pauseSamples := int(omniEarlyPauseMin.Seconds() * omniSampleRate)
	windowSamples := max(int(omniCutWindow.Seconds()*omniSampleRate), 1)
	stepSamples := VADWindowSamples(omniSampleRate)
	frameBytes := omniFrameBytes

	skippedSilentTails := 0
	for i, sample := range manifest.Samples {
		path := filepath.Join(replayDir, filepath.Base(sample.File))
		pcm := loadReplayCAFAsPCM16(t, path)
		totalSamples := len(pcm) / 2
		durSec := float64(totalSamples) / float64(omniSampleRate)

		var sessionRMS []float64
		rmsNext := 0
		committedSamples := 0
		lookedSamples := 0
		var cutDescs []string

		for off := frameBytes; off < len(pcm)+frameBytes; off += frameBytes {
			curBytes := min(off, len(pcm))
			curSamples := curBytes / 2
			for curSamples-rmsNext >= stepSamples {
				sessionRMS = append(sessionRMS, WindowRMS(pcm, rmsNext, stepSamples))
				rmsNext += stepSamples
			}
			pendingSamples := curSamples - committedSamples
			if curSamples < afterSamples || pendingSamples < targetSamples || curSamples-lookedSamples < omniSampleRate {
				continue
			}
			lookedSamples = curSamples
			vad := ComputeAdaptiveVAD(sessionRMS)
			pending := pcm[committedSamples*2 : curBytes]
			cut, ok := testOmniFindPieceCut(pending, minSamples, maxSamples, pauseSamples, windowSamples, vad)
			if !ok {
				continue
			}
			absCut := committedSamples + cut
			cutStart := max(0, absCut-stepSamples/2)
			cutCount := min(stepSamples, totalSamples-cutStart)
			cutRMS := WindowRMS(pcm, cutStart, cutCount)
			if cutRMS >= vad.Threshold {
				t.Errorf("#%02d (%s): cut at %.2fs landed on voiced audio (rms=%.5f >= thresh=%.5f)",
					i+1, filepath.Base(sample.File), float64(absCut)/float64(omniSampleRate), cutRMS, vad.Threshold)
			}
			cutDescs = append(cutDescs, fmt.Sprintf("%.2fs(rms=%.5f)", float64(absCut)/float64(omniSampleRate), cutRMS))
			committedSamples = absCut
			lookedSamples = 0
		}
		for totalSamples-rmsNext >= stepSamples {
			sessionRMS = append(sessionRMS, WindowRMS(pcm, rmsNext, stepSamples))
			rmsNext += stepSamples
		}
		finalVAD := ComputeAdaptiveVAD(sessionRMS)
		tail := pcm[committedSamples*2:]
		tailSilent := testOmniSilentTail(tail, finalVAD)
		if tailSilent {
			skippedSilentTails++
			t.Errorf("#%02d (%s): tail falsely marked silent (dur=%.2fs, tail=%.2fs, vad=%+v)",
				i+1, filepath.Base(sample.File), durSec, float64(len(tail))/float64(omniSampleRate*2), finalVAD)
		}
		// Verify synthetic 2s noise-floor tail appended after speech is still skipped as silent.
		pureNoiseTail := convertChunkToPCM16(makeQuietToneChunk(2.0, 0.00003))
		if !testOmniSilentTail(pureNoiseTail, finalVAD) {
			t.Errorf("#%02d (%s): synthetic 2s noise tail was not marked silent (vad=%+v)",
				i+1, filepath.Base(sample.File), finalVAD)
		}
		t.Logf("#%02d dur=%5.2fs p15=%.5f p90=%.5f thresh=%.5f cuts=[%s] tail=%5.2fs skipped_silent_tail=%v",
			i+1, durSec, finalVAD.P15, finalVAD.P90, finalVAD.Threshold, strings.Join(cutDescs, ", "),
			float64(len(tail))/float64(omniSampleRate*2), tailSilent)
	}
	if skippedSilentTails != 0 {
		t.Fatalf("skipped_silent_tail count = %d/%d, want 0", skippedSilentTails, len(manifest.Samples))
	}
}

func convertChunkToPCM16(chunk domain.AudioChunk) []byte {
	return Float32ToPCM16(chunk, omniSampleRate)
}

func testOmniWindowRMSSeries(pcm []byte) []float64 {
	return WindowRMSSeries(pcm, omniSampleRate)
}

func testOmniFindPieceCut(pcm []byte, lo, hi, pause, window int, vad AdaptiveVAD) (int, bool) {
	cut, _, ok := FindPauseCut(pcm, omniSampleRate, lo, hi, pause, window, vad)
	return cut, ok
}

func testOmniSilentTail(pcm []byte, vad AdaptiveVAD) bool {
	return IsSilentSegment(pcm, omniSampleRate, vad)
}
