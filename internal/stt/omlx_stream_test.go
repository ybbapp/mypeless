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
