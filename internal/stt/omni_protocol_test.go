package stt

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ybbapp/mypeless/internal/domain"
)

func defaultOmniOpts() domain.TranscribeOptions {
	return domain.TranscribeOptions{
		Config: domain.STTConfig{
			Provider: domain.STTSGLangOmni,
			Model:    "Qwen3-ASR-1.7B-4bit",
			Language: "zh-CN",
		},
		ContextualStrings: []string{"Mypeless", "Qwen3-ASR"},
	}
}

func makeLoudChunk(seconds float64, amp float32) domain.AudioChunk {
	n := int(seconds * omniSampleRate)
	samples := make([]float32, n)
	for i := range samples {
		if i%2 == 0 {
			samples[i] = amp
		} else {
			samples[i] = -amp
		}
	}
	return domain.AudioChunk{
		Format:  domain.AudioFormat{SampleRate: omniSampleRate, Channels: 1},
		Samples: samples,
	}
}

func makeSilentChunk(seconds float64) domain.AudioChunk {
	return domain.AudioChunk{
		Format:  domain.AudioFormat{SampleRate: omniSampleRate, Channels: 1},
		Samples: make([]float32, int(seconds*omniSampleRate)),
	}
}

func TestOmniStreamDualChannelAndEarlyPieces(t *testing.T) {
	var (
		mu             sync.Mutex
		gotSessionUpd  map[string]any
		gotFinalForms  []map[string]string
		wsAppendsCount atomic.Int32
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
				if json.Unmarshal(data, &msg) != nil {
					continue
				}
				switch msg["type"] {
				case "session.update":
					sess, _ := msg["session"].(map[string]any)
					mu.Lock()
					gotSessionUpd = sess
					mu.Unlock()
					ack, _ := json.Marshal(map[string]any{
						"type":       "transcription_session.updated",
						"session_id": "rt-sess-42",
					})
					_ = conn.Write(r.Context(), websocket.MessageText, ack)
				case "input_audio_buffer.append":
					n := wsAppendsCount.Add(1)
					if n == 1 {
						seg, _ := json.Marshal(map[string]any{
							"type":        "transcription.segment",
							"event_index": 1,
							"segment_id":  0,
							"text":        "你好 Mypeless",
							"is_final":    false,
						})
						_ = conn.Write(r.Context(), websocket.MessageText, seg)
					}
				}
			}
		case "/v1/audio/transcriptions":
			if err := r.ParseMultipartForm(32 << 20); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			form := map[string]string{
				"model":                       r.FormValue("model"),
				"stream":                      r.FormValue("stream"),
				"audio_layout":                r.FormValue("audio_layout"),
				"stop_at_end_of_text":         r.FormValue("stop_at_end_of_text"),
				"stop_on_token_loop":          r.FormValue("stop_on_token_loop"),
				"include_generation_metadata": r.FormValue("include_generation_metadata"),
				"language":                    r.FormValue("language"),
				"prompt":                      r.FormValue("prompt"),
				"realtime_session":            r.FormValue("realtime_session"),
				"realtime_piece_end":          r.FormValue("realtime_piece_end"),
			}
			mu.Lock()
			gotFinalForms = append(gotFinalForms, form)
			idx := len(gotFinalForms)
			mu.Unlock()

			text := "第二段"
			if idx == 1 {
				text = "第一段"
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, ":\n\n")
			_, _ = fmt.Fprintf(w, "data: {\"type\":\"transcript.text.done\",\"text\":%q,\"generation_metadata\":{\"generated_token_count\":8,\"language\":\"zh\",\"finish_reason\":\"stop\"}}\n\n", text)
			_, _ = fmt.Fprintf(w, "data: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var port int
	_, _ = fmt.Sscanf(strings.TrimPrefix(srv.URL, "http://127.0.0.1:"), "%d", &port)
	engine := NewOmni(nil)
	// Use accelerated piece thresholds so the test runs in <1s while exercising real EarlyPieces logic.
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

	partialCh := make(chan domain.PartialTranscript, 4)
	session, err := engine.StartStream(context.Background(), defaultOmniOpts(), func(p domain.PartialTranscript) {
		partialCh <- p
	})
	if err != nil {
		t.Fatalf("StartStream: %v", err)
	}

	// Push loud + 300ms pause + loud (>1s) so EarlyPieces cuts at the pause.
	_ = session.PushAudio(makeLoudChunk(0.5, 0.3))
	_ = session.PushAudio(makeSilentChunk(0.35))
	_ = session.PushAudio(makeLoudChunk(0.4, 0.3))

	select {
	case p := <-partialCh:
		if p.Text != "你好 Mypeless" {
			t.Fatalf("unexpected partial: %+v", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for realtime partial")
	}

	// Wait for background EarlyPieces SSE submission.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(gotFinalForms)
		mu.Unlock()
		if n >= 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	tr, err := session.Finish(context.Background())
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if tr.Text != "第一段第二段" {
		t.Fatalf("joined text = %q, want %q", tr.Text, "第一段第二段")
	}

	mu.Lock()
	defer mu.Unlock()
	if gotSessionUpd["input_audio_format"] != "pcm16" || gotSessionUpd["turn_detection"] != nil || gotSessionUpd["language"] != "zh" {
		t.Fatalf("unexpected session.update: %+v", gotSessionUpd)
	}
	if gotSessionUpd["final_prompt"] != "Mypeless\nQwen3-ASR" {
		t.Fatalf("unexpected final_prompt: %q", gotSessionUpd["final_prompt"])
	}
	if len(gotFinalForms) < 2 {
		t.Fatalf("expected EarlyPiece + tail Final (>=2 requests), got %d", len(gotFinalForms))
	}
	piece := gotFinalForms[0]
	if piece["realtime_session"] != "rt-sess-42" || piece["realtime_piece_end"] == "" || piece["audio_layout"] != "voxt_swift" {
		t.Fatalf("unexpected EarlyPiece form: %+v", piece)
	}
	tail := gotFinalForms[1]
	if tail["realtime_session"] != "rt-sess-42" || tail["realtime_piece_end"] != "" {
		t.Fatalf("unexpected tail form: %+v", tail)
	}
}

func TestOmniConnRefusedSingleRetry(t *testing.T) {
	// Reserve and immediately close a port to guarantee dial ECONNREFUSED.
	deadSrv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	var deadPort int
	_, _ = fmt.Sscanf(strings.TrimPrefix(deadSrv.URL, "http://127.0.0.1:"), "%d", &deadPort)
	deadSrv.Close()

	liveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: {\"type\":\"transcript.text.done\",\"text\":\"重试成功\",\"generation_metadata\":{\"generated_token_count\":4,\"language\":\"zh\",\"finish_reason\":\"stop\"}}\n\n")
		_, _ = fmt.Fprintf(w, "data: [DONE]\n\n")
	}))
	defer liveSrv.Close()
	var livePort int
	_, _ = fmt.Sscanf(strings.TrimPrefix(liveSrv.URL, "http://127.0.0.1:"), "%d", &livePort)

	var calls atomic.Int32
	engine := NewOmni(nil)
	dummyMgr := NewOmniManager(WithOmniManagerHome(func() (string, error) { return t.TempDir(), nil }))
	engine.endpointFn = func(context.Context, string) (*omniLease, error) {
		if calls.Add(1) == 1 {
			return &omniLease{mgr: dummyMgr, ep: OmniEndpoint{Host: "127.0.0.1", Port: deadPort, ModelID: "Qwen3-ASR-1.7B-4bit"}}, nil
		}
		return &omniLease{mgr: dummyMgr, ep: OmniEndpoint{Host: "127.0.0.1", Port: livePort, ModelID: "Qwen3-ASR-1.7B-4bit"}}, nil
	}

	got, err := engine.Transcribe(context.Background(), testAudio(), defaultOmniOpts())
	if err != nil {
		t.Fatalf("expected transparent single retry to succeed, got %v", err)
	}
	if got.Text != "重试成功" || calls.Load() != 2 {
		t.Fatalf("got=%+v calls=%d", got, calls.Load())
	}
}

func TestOmniEchoTrimming(t *testing.T) {
	terms := []string{"Mypeless", "Qwen3-ASR", "PureGo"}

	// Normal speech ending with a term inside a sentence: zero recheck request.
	recheckCalls := 0
	noRecheck := func(context.Context) (string, error) {
		recheckCalls++
		return "", nil
	}
	normal := "我们用 Mypeless。"
	if got := trimOmniEcho(context.Background(), normal, false, terms, noRecheck); got != normal || recheckCalls != 0 {
		t.Fatalf("normal text mutated or rechecked: got=%q calls=%d", got, recheckCalls)
	}

	// Certain echo: >=2 terms in prompt order as standalone trailing sentence -> dropped.
	echoed := "今天天气真好。Mypeless, Qwen3-ASR."
	got := trimOmniEcho(context.Background(), echoed, false, terms, func(context.Context) (string, error) {
		recheckCalls++
		return "今天天气真好。", nil
	})
	if got != "今天天气真好。" || recheckCalls != 1 {
		t.Fatalf("certain echo trim: got=%q calls=%d", got, recheckCalls)
	}

	// Suspicious single term: dropped when plain transcript didn't hear it.
	single := "请帮我打开设置。PureGo."
	got = trimOmniEcho(context.Background(), single, false, terms, func(context.Context) (string, error) {
		return "请帮我打开设置。", nil
	})
	if got != "请帮我打开设置。" {
		t.Fatalf("suspicious single echo should drop, got %q", got)
	}

	// Suspicious single term: kept when plain transcript actually heard the term.
	got = trimOmniEcho(context.Background(), single, false, terms, func(context.Context) (string, error) {
		return "请帮我打开设置。PureGo。", nil
	})
	if got != single {
		t.Fatalf("spoken single term should be kept, got %q", got)
	}

	// Token-budget cutoff partial term tail: strips partial "Qwen3-", leaving complete term "Mypeless".
	if cut, found, certain := omniEchoTail("测试一下。Mypeless, Qwen3-", terms, true); cut <= 0 || certain || len(found) != 1 || found[0] != "Mypeless" {
		t.Fatalf("cutoff partial term tail: cut=%d found=%v certain=%v", cut, found, certain)
	}
}
