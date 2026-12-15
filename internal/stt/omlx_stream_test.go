package stt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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
		samples[index] = level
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
