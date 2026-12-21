package stt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func startOMLXTestStream(t *testing.T, handler http.HandlerFunc) (domain.StreamingSTTSession, <-chan domain.PartialTranscript) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	engine := NewOMLX(nil, WithHTTPClient(server.Client()))
	home := t.TempDir()
	engine.homeDir = func() (string, error) { return home, nil }
	engine.streamInterval = 20 * time.Millisecond
	updates := make(chan domain.PartialTranscript, 10)
	opts := domain.TranscribeOptions{Config: domain.STTConfig{BaseURL: server.URL}}
	session, err := engine.StartStream(context.Background(), opts, func(update domain.PartialTranscript) {
		updates <- update
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Cancel() })
	return session, updates
}

func pushOMLXAudio(t *testing.T, session domain.StreamingSTTSession, milliseconds int, level float32) {
	t.Helper()
	samples := make([]float32, wavRate*milliseconds/1000)
	for index := range samples {
		samples[index] = float32(float64(level) * math.Sin(2*math.Pi*440*float64(index)/wavRate))
	}
	format := domain.AudioFormat{SampleRate: wavRate, Channels: 1}
	if err := session.PushAudio(domain.AudioChunk{Format: format, Samples: samples}); err != nil {
		t.Fatal(err)
	}
}

func TestOMLXStreamUpdatesAndFinish(t *testing.T) {
	for _, extra := range []int{0, 200} {
		t.Run(fmt.Sprintf("extra_%dms", extra), func(t *testing.T) {
			var requests atomic.Int32
			session, updates := startOMLXTestStream(t, func(writer http.ResponseWriter, req *http.Request) {
				file, _, err := req.FormFile("file")
				if err != nil {
					t.Error(err)
					return
				}
				defer file.Close()
				index := requests.Add(1)
				fmt.Fprintf(writer, `{"text":%q,"language":"zh"}`, []string{"", "你", "你好", "你好啊"}[index])
			})
			expect := func(text string, final bool) {
				t.Helper()
				select {
				case update := <-updates:
					if update.Text != text || update.Final != final || update.Language != "zh" {
						t.Fatalf("unexpected update: %+v", update)
					}
				case <-time.After(2 * time.Second):
					t.Fatalf("missing update %q", text)
				}
			}
			pushOMLXAudio(t, session, 500, 0.02)
			expect("你", false)
			pushOMLXAudio(t, session, 400, 0.05)
			expect("你好", false)
			want, calls := "你好", int32(2)
			if extra > 0 {
				pushOMLXAudio(t, session, extra, 0.05)
				want, calls = "你好啊", 3
			}
			result, err := session.Finish(context.Background())
			if err != nil || result.Text != want || requests.Load() != calls {
				t.Fatalf("finish: %+v, %v, requests=%d", result, err, requests.Load())
			}
			expect(want, true)
		})
	}
}

func TestOMLXStreamPauseAndResume(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		var lengths []int
		session := &omlxStreamSession{ctx: ctx, stop: stop, done: make(chan struct{}),
			transcribe: func(_ context.Context, audio domain.AudioBuffer) (domain.Transcription, error) {
				lengths = append(lengths, len(audio.Samples)*1000/wavRate)
				return domain.Transcription{Text: "你好"}, nil
			},
		}
		go session.preview(100 * time.Millisecond)
		push := func(ms int, level float32) {
			pushOMLXAudio(t, session, ms, level)
			time.Sleep(110 * time.Millisecond)
			synctest.Wait()
		}
		push(500, 0.05)
		for range 20 {
			push(100, 0)
		}
		if len(lengths) < 1 || lengths[0] != 500 {
			t.Fatal(lengths)
		}
		before := len(lengths)
		push(100, 0.02)
		if len(lengths) == before || lengths[len(lengths)-1] >= 2600 {
			t.Fatalf("resume should send the new tail, not the whole buffer: %v", lengths)
		}
		push(2000, 0)
		result, err := session.Finish(t.Context())
		if err != nil || result.Text == "" {
			t.Fatal(result, err, lengths)
		}
	})
}

func TestOMLXStreamSendsOnlyNewAudio(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		var lengths []int
		var n int
		session := &omlxStreamSession{ctx: ctx, stop: stop, done: make(chan struct{}),
			transcribe: func(_ context.Context, audio domain.AudioBuffer) (domain.Transcription, error) {
				n++
				lengths = append(lengths, len(audio.Samples)*1000/wavRate)
				if n == 1 {
					return domain.Transcription{Text: "你好"}, nil
				}
				return domain.Transcription{Text: "你好世界"}, nil
			},
		}
		go session.preview(100 * time.Millisecond)
		pushOMLXAudio(t, session, 800, 0.05)
		time.Sleep(150 * time.Millisecond)
		synctest.Wait()
		pushOMLXAudio(t, session, 700, 0.05)
		time.Sleep(150 * time.Millisecond)
		synctest.Wait()
		if len(lengths) < 2 || lengths[1] >= 1500 {
			t.Fatalf("second pass should be the new tail plus overlap, not the whole buffer: %v", lengths)
		}
		session.mu.Lock()
		got := session.last.Text
		session.mu.Unlock()
		if got != "你好世界" {
			t.Fatal(got)
		}
	})
}

func TestOMLXStreamSilence(t *testing.T) {
	session, updates := startOMLXTestStream(t, func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected request for silence")
	})
	pushOMLXAudio(t, session, 1000, 0)
	time.Sleep(100 * time.Millisecond)
	_, err := session.Finish(context.Background())
	if !errors.Is(err, domain.ErrNoSpeech) || len(updates) != 0 {
		t.Fatalf("silence: err=%v updates=%d", err, len(updates))
	}
}

func TestOMLXStreamLowGainCallKitSpeech(t *testing.T) {
	session, updates := startOMLXTestStream(t, func(writer http.ResponseWriter, req *http.Request) {
		file, _, err := req.FormFile("file")
		if err != nil {
			t.Error(err)
			return
		}
		defer file.Close()
		fmt.Fprint(writer, `{"text":"贴耳低电平语音","language":"zh"}`)
	})
	// Simulate iOS CallKit low-gain audio: peak ~0.013, rms ~0.0018.
	samples := make([]float32, wavRate/2)
	for i := range samples {
		if i%50 == 0 {
			samples[i] = 0.013
		} else {
			samples[i] = 0.0016
		}
	}
	format := domain.AudioFormat{SampleRate: wavRate, Channels: 1}
	if err := session.PushAudio(domain.AudioChunk{Format: format, Samples: samples}); err != nil {
		t.Fatal(err)
	}
	select {
	case update := <-updates:
		if update.Text != "贴耳低电平语音" || update.Final {
			t.Fatalf("unexpected low-gain partial: %+v", update)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing live partial update for low-gain CallKit audio")
	}
}

func TestOMLXStreamCancel(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	session, updates := startOMLXTestStream(t, func(writer http.ResponseWriter, req *http.Request) {
		_, _ = io.Copy(io.Discard, req.Body)
		close(started)
		select {
		case <-req.Context().Done():
			close(stopped)
		case <-time.After(3 * time.Second):
			t.Error("preview not canceled")
		}
	})
	pushOMLXAudio(t, session, 500, 0.05)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("preview not started")
	}
	deadline := time.After(time.Second)
	if err := session.Cancel(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-deadline:
		t.Fatal("preview request did not stop promptly")
	}
	select {
	case <-session.(*omlxStreamSession).done:
	default:
		t.Fatal("preview loop still running")
	}
	if len(updates) != 0 {
		t.Fatal("unexpected partial after cancel")
	}
}

func TestOMLXRetriesFailedPreviewAndIncludesShortTail(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		calls := 0
		s := &omlxStreamSession{ctx: ctx, stop: stop, done: make(chan struct{}), transcribe: func(context.Context, domain.AudioBuffer) (domain.Transcription, error) {
			calls++
			if calls == 1 {
				return domain.Transcription{}, errors.New("temporary")
			}
			return domain.Transcription{Text: fmt.Sprint(calls)}, nil
		}}
		go s.preview(100 * time.Millisecond)
		pushOMLXAudio(t, s, 500, .04)
		time.Sleep(250 * time.Millisecond)
		synctest.Wait()
		if calls != 2 {
			t.Fatalf("preview attempts = %d", calls)
		}
		pushOMLXAudio(t, s, 50, .04)
		got, err := s.Finish(t.Context())
		if err != nil || got.Text != "3" {
			t.Fatalf("stale final: %v %v", got, err)
		}
	})
}

func TestOMLXBoundaryAlignment(t *testing.T) {
	if _, ok := takeNewText("开会开会", "开会开会讨论"); ok {
		t.Fatal("ambiguous repeated seam")
	}

	if _, ok := takeNewText("今天开会", "先吃饭再开会讨论"); ok {
		t.Fatal("matched inside window")
	}
	for _, tc := range []struct{ prev, window, want string }{{"今天开会", "开会开会", "今天开会开会"}, {"go now", "now now", "go now now"}} {
		add, ok := takeNewText(tc.prev, tc.window)
		if !ok || appendTranscript(tc.prev, add) != tc.want {
			t.Fatal(tc, add)
		}
	}
}

func TestOMLXLongReplayAndPendingCorrection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		var lengths []int
		var updates []string
		s := &omlxStreamSession{ctx: ctx, stop: stop, done: make(chan struct{}), onPartial: func(p domain.PartialTranscript) { updates = append(updates, p.Text) }, transcribe: func(_ context.Context, a domain.AudioBuffer) (domain.Transcription, error) {
			lengths = append(lengths, len(a.Samples)/wavRate)
			return domain.Transcription{Text: []string{"今天开会", "先吃饭再开会讨论", "今天开会先吃饭再开会讨论", "讨论方案", "方案不对改成计划", "今天开会先吃饭再开会讨论计划"}[len(lengths)-1]}, nil
		}}
		go s.preview(100 * time.Millisecond)
		tick := func(ms int) {
			if ms > 0 {
				pushOMLXAudio(t, s, ms, .05)
			}
			time.Sleep(105 * time.Millisecond)
			synctest.Wait()
		}
		tick(13000)
		tick(1000)
		s.mu.Lock()
		previewed, replay := s.previewed, s.forceFromStart
		s.mu.Unlock()
		if previewed != 13*wavRate || !replay {
			t.Fatal(previewed, replay)
		}
		tick(0)
		tick(1000)
		if len(lengths) != 4 || lengths[2] != 14 || len(updates) != 3 || updates[2] != "今天开会先吃饭再开会讨论方案" {
			t.Fatal(lengths, updates)
		}
		tick(1000)
		final, err := s.Finish(t.Context())
		if err != nil || final.Text != "今天开会先吃饭再开会讨论计划" || lengths[len(lengths)-1] != 16 {
			t.Fatal(final, err, lengths)
		}
	})
}

func TestOMLXStreamExceeds300SecondsAndPreservesFullTranscript(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		var updates []string
		var maxWindowSamples int
		var callCount int
		s := &omlxStreamSession{
			ctx:  ctx,
			stop: stop,
			done: make(chan struct{}),
			onPartial: func(p domain.PartialTranscript) {
				updates = append(updates, p.Text)
			},
			transcribe: func(_ context.Context, a domain.AudioBuffer) (domain.Transcription, error) {
				callCount++
				if len(a.Samples) > maxWindowSamples {
					maxWindowSamples = len(a.Samples)
				}
				if callCount == 1 {
					return domain.Transcription{Text: "前半段内容", Language: "zh"}, nil
				}
				prev := fmt.Sprintf("第%d句", callCount-1)
				if callCount == 2 {
					prev = "前半段内容"
				}
				return domain.Transcription{Text: prev + fmt.Sprintf("第%d句", callCount), Language: "zh"}, nil
			},
		}
		go s.preview(100 * time.Millisecond)

		// Push 65 * 5s = 325s (> 300s) with periodic preview ticks.
		for i := range 65 {
			pushOMLXAudio(t, s, 5000, 0.05)
			if i%2 == 0 {
				time.Sleep(110 * time.Millisecond)
				synctest.Wait()
			}
		}
		if err := s.ctx.Err(); err != nil {
			t.Fatalf("session cancelled after 325s: %v", err)
		}
		s.mu.Lock()
		bufLen := len(s.audio.Samples)
		base := s.baseSample
		s.mu.Unlock()
		if base == 0 || bufLen > omlxMaxBufferSeconds*wavRate {
			t.Fatalf("expected bounded sliding buffer, got base=%d bufLen=%d", base, bufLen)
		}
		updatesAt325 := len(updates)
		if updatesAt325 < 10 {
			t.Fatalf("expected ongoing partial updates up to 325s, got %d", updatesAt325)
		}

		// Push another 5s at 330s and verify a new partial update arrives past 300s.
		pushOMLXAudio(t, s, 5000, 0.05)
		time.Sleep(110 * time.Millisecond)
		synctest.Wait()
		if len(updates) <= updatesAt325 {
			t.Fatalf("expected additional partial update at 330s, got %d <= %d", len(updates), updatesAt325)
		}

		// Push unpreviewed tail right before Finish so Finish must also transcribe & merge.
		pushOMLXAudio(t, s, 1000, 0.05)
		final, err := s.Finish(t.Context())
		if err != nil {
			t.Fatalf("Finish after 330s failed: %v", err)
		}
		if !strings.HasPrefix(final.Text, "前半段内容") {
			t.Fatalf("Finish lost pre-300s prefix: %q", final.Text)
		}
		if !strings.Contains(final.Text, fmt.Sprintf("第%d句", callCount)) {
			t.Fatalf("Finish missing final tail: %q", final.Text)
		}
		// Every single STT request must stay bounded (never 330s).
		if maxWindowSamples > (omlxMaxReplaySeconds+10)*wavRate {
			t.Fatalf("transcribe window too large: %d samples (%.1fs)", maxWindowSamples, float64(maxWindowSamples)/wavRate)
		}
	})
}

func TestOMLXReplayWindowCappedOnLongAudio(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		var windowSecs []int
		var calls int
		s := &omlxStreamSession{
			ctx:  ctx,
			stop: stop,
			done: make(chan struct{}),
			transcribe: func(_ context.Context, a domain.AudioBuffer) (domain.Transcription, error) {
				calls++
				windowSecs = append(windowSecs, len(a.Samples)/wavRate)
				if calls == 1 {
					return domain.Transcription{Text: "开场白"}, nil
				}
				if calls == 2 {
					return domain.Transcription{Text: "开场白第2段"}, nil
				}
				if calls < 14 {
					return domain.Transcription{Text: fmt.Sprintf("第%d段第%d段", calls-1, calls)}, nil
				}
				if calls == 14 {
					// Spoken correction triggers bounded replay.
					return domain.Transcription{Text: "第13段不对改成"}, nil
				}
				return domain.Transcription{Text: "修正后结尾"}, nil
			},
		}
		go s.preview(100 * time.Millisecond)

		// Push 70s in 5s increments so checkpoints are established along the way.
		for range 14 {
			pushOMLXAudio(t, s, 5000, 0.05)
			time.Sleep(110 * time.Millisecond)
			synctest.Wait()
		}
		// Replay ticks after seam mismatch and spoken correction.
		time.Sleep(110 * time.Millisecond)
		synctest.Wait()
		time.Sleep(110 * time.Millisecond)
		synctest.Wait()

		for i, sec := range windowSecs {
			if sec > omlxMaxReplaySeconds+10 {
				t.Fatalf("call %d sent %ds > capped replay window (%ds): %v", i, sec, omlxMaxReplaySeconds, windowSecs)
			}
		}
		final, err := s.Finish(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(final.Text, "开场白") || !strings.Contains(final.Text, "修正后结尾") {
			t.Fatalf("unexpected final transcript: %q", final.Text)
		}
	})
}

func TestOMLXContinuousReplay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		var want, locked string
		s := &omlxStreamSession{ctx: ctx, stop: stop, done: make(chan struct{}), transcribe: func(_ context.Context, a domain.AudioBuffer) (domain.Transcription, error) {
			if len(a.Samples) > 26 {
				t.Errorf("replayed %ds", len(a.Samples))
			}
			var b strings.Builder
			for _, v := range a.Samples {
				b.WriteRune('一' + rune(v))
			}
			return domain.Transcription{Text: b.String()}, nil
		}}
		go s.preview(time.Second)
		for i := 1; i <= 181; i++ {
			want += string('一' + rune(i))
			if err := s.PushAudio(domain.AudioChunk{Format: domain.AudioFormat{SampleRate: 1, Channels: 1}, Samples: []float32{float32(i)}}); err != nil {
				t.Fatal(err)
			}
			if i == 181 {
				break
			}
			s.mu.Lock()
			s.forceFromStart = true
			s.mu.Unlock()
			time.Sleep(time.Second)
			synctest.Wait()
			if s.last.Text != want || !strings.HasPrefix(s.last.Text, locked) {
				t.Fatalf("%ds: %q want %q", i, s.last.Text, want)
			}
			if i == 24 && len(s.checkpoints) < 24 {
				t.Errorf("24s lost checkpoints: %d", len(s.checkpoints))
			}
			if s.baseSample > 0 {
				locked = string([]rune(want)[:s.baseSample])
				if s.committedPrefix != locked {
					t.Fatal(i, s.committedPrefix)
				}
			}
		}
		final, err := s.Finish(t.Context())
		if err != nil || final.Text != want || locked == "" {
			t.Fatal(final, err)
		}
	})
}

func TestOMLXConcurrentTrim(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	started, release := make(chan struct{}), make(chan struct{})
	s := &omlxStreamSession{ctx: ctx, stop: stop, done: make(chan struct{}), transcribe: func(_ context.Context, a domain.AudioBuffer) (domain.Transcription, error) {
		select {
		case <-started:
			if a.Samples[0] == .1 {
				return domain.Transcription{Text: "开场"}, nil
			}
			return domain.Transcription{Text: "尾声"}, nil
		default:
			close(started)
		}
		<-release
		for _, v := range a.Samples {
			if v != .1 {
				t.Error("clip overwritten")
				break
			}
		}
		return domain.Transcription{Text: "开场"}, nil
	}}
	go s.preview(time.Millisecond)
	push := func(seconds int, value float32) {
		samples := make([]float32, seconds*wavRate)
		for i := range samples {
			samples[i] = value
		}
		if err := s.PushAudio(domain.AudioChunk{Format: domain.AudioFormat{SampleRate: wavRate, Channels: 1}, Samples: samples}); err != nil {
			t.Fatal(err)
		}
	}
	push(20, .1)
	<-started
	push(75, .2)
	close(release)
	got, err := s.Finish(t.Context())
	if err != nil || !strings.HasPrefix(got.Text, "开场") {
		t.Fatal(got, err)
	}
}

func TestOMLXRepairBeforeRelease(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	s := &omlxStreamSession{
		ctx:       ctx,
		audio:     domain.AudioBuffer{Format: domain.AudioFormat{SampleRate: 1, Channels: 1}, Samples: make([]float32, 91)},
		previewed: 90,
		last:      domain.Transcription{Text: strings.Repeat("字", 90)},
		longest:   90,
	}
	s.transcribe = func(context.Context, domain.AudioBuffer) (domain.Transcription, error) {
		return domain.Transcription{}, domain.ErrNoSpeech
	}
	if s.repairBoundary(1) == nil || s.baseSample != 0 || len(s.audio.Samples) != 91 {
		t.Fatal("released unconfirmed audio")
	}
	s.transcribe = func(_ context.Context, clip domain.AudioBuffer) (domain.Transcription, error) {
		if len(clip.Samples) > 25 {
			t.Fatal("unbounded replay")
		}
		return domain.Transcription{Text: strings.Repeat("字", len(clip.Samples))}, nil
	}
	if err := s.repairBoundary(1); err != nil || s.baseSample != 45 || s.committedPrefix != strings.Repeat("字", 45) || len(s.audio.Samples) != 46 {
		t.Fatal(err, s.baseSample, s.committedPrefix)
	}
}

func TestOMLXFinishRejectsIncompleteReplay(t *testing.T) {
	for _, tail := range []string{"", strings.Repeat("字", 218)} {
		ctx, stop := context.WithCancel(t.Context())
		s := &omlxStreamSession{ctx: ctx, stop: stop, done: make(chan struct{}), transcribe: func(context.Context, domain.AudioBuffer) (domain.Transcription, error) {
			return domain.Transcription{Text: tail}, nil
		}}
		pushOMLXAudio(t, s, 1000, .1)
		s.recordLocked(wavRate-1, domain.Transcription{Text: strings.Repeat("字", 357)})
		close(s.done)
		if _, err := s.Finish(t.Context()); err == nil {
			t.Fatal("accepted incomplete final")
		}
	}
}

func TestOMLXFinishIncrementalTrailingSilenceReusesPreviewZeroCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		var calls int
		var finals []domain.PartialTranscript
		s := &omlxStreamSession{
			ctx:  ctx,
			stop: stop,
			done: make(chan struct{}),
			onPartial: func(p domain.PartialTranscript) {
				if p.Final {
					finals = append(finals, p)
				}
			},
			transcribe: func(_ context.Context, _ domain.AudioBuffer) (domain.Transcription, error) {
				calls++
				return domain.Transcription{Text: "今天开会讨论发布计划", Language: "zh"}, nil
			},
		}
		go s.preview(100 * time.Millisecond)

		pushOMLXAudio(t, s, 2000, 0.05)
		time.Sleep(120 * time.Millisecond)
		synctest.Wait()
		// Trailing silence (400ms to cover 350ms activeAudioEnd pad, plus 2000ms extra silence).
		pushOMLXAudio(t, s, 500, 0)
		time.Sleep(120 * time.Millisecond)
		synctest.Wait()
		pushOMLXAudio(t, s, 2000, 0)
		callsBeforeFinish := calls
		if callsBeforeFinish == 0 {
			t.Fatal("expected at least one preview call")
		}

		got, usedInc, err := s.FinishIncremental(t.Context())
		if err != nil {
			t.Fatalf("FinishIncremental failed: %v", err)
		}
		if !usedInc {
			t.Fatal("expected usedIncremental=true for trailing silence")
		}
		if calls != callsBeforeFinish {
			t.Fatalf("expected 0 extra transcribe calls on trailing silence, got %d extra", calls-callsBeforeFinish)
		}
		if got.Text != "今天开会讨论发布计划" || got.Language != "zh" {
			t.Fatalf("unexpected result: %+v", got)
		}
		if len(finals) != 1 || finals[0].Text != got.Text || !finals[0].Final {
			t.Fatalf("expected final partial emitted, got %+v", finals)
		}
	})
}

func TestOMLXFinishIncrementalShortTailOnlySendsTailPlusOverlap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		var lengthsMs []int
		s := &omlxStreamSession{
			ctx:  ctx,
			stop: stop,
			done: make(chan struct{}),
			transcribe: func(_ context.Context, audio domain.AudioBuffer) (domain.Transcription, error) {
				lengthsMs = append(lengthsMs, len(audio.Samples)*1000/wavRate)
				if len(lengthsMs) == 1 {
					return domain.Transcription{Text: "今天下午三点开会", Language: "zh"}, nil
				}
				return domain.Transcription{Text: "三点开会讨论一下细节", Language: "zh"}, nil
			},
		}
		go s.preview(100 * time.Millisecond)

		pushOMLXAudio(t, s, 10000, 0.05)
		time.Sleep(120 * time.Millisecond)
		synctest.Wait()
		if len(lengthsMs) != 1 {
			t.Fatalf("expected 1 preview call, got %v", lengthsMs)
		}

		// Push 1s of new tail speech right before FinishIncremental (without waiting for another preview tick).
		pushOMLXAudio(t, s, 1000, 0.05)
		got, usedInc, err := s.FinishIncremental(t.Context())
		if err != nil {
			t.Fatalf("FinishIncremental failed: %v", err)
		}
		if !usedInc {
			t.Fatal("expected usedIncremental=true for short tail")
		}
		if got.Text != "今天下午三点开会讨论一下细节" {
			t.Fatalf("unexpected merged transcript: %q", got.Text)
		}
		if len(lengthsMs) != 2 {
			t.Fatalf("expected exactly 1 incremental tail call, got %v", lengthsMs)
		}
		// Tail (1000ms) + overlap (450ms) = 1450ms, far smaller than full 11000ms buffer.
		if lengthsMs[1] != 1450 {
			t.Fatalf("expected tail+overlap window of 1450ms, got %dms (all=%v)", lengthsMs[1], lengthsMs)
		}
	})
}

func TestOMLXFinishIncrementalFallsBackToReplayOnSeamFailureAndForceFromStart(t *testing.T) {
	t.Run("seam_mismatch_fallback", func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		var lengthsMs []int
		s := &omlxStreamSession{
			ctx:  ctx,
			stop: stop,
			done: make(chan struct{}),
			transcribe: func(_ context.Context, audio domain.AudioBuffer) (domain.Transcription, error) {
				lengthsMs = append(lengthsMs, len(audio.Samples)*1000/wavRate)
				if len(lengthsMs) == 1 {
					// Unaligned seam: cannot merge incrementally.
					return domain.Transcription{Text: "完全不匹配的尾段"}, nil
				}
				return domain.Transcription{Text: "完整重放后的准确文本", Language: "zh"}, nil
			},
		}
		pushOMLXAudio(t, s, 5000, 0.05)
		s.recordLocked(4000*wavRate/1000, domain.Transcription{Text: "之前的前半句", Language: "zh"})
		close(s.done)

		got, usedInc, err := s.FinishIncremental(t.Context())
		if err != nil {
			t.Fatalf("FinishIncremental fallback failed: %v", err)
		}
		if usedInc {
			t.Fatal("expected usedIncremental=false after seam mismatch fallback")
		}
		if got.Text != "完整重放后的准确文本" {
			t.Fatalf("unexpected replay text: %q", got.Text)
		}
		if len(lengthsMs) != 2 || lengthsMs[0] != 1450 || lengthsMs[1] != 5000 {
			t.Fatalf("expected incremental attempt (1450ms) then full replay (5000ms), got %v", lengthsMs)
		}
	})

	t.Run("force_from_start_fallback", func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		var lengthsMs []int
		s := &omlxStreamSession{
			ctx:            ctx,
			stop:           stop,
			done:           make(chan struct{}),
			forceFromStart: true,
			transcribe: func(_ context.Context, audio domain.AudioBuffer) (domain.Transcription, error) {
				lengthsMs = append(lengthsMs, len(audio.Samples)*1000/wavRate)
				return domain.Transcription{Text: "修正后的完整重放", Language: "zh"}, nil
			},
		}
		pushOMLXAudio(t, s, 5000, 0.05)
		s.recordLocked(4000*wavRate/1000, domain.Transcription{Text: "旧文本", Language: "zh"})
		close(s.done)

		got, usedInc, err := s.FinishIncremental(t.Context())
		if err != nil {
			t.Fatalf("FinishIncremental forceFromStart failed: %v", err)
		}
		if usedInc {
			t.Fatal("expected usedIncremental=false when forceFromStart=true")
		}
		if got.Text != "修正后的完整重放" || len(lengthsMs) != 1 || lengthsMs[0] != 5000 {
			t.Fatalf("expected direct full replay (5000ms), got text=%q lengths=%v", got.Text, lengthsMs)
		}
	})

	t.Run("no_prior_preview_fallback", func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		var lengthsMs []int
		s := &omlxStreamSession{
			ctx:  ctx,
			stop: stop,
			done: make(chan struct{}),
			transcribe: func(_ context.Context, audio domain.AudioBuffer) (domain.Transcription, error) {
				lengthsMs = append(lengthsMs, len(audio.Samples)*1000/wavRate)
				return domain.Transcription{Text: "首次整段识别", Language: "zh"}, nil
			},
		}
		pushOMLXAudio(t, s, 3000, 0.05)
		close(s.done)

		got, usedInc, err := s.FinishIncremental(t.Context())
		if err != nil {
			t.Fatalf("FinishIncremental without prior preview failed: %v", err)
		}
		if usedInc {
			t.Fatal("expected usedIncremental=false when no prior preview exists")
		}
		if got.Text != "首次整段识别" || len(lengthsMs) != 1 || lengthsMs[0] != 3000 {
			t.Fatalf("expected direct full replay (3000ms), got text=%q lengths=%v", got.Text, lengthsMs)
		}
	})

	t.Run("conservative_finish_still_replays", func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		var lengthsMs []int
		s := &omlxStreamSession{
			ctx:  ctx,
			stop: stop,
			done: make(chan struct{}),
			transcribe: func(_ context.Context, audio domain.AudioBuffer) (domain.Transcription, error) {
				lengthsMs = append(lengthsMs, len(audio.Samples)*1000/wavRate)
				return domain.Transcription{Text: "保守整段重放文本", Language: "zh"}, nil
			},
		}
		pushOMLXAudio(t, s, 5000, 0.05)
		s.recordLocked(4000*wavRate/1000, domain.Transcription{Text: "之前的前半句", Language: "zh"})
		close(s.done)

		got, err := s.Finish(t.Context())
		if err != nil {
			t.Fatalf("Finish failed: %v", err)
		}
		if got.Text != "保守整段重放文本" || len(lengthsMs) != 1 || lengthsMs[0] != 5000 {
			t.Fatalf("Finish must preserve full replay behavior, got text=%q lengths=%v", got.Text, lengthsMs)
		}
	})
}

func TestOMLXFinishIncrementalQuietTrailingSpeechNotSkipped(t *testing.T) {
	t.Run("quiet_tail_incremental_window", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			var lengthsMs []int
			var finals []domain.PartialTranscript
			s := &omlxStreamSession{
				ctx:  ctx,
				stop: stop,
				done: make(chan struct{}),
				onPartial: func(p domain.PartialTranscript) {
					if p.Final {
						finals = append(finals, p)
					}
				},
				transcribe: func(_ context.Context, audio domain.AudioBuffer) (domain.Transcription, error) {
					lengthsMs = append(lengthsMs, len(audio.Samples)*1000/wavRate)
					switch len(lengthsMs) {
					case 1:
						return domain.Transcription{Text: "今天开会讨论发布计划", Language: "zh"}, nil
					case 2:
						return domain.Transcription{Text: "发布计划", Language: "zh"}, nil
					default:
						return domain.Transcription{Text: "发布计划，最后补充轻声结尾十四个字", Language: "zh"}, nil
					}
				},
			}
			go s.preview(100 * time.Millisecond)

			pushOMLXAudio(t, s, 10000, 0.05)
			time.Sleep(120 * time.Millisecond)
			synctest.Wait()
			// Soft tail (peak 0.005 < PushAudio VAD threshold 0.018):
			// first 500ms lets preview advance to activeAudioEnd (10350ms),
			// then 4000ms remains unpreviewed with activeEnd <= previewed.
			pushOMLXAudio(t, s, 500, 0.005)
			time.Sleep(120 * time.Millisecond)
			synctest.Wait()
			pushOMLXAudio(t, s, 4000, 0.005)
			time.Sleep(120 * time.Millisecond)
			synctest.Wait()

			s.mu.Lock()
			activeEnd := activeAudioEnd(s.audio, s.baseSample, s.lastSpeechSample)
			previewed := s.previewed
			s.mu.Unlock()
			if activeEnd > previewed {
				t.Fatalf("expected VAD activeEnd (%d) <= previewed (%d) for quiet tail", activeEnd, previewed)
			}
			callsBeforeFinish := len(lengthsMs)

			got, usedInc, err := s.FinishIncremental(t.Context())
			if err != nil {
				t.Fatalf("FinishIncremental failed: %v", err)
			}
			if !usedInc {
				t.Fatal("expected usedIncremental=true for quiet trailing speech within incremental window")
			}
			if len(lengthsMs) != callsBeforeFinish+1 {
				t.Fatalf("expected 1 incremental tail call on quiet tail, got lengths=%v", lengthsMs)
			}
			// Unpreviewed tail (14500 - 10350 = 4150ms) + overlap (450ms) = 4600ms, far smaller than 14500ms.
			if gotMs := lengthsMs[len(lengthsMs)-1]; gotMs != 4600 {
				t.Fatalf("expected incremental quiet-tail window 4600ms, got %dms (all=%v)", gotMs, lengthsMs)
			}
			if got.Text != "今天开会讨论发布计划，最后补充轻声结尾十四个字" {
				t.Fatalf("quiet trailing speech was skipped or mismerged: %q", got.Text)
			}
			if len(finals) != 1 || finals[0].Text != got.Text || !finals[0].Final {
				t.Fatalf("expected final partial emitted, got %+v", finals)
			}
		})
	})

	t.Run("quiet_tail_exceeds_incremental_limit_falls_back_to_replay", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			var lengthsMs []int
			s := &omlxStreamSession{
				ctx:  ctx,
				stop: stop,
				done: make(chan struct{}),
				transcribe: func(_ context.Context, audio domain.AudioBuffer) (domain.Transcription, error) {
					lengthsMs = append(lengthsMs, len(audio.Samples)*1000/wavRate)
					if len(lengthsMs) <= 2 {
						return domain.Transcription{Text: "前半段文本", Language: "zh"}, nil
					}
					return domain.Transcription{Text: "前半段文本加上很长的轻声结尾", Language: "zh"}, nil
				},
			}
			go s.preview(100 * time.Millisecond)

			pushOMLXAudio(t, s, 5000, 0.05)
			time.Sleep(120 * time.Millisecond)
			synctest.Wait()
			pushOMLXAudio(t, s, 500, 0.005)
			time.Sleep(120 * time.Millisecond)
			synctest.Wait()
			// 9000ms unpreviewed quiet tail exceeds omlxMaxIncrementalTailSeconds (8s).
			pushOMLXAudio(t, s, 9000, 0.005)
			time.Sleep(120 * time.Millisecond)
			synctest.Wait()

			s.mu.Lock()
			activeEnd := activeAudioEnd(s.audio, s.baseSample, s.lastSpeechSample)
			previewed := s.previewed
			s.mu.Unlock()
			if activeEnd > previewed {
				t.Fatalf("expected VAD activeEnd (%d) <= previewed (%d)", activeEnd, previewed)
			}

			got, usedInc, err := s.FinishIncremental(t.Context())
			if err != nil {
				t.Fatalf("FinishIncremental replay fallback failed: %v", err)
			}
			if usedInc {
				t.Fatal("expected usedIncremental=false when quiet tail exceeds max incremental tail")
			}
			if got.Text != "前半段文本加上很长的轻声结尾" {
				t.Fatalf("unexpected replay text: %q", got.Text)
			}
			if gotMs := lengthsMs[len(lengthsMs)-1]; gotMs != 14500 {
				t.Fatalf("expected full replay window 14500ms, got %dms (all=%v)", gotMs, lengthsMs)
			}
		})
	})

	t.Run("sub_threshold_ambient_noise_reuses_zero_calls", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			var calls int
			s := &omlxStreamSession{
				ctx:  ctx,
				stop: stop,
				done: make(chan struct{}),
				transcribe: func(_ context.Context, _ domain.AudioBuffer) (domain.Transcription, error) {
					calls++
					return domain.Transcription{Text: "只有极低底噪的尾音", Language: "zh"}, nil
				},
			}
			go s.preview(100 * time.Millisecond)

			pushOMLXAudio(t, s, 2000, 0.05)
			time.Sleep(120 * time.Millisecond)
			synctest.Wait()
			// Peak 0.002 < 0.003 silence guard threshold.
			pushOMLXAudio(t, s, 500, 0.002)
			time.Sleep(120 * time.Millisecond)
			synctest.Wait()
			pushOMLXAudio(t, s, 2000, 0.002)
			callsBeforeFinish := calls

			got, usedInc, err := s.FinishIncremental(t.Context())
			if err != nil {
				t.Fatalf("FinishIncremental failed: %v", err)
			}
			if !usedInc {
				t.Fatal("expected usedIncremental=true for sub-threshold ambient noise")
			}
			if calls != callsBeforeFinish {
				t.Fatalf("expected 0 extra transcribe calls for peak < 0.003, got %d extra", calls-callsBeforeFinish)
			}
			if got.Text != "只有极低底噪的尾音" {
				t.Fatalf("unexpected text: %q", got.Text)
			}
		})
	})
}
