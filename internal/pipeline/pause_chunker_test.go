package pipeline

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/canvas"
	"github.com/ybbapp/mypeless/internal/domain"
)

const testPauseRate = 16000

func makePauseTone(sec float64, amp float32) []float32 {
	n := int(sec * testPauseRate)
	out := make([]float32, n)
	for i := range out {
		if i%2 == 0 {
			out[i] = amp
		} else {
			out[i] = -amp
		}
	}
	return out
}

func makePauseBuffer(samples []float32) domain.AudioBuffer {
	return domain.AudioBuffer{
		Format:   domain.AudioFormat{SampleRate: testPauseRate, Channels: 1},
		Samples:  samples,
		Duration: time.Duration(len(samples)) * time.Second / testPauseRate,
	}
}

func feedPauseChunks(ch chan<- domain.AudioChunk, samples []float32, stepFrames int) {
	fmtAudio := domain.AudioFormat{SampleRate: testPauseRate, Channels: 1}
	for pos := 0; pos < len(samples); pos += stepFrames {
		end := min(pos+stepFrames, len(samples))
		ch <- domain.AudioChunk{
			Format:  fmtAudio,
			Samples: samples[pos:end],
			Offset:  time.Duration(pos) * time.Second / testPauseRate,
		}
	}
}

type pauseStubEngine struct {
	name string
	fn   func(ctx context.Context, audio domain.AudioBuffer, opts domain.TranscribeOptions) (domain.Transcription, error)
}

func (e *pauseStubEngine) ID() domain.STTProvider                                         { return domain.STTProvider(e.name) }
func (e *pauseStubEngine) Name() string                                                   { return e.name }
func (e *pauseStubEngine) RequiresAPIKey() bool                                           { return false }
func (e *pauseStubEngine) SupportedLanguages() []string                                   { return nil }
func (e *pauseStubEngine) TestConnection(context.Context, domain.STTConfig) error         { return nil }
func (e *pauseStubEngine) Transcribe(ctx context.Context, audio domain.AudioBuffer, opts domain.TranscribeOptions) (domain.Transcription, error) {
	return e.fn(ctx, audio, opts)
}

func TestPauseChunkConfigFor(t *testing.T) {
	local := pauseChunkConfigFor(domain.STTConfig{Provider: domain.STTSGLangOmni, RequireOnDevice: true})
	if local.earlyAfter != 4*time.Second || local.minChunk != 2500*time.Millisecond || local.targetChunk != 5*time.Second || local.maxChunk != 15*time.Second || local.pauseMin != 350*time.Millisecond || local.maxInFlight != 1 {
		t.Fatalf("unexpected local config: %+v", local)
	}
	apple := pauseChunkConfigFor(domain.STTConfig{Provider: domain.STTAppleSpeech})
	if apple != local {
		t.Fatalf("apple config %+v != local config %+v", apple, local)
	}
	loopback := pauseChunkConfigFor(domain.STTConfig{Provider: domain.STTOpenAI, BaseURL: "http://127.0.0.1:8080/v1"})
	if loopback != local {
		t.Fatalf("loopback config %+v != local config %+v", loopback, local)
	}

	// Even when RequireOnDevice is left true by CLI defaults, remote OpenAI must use cloud config.
	cloud := pauseChunkConfigFor(domain.STTConfig{Provider: domain.STTOpenAI, BaseURL: "https://api.openai.com/v1", RequireOnDevice: true})
	if cloud.earlyAfter != 4*time.Second || cloud.minChunk != 5*time.Second || cloud.targetChunk != 8*time.Second || cloud.maxChunk != 20*time.Second || cloud.pauseMin != 350*time.Millisecond || cloud.maxInFlight != 2 {
		t.Fatalf("unexpected cloud config: %+v", cloud)
	}

	async := pauseChunkConfigFor(domain.STTConfig{Provider: domain.STTAssemblyAI})
	if async.minChunk != 12*time.Second || async.maxChunk != 30*time.Second || async.maxInFlight != 1 {
		t.Fatalf("unexpected AssemblyAI config: %+v", async)
	}
}

func TestPauseChunkerShortUtteranceNotSplit(t *testing.T) {
	var calls atomic.Int32
	engine := &pauseStubEngine{name: "local", fn: func(_ context.Context, audio domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
		calls.Add(1)
		return domain.Transcription{Text: "短句完整识别。", Language: "zh-CN"}, nil
	}}
	samples := append(makePauseTone(1.8, 0.08), makePauseTone(0.5, 0.0001)...)
	samples = append(samples, makePauseTone(1.7, 0.08)...)
	ch := make(chan domain.AudioChunk, 128)
	feedPauseChunks(ch, samples, 1600)
	close(ch)

	p := newPauseChunker(t.Context(), engine, domain.TranscribeOptions{Config: domain.STTConfig{Provider: domain.STTAppleSpeech}}, ch, nil, nil)
	var fellBack bool
	tr, err := p.finish(t.Context(), makePauseBuffer(samples), func() { fellBack = true })
	if err != nil {
		t.Fatalf("finish err = %v", err)
	}
	if fellBack || calls.Load() != 1 || tr.Text != "短句完整识别。" {
		t.Fatalf("calls=%d fellBack=%v text=%q", calls.Load(), fellBack, tr.Text)
	}
}

func TestPauseChunkerMultiPause15sAnd60s(t *testing.T) {
	for _, totalPieces := range []int{3, 12} {
		t.Run(fmt.Sprintf("%d_pieces", totalPieces), func(t *testing.T) {
			var mu sync.Mutex
			var seq int
			var samples []float32
			for i := range totalPieces {
				samples = append(samples, makePauseTone(4.5, 0.08)...)
				if i < totalPieces-1 {
					samples = append(samples, makePauseTone(0.6, 0.0001)...)
				}
			}
			var prepared atomic.Int32
			var partials []string
			engine := &pauseStubEngine{name: "local", fn: func(_ context.Context, _ domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
				mu.Lock()
				seq++
				n := seq
				mu.Unlock()
				return domain.Transcription{Text: fmt.Sprintf("p%d", n), Language: "en-US"}, nil
			}}
			ch := make(chan domain.AudioChunk, 1024)
			p := newPauseChunker(t.Context(), engine, domain.TranscribeOptions{Config: domain.STTConfig{Provider: domain.STTAppleSpeech}}, ch, func() {
				prepared.Add(1)
			}, func(frame domain.PartialTranscript) {
				mu.Lock()
				partials = append(partials, frame.Text)
				mu.Unlock()
			})
			feedPauseChunks(ch, samples, 1600)
			deadline := time.Now().Add(time.Second)
			for prepared.Load() == 0 && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			close(ch)

			var fellBack bool
			tr, err := p.finish(t.Context(), makePauseBuffer(samples), func() { fellBack = true })
			if err != nil {
				t.Fatalf("finish err = %v", err)
			}
			if fellBack {
				t.Fatal("unexpected full fallback")
			}
			if seq < totalPieces-1 {
				t.Fatalf("expected multi-chunk split (~%d), got %d calls (text=%q)", totalPieces, seq, tr.Text)
			}
			if prepared.Load() == 0 {
				t.Fatal("expected prepared chunk callbacks during capture")
			}
			if len(partials) == 0 {
				t.Fatal("expected ordered partial updates during capture")
			}
		})
	}
}

func TestPauseChunkerSkipsSilentMiddleAndTail(t *testing.T) {
	var calls atomic.Int32
	var seenDur []time.Duration
	var mu sync.Mutex
	engine := &pauseStubEngine{name: "local", fn: func(_ context.Context, audio domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
		n := calls.Add(1)
		mu.Lock()
		seenDur = append(seenDur, audio.Duration)
		mu.Unlock()
		return domain.Transcription{Text: fmt.Sprintf("段%d。", n), Language: "zh-CN"}, nil
	}}

	var samples []float32
	samples = append(samples, makePauseTone(3.0, 0.08)...)    // voiced 1
	samples = append(samples, makePauseTone(8.0, 0.00005)...) // silent middle
	samples = append(samples, makePauseTone(3.0, 0.08)...)    // voiced 2
	samples = append(samples, makePauseTone(5.0, 0.00005)...) // silent tail

	ch := make(chan domain.AudioChunk, 512)
	p := newPauseChunker(t.Context(), engine, domain.TranscribeOptions{Config: domain.STTConfig{Provider: domain.STTAppleSpeech}}, ch, nil, nil)
	feedPauseChunks(ch, samples, 1600)
	// Wait briefly for in-flight early planning before sealing.
	time.Sleep(30 * time.Millisecond)
	close(ch)

	tr, err := p.finish(t.Context(), makePauseBuffer(samples), func() {
		t.Fatal("unexpected full-audio fallback")
	})
	if err != nil {
		t.Fatalf("finish err = %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected exactly 2 voiced calls (silent middle+tail skipped), got %d (durs=%v, text=%q)", calls.Load(), seenDur, tr.Text)
	}
	if tr.Text != "段1。段2。" {
		t.Fatalf("text = %q, want %q", tr.Text, "段1。段2。")
	}
}

func TestPauseChunkerLocalSerialVsCloudConcurrent(t *testing.T) {
	makeAudio := func() []float32 {
		var s []float32
		amps := []float32{0.08, 0.14, 0.20}
		for i, amp := range amps {
			s = append(s, makePauseTone(6.0, amp)...)
			if i < len(amps)-1 {
				s = append(s, makePauseTone(0.6, 0.0001)...)
			}
		}
		return s
	}

	t.Run("local maxInFlight=1 strictly serial", func(t *testing.T) {
		var inFlight, peak atomic.Int32
		engine := &pauseStubEngine{name: "local", fn: func(_ context.Context, _ domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
			cur := inFlight.Add(1)
			for {
				p := peak.Load()
				if cur <= p || peak.CompareAndSwap(p, cur) {
					break
				}
			}
			time.Sleep(25 * time.Millisecond)
			inFlight.Add(-1)
			return domain.Transcription{Text: "ok"}, nil
		}}
		samples := makeAudio()
		ch := make(chan domain.AudioChunk, 512)
		p := newPauseChunker(t.Context(), engine, domain.TranscribeOptions{Config: domain.STTConfig{Provider: domain.STTSGLangOmni}}, ch, nil, nil)
		feedPauseChunks(ch, samples, 1600)
		close(ch)
		if _, err := p.finish(t.Context(), makePauseBuffer(samples), nil); err != nil {
			t.Fatal(err)
		}
		if peak.Load() != 1 {
			t.Fatalf("local peak concurrency = %d, want 1", peak.Load())
		}
	})

	t.Run("cloud maxInFlight=2 concurrent and ordered reassembly", func(t *testing.T) {
		var inFlight, peak atomic.Int32
		classify := func(samples []float32) int {
			var maxA float32
			for _, v := range samples {
				if v > maxA {
					maxA = v
				}
			}
			switch {
			case maxA < 0.11:
				return 1
			case maxA < 0.17:
				return 2
			default:
				return 3
			}
		}
		engine := &pauseStubEngine{name: "cloud", fn: func(_ context.Context, audio domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
			n := classify(audio.Samples)
			cur := inFlight.Add(1)
			for {
				p := peak.Load()
				if cur <= p || peak.CompareAndSwap(p, cur) {
					break
				}
			}
			if n == 1 {
				time.Sleep(80 * time.Millisecond)
			} else {
				time.Sleep(15 * time.Millisecond)
			}
			inFlight.Add(-1)
			return domain.Transcription{Text: fmt.Sprintf("word%d", n), Language: "en-US"}, nil
		}}
		samples := makeAudio()
		ch := make(chan domain.AudioChunk, 512)
		p := newPauseChunker(t.Context(), engine, domain.TranscribeOptions{Config: domain.STTConfig{Provider: domain.STTOpenAI, BaseURL: "https://api.openai.com/v1"}}, ch, nil, nil)
		feedPauseChunks(ch, samples, 1600)
		close(ch)
		tr, err := p.finish(t.Context(), makePauseBuffer(samples), nil)
		if err != nil {
			t.Fatal(err)
		}
		if peak.Load() < 2 {
			t.Fatalf("cloud peak concurrency = %d, want >= 2", peak.Load())
		}
		if tr.Text != "word1 word2 word3" {
			t.Fatalf("expected ordered reassembly 'word1 word2 word3', got %q", tr.Text)
		}
	})
}

func TestPauseChunkerSingleFailureLocalRetryAndFallbacks(t *testing.T) {
	makeAudio := func() []float32 {
		var s []float32
		for i := range 3 {
			s = append(s, makePauseTone(3.5, 0.08)...)
			if i < 2 {
				s = append(s, makePauseTone(0.6, 0.0001)...)
			}
		}
		return s
	}

	t.Run("single chunk failure does not abort loop and retries locally once", func(t *testing.T) {
		var calls atomic.Int32
		var maxDur atomic.Int64
		engine := &pauseStubEngine{name: "local", fn: func(_ context.Context, audio domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
			n := calls.Add(1)
			for {
				cur := maxDur.Load()
				if int64(audio.Duration) <= cur || maxDur.CompareAndSwap(cur, int64(audio.Duration)) {
					break
				}
			}
			if n == 2 {
				return domain.Transcription{}, errors.New("transient chunk error")
			}
			if n == 4 {
				return domain.Transcription{Text: "retried"}, nil
			}
			return domain.Transcription{Text: fmt.Sprintf("c%d", n)}, nil
		}}
		samples := makeAudio()
		ch := make(chan domain.AudioChunk, 512)
		p := newPauseChunker(t.Context(), engine, domain.TranscribeOptions{Config: domain.STTConfig{Provider: domain.STTAppleSpeech}}, ch, nil, nil)
		feedPauseChunks(ch, samples, 1600)
		close(ch)
		var fellBack bool
		tr, err := p.finish(t.Context(), makePauseBuffer(samples), func() { fellBack = true })
		if err != nil {
			t.Fatalf("finish err = %v", err)
		}
		if fellBack {
			t.Fatal("single recoverable failure must retry locally, not full fallback")
		}
		if calls.Load() != 4 || tr.Text != "c1 retried c3" {
			t.Fatalf("calls=%d text=%q, want 4 and 'c1 retried c3'", calls.Load(), tr.Text)
		}
		if time.Duration(maxDur.Load()) >= 8*time.Second {
			t.Fatalf("local retry unexpectedly passed full buffer duration %v", time.Duration(maxDur.Load()))
		}
	})

	t.Run("two chunk failures trigger full-audio fallback", func(t *testing.T) {
		var calls atomic.Int32
		engine := &pauseStubEngine{name: "local", fn: func(_ context.Context, audio domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
			n := calls.Add(1)
			if audio.Duration >= 10*time.Second {
				return domain.Transcription{Text: "FULL_OK"}, nil
			}
			if n <= 2 {
				return domain.Transcription{}, errors.New("boom")
			}
			return domain.Transcription{Text: "ok"}, nil
		}}
		samples := makeAudio()
		ch := make(chan domain.AudioChunk, 512)
		p := newPauseChunker(t.Context(), engine, domain.TranscribeOptions{Config: domain.STTConfig{Provider: domain.STTAppleSpeech}}, ch, nil, nil)
		feedPauseChunks(ch, samples, 1600)
		close(ch)
		var fellBack bool
		tr, err := p.finish(t.Context(), makePauseBuffer(samples), func() { fellBack = true })
		if err != nil || !fellBack || tr.Text != "FULL_OK" {
			t.Fatalf("fellBack=%v text=%q err=%v", fellBack, tr.Text, err)
		}
	})

	t.Run("failed local retry triggers full-audio fallback", func(t *testing.T) {
		var calls atomic.Int32
		engine := &pauseStubEngine{name: "local", fn: func(_ context.Context, audio domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
			n := calls.Add(1)
			if audio.Duration >= 10*time.Second {
				return domain.Transcription{Text: "FULL_RETRY"}, nil
			}
			if n == 2 || n == 4 {
				return domain.Transcription{}, errors.New("still failing")
			}
			return domain.Transcription{Text: "ok"}, nil
		}}
		samples := makeAudio()
		ch := make(chan domain.AudioChunk, 512)
		p := newPauseChunker(t.Context(), engine, domain.TranscribeOptions{Config: domain.STTConfig{Provider: domain.STTAppleSpeech}}, ch, nil, nil)
		feedPauseChunks(ch, samples, 1600)
		close(ch)
		var fellBack bool
		tr, err := p.finish(t.Context(), makePauseBuffer(samples), func() { fellBack = true })
		if err != nil || !fellBack || tr.Text != "FULL_RETRY" {
			t.Fatalf("fellBack=%v text=%q err=%v", fellBack, tr.Text, err)
		}
	})

	t.Run("offset jump triggers lossless full-audio fallback", func(t *testing.T) {
		var fullCalls atomic.Int32
		engine := &pauseStubEngine{name: "local", fn: func(_ context.Context, audio domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
			fullCalls.Add(1)
			if audio.Duration < 9*time.Second {
				t.Fatalf("expected full buffer fallback on offset jump, got %v", audio.Duration)
			}
			return domain.Transcription{Text: "OFFSET_FULL"}, nil
		}}
		samples := makeAudio()
		ch := make(chan domain.AudioChunk, 10)
		ch <- domain.AudioChunk{Format: domain.AudioFormat{SampleRate: testPauseRate, Channels: 1}, Samples: samples[:1600], Offset: 0}
		ch <- domain.AudioChunk{Format: domain.AudioFormat{SampleRate: testPauseRate, Channels: 1}, Samples: samples[3200:4800], Offset: 200 * time.Millisecond}
		close(ch)
		p := newPauseChunker(t.Context(), engine, domain.TranscribeOptions{Config: domain.STTConfig{Provider: domain.STTAppleSpeech}}, ch, nil, nil)
		var fellBack bool
		tr, err := p.finish(t.Context(), makePauseBuffer(samples), func() { fellBack = true })
		if err != nil || !fellBack || tr.Text != "OFFSET_FULL" || fullCalls.Load() != 1 {
			t.Fatalf("fellBack=%v fullCalls=%d text=%q err=%v", fellBack, fullCalls.Load(), tr.Text, err)
		}
	})

	t.Run("digest mismatch triggers lossless full-audio fallback", func(t *testing.T) {
		engine := &pauseStubEngine{name: "local", fn: func(_ context.Context, audio domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
			if audio.Duration >= 9*time.Second {
				return domain.Transcription{Text: "DIGEST_FULL"}, nil
			}
			return domain.Transcription{Text: "partial"}, nil
		}}
		samples := makeAudio()
		corrupted := append([]float32(nil), samples...)
		corrupted[0] = -0.99
		ch := make(chan domain.AudioChunk, 512)
		feedPauseChunks(ch, samples, 1600)
		close(ch)
		p := newPauseChunker(t.Context(), engine, domain.TranscribeOptions{Config: domain.STTConfig{Provider: domain.STTAppleSpeech}}, ch, nil, nil)
		var fellBack bool
		tr, err := p.finish(t.Context(), makePauseBuffer(corrupted), func() { fellBack = true })
		if err != nil || !fellBack || tr.Text != "DIGEST_FULL" {
			t.Fatalf("fellBack=%v text=%q err=%v", fellBack, tr.Text, err)
		}
	})
}

func TestPauseChunkerForcedCutOverlapDedup(t *testing.T) {
	var calls atomic.Int32
	engine := &pauseStubEngine{name: "local", fn: func(_ context.Context, _ domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
		if calls.Add(1) == 1 {
			return domain.Transcription{Text: "今天天气真不错"}, nil
		}
		return domain.Transcription{Text: "真不错我们去散步"}, nil
	}}
	// Continuous 16s speech forces a cut at MaxChunk=15s with 200ms overlap.
	samples := makePauseTone(16.0, 0.08)
	ch := make(chan domain.AudioChunk, 512)
	p := newPauseChunker(t.Context(), engine, domain.TranscribeOptions{Config: domain.STTConfig{Provider: domain.STTAppleSpeech}}, ch, nil, nil)
	feedPauseChunks(ch, samples, 1600)
	close(ch)
	tr, err := p.finish(t.Context(), makePauseBuffer(samples), nil)
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 || tr.Text != "今天天气真不错我们去散步" {
		t.Fatalf("calls=%d text=%q, want 2 and deduplicated join", calls.Load(), tr.Text)
	}
}

func TestPauseChunkerCancelExitsCleanly(t *testing.T) {
	started := make(chan struct{})
	exited := make(chan struct{})
	engine := &pauseStubEngine{name: "local", fn: func(ctx context.Context, _ domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
		close(started)
		<-ctx.Done()
		close(exited)
		return domain.Transcription{}, ctx.Err()
	}}
	samples := append(makePauseTone(4.5, 0.08), makePauseTone(0.6, 0.0001)...)
	samples = append(samples, makePauseTone(1.0, 0.08)...)
	ch := make(chan domain.AudioChunk, 256)
	p := newPauseChunker(t.Context(), engine, domain.TranscribeOptions{Config: domain.STTConfig{Provider: domain.STTAppleSpeech}}, ch, nil, nil)
	feedPauseChunks(ch, samples, 1600)
	<-started
	p.stop()
	select {
	case <-exited:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not exit after cancel")
	}
	select {
	case <-p.done:
	case <-time.After(2 * time.Second):
		t.Fatal("pauseChunker done channel did not close after cancel")
	}
}

func TestDictationSTTPaths(t *testing.T) {
	native := &fakeStreamEngine{fakeSTTEngine: &fakeSTTEngine{id: domain.STTSGLangOmni}}
	batch := &fakeSTTEngine{id: domain.STTAppleSpeech}

	sDefault := domain.Settings{STT: domain.STTConfig{Provider: domain.STTSGLangOmni}}
	if stream, pause := dictationSTTPaths(sDefault, native); stream != nil || !pause {
		t.Fatalf("default LiveStreaming=false must disable native WS and use PauseChunker, got stream=%v pause=%v", stream, pause)
	}
	sLive := domain.Settings{LiveStreaming: true, STT: domain.STTConfig{Provider: domain.STTSGLangOmni}}
	if stream, pause := dictationSTTPaths(sLive, native); stream == nil || pause {
		t.Fatalf("LiveStreaming=true with native stream must keep native stream, got stream=%v pause=%v", stream, pause)
	}
	if stream, pause := dictationSTTPaths(sLive, batch); stream != nil || !pause {
		t.Fatalf("LiveStreaming=true without native stream must fall back to PauseChunker, got stream=%v pause=%v", stream, pause)
	}
	sOff := domain.Settings{DisablePauseChunkASR: true, STT: domain.STTConfig{Provider: domain.STTSGLangOmni}}
	if stream, pause := dictationSTTPaths(sOff, native); stream != nil || pause {
		t.Fatalf("DisablePauseChunkASR=true LiveStreaming=false must use full batch, got stream=%v pause=%v", stream, pause)
	}
	if stream, pause := dictationSTTPaths(sDefault, nil); stream != nil || pause {
		t.Fatalf("nil engine must return nil,false, got stream=%v pause=%v", stream, pause)
	}
}

type codexGuardClient struct {
	warmupCalls atomic.Int32
	warmupDone  chan struct{}
	liveCalls   atomic.Int32
	polishCalls atomic.Int32
	lastCfg     atomic.Value
	lastReplay  atomic.Bool
}

func (c *codexGuardClient) Warmup(_ context.Context, cfg domain.LLMConfig) error {
	c.warmupCalls.Add(1)
	if c.warmupDone != nil {
		select {
		case <-c.warmupDone:
		default:
			close(c.warmupDone)
		}
	}
	return nil
}

func (c *codexGuardClient) Polish(_ context.Context, cfg domain.LLMConfig, req domain.PolishRequest) (string, error) {
	c.polishCalls.Add(1)
	c.lastCfg.Store(cfg)
	c.lastReplay.Store(req.CanRequestFullASR)
	return "HARNESS:" + req.Text, nil
}

func (c *codexGuardClient) PolishLiveDelta(context.Context, domain.LLMConfig, domain.LivePolishRequest) (string, error) {
	c.liveCalls.Add(1)
	return "", errors.New("unexpected live polish call")
}

func (c *codexGuardClient) Translate(_ context.Context, _ domain.LLMConfig, req domain.TranslateRequest) (string, error) {
	return req.Text, nil
}

func (c *codexGuardClient) Complete(_ context.Context, _ domain.LLMConfig, req domain.CompletionRequest) (string, error) {
	return "", nil
}

func (c *codexGuardClient) ListModels(context.Context, domain.LLMConfig) ([]string, error) {
	return []string{"codex"}, nil
}

func (c *codexGuardClient) TestConnection(context.Context, domain.LLMConfig) error { return nil }

func TestCodexDefaultWarmsUpWithoutLiveCallsAndKeepsHarnessFinalPolish(t *testing.T) {
	var streamStarted atomic.Int32
	var canvasCreated atomic.Int32
	samples := makePauseTone(5.0, 0.08)
	samplesCh := make(chan domain.AudioChunk, 256)
	audio := &fakeAudio{samplesCh: samplesCh, stopBuf: makePauseBuffer(samples)}
	engine := &fakeStreamEngine{
		fakeSTTEngine: &fakeSTTEngine{
			id: domain.STTSGLangOmni,
			fn: func(_ context.Context, audio domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: "这是一段超过二十个字符的测试语音用于验证最终润色走CodexHarness", Language: "zh-CN"}, nil
			},
		},
		start: func(context.Context, domain.TranscribeOptions, func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
			streamStarted.Add(1)
			return nil, errors.New("unexpected WS start")
		},
	}
	client := &codexGuardClient{warmupDone: make(chan struct{})}
	native := &fakeNative{activeApp: domain.ActiveAppContext{BundleID: "com.example.editor"}}
	ctrl, sub := dictationFixture(t, Deps{
		Audio:  audio,
		Native: native,
		LLM:    client,
		CanvasDriverFactory: func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
			canvasCreated.Add(1)
			return &fakeCanvasDriverSession{name: "codex"}, nil
		},
	}, engine, func(s *domain.Settings) {
		s.AutoPolish = true
		s.DisablePolishFastPath = true
		s.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex)}
		// Default: LiveStreaming=false, DisablePauseChunkASR=false.
	})

	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	select {
	case <-client.warmupDone:
	case <-time.After(2 * time.Second):
		t.Fatal("expected Codex Warmup to be triggered on startRecording")
	}
	feedPauseChunks(samplesCh, samples, 1600)
	close(samplesCh)

	if err := ctrl.StopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleSuccess)

	if streamStarted.Load() != 0 {
		t.Fatalf("expected sglang_omni WS to stay closed when LiveStreaming=false, got %d starts", streamStarted.Load())
	}
	if canvasCreated.Load() != 0 || client.liveCalls.Load() != 0 {
		t.Fatalf("expected 0 mid-recording LLM calls, got canvas=%d livePolish=%d", canvasCreated.Load(), client.liveCalls.Load())
	}
	if client.warmupCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 silent Warmup call, got %d", client.warmupCalls.Load())
	}
	if client.polishCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 final polish call, got %d", client.polishCalls.Load())
	}
	cfg, _ := client.lastCfg.Load().(domain.LLMConfig)
	if !cfg.IsCodex() {
		t.Fatalf("expected final polish to stay on Codex Harness provider, got %+v", cfg)
	}
	if client.lastReplay.Load() {
		t.Fatal("expected CanRequestFullASR=false on PauseChunker path")
	}
	if len(native.injections) != 1 || !strings.HasPrefix(native.injections[0].Text, "HARNESS:") {
		t.Fatalf("unexpected injection: %+v", native.injections)
	}
}

func TestPauseChunkerTailDrainDelay(t *testing.T) {
	rec := &recordingSession{}
	now := time.Now()
	// Voiced/unknown tail waits full configured delay.
	if got := rec.tailDrainDelay(150*time.Millisecond, now); got != 150*time.Millisecond {
		t.Fatalf("voiced tail delay = %v, want 150ms", got)
	}
	// Recent quiet tail short-circuits to 50ms.
	rec.tailQuietAt.Store(now.Add(-20 * time.Millisecond).UnixNano())
	if got := rec.tailDrainDelay(150*time.Millisecond, now); got != 50*time.Millisecond {
		t.Fatalf("quiet tail delay = %v, want 50ms", got)
	}
	// Stale quiet timestamp reverts to full configured delay.
	rec.tailQuietAt.Store(now.Add(-250 * time.Millisecond).UnixNano())
	if got := rec.tailDrainDelay(150*time.Millisecond, now); got != 150*time.Millisecond {
		t.Fatalf("stale quiet tail delay = %v, want 150ms", got)
	}
}
