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

	tr, incremental, err := session.(domain.IncrementalStreamingSTTSession).FinishIncremental(context.Background())
	if err != nil || !incremental {
		t.Fatalf("incremental=%v, err=%v", incremental, err)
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

func TestOmniStreamLong90sPlusWithEarlyPiecesAndRollover(t *testing.T) {
	var (
		mu             sync.Mutex
		wsConnCount    atomic.Int32
		totalAppends   atomic.Int32
		gotFinalForms  []map[string]string
		gotPartials    []domain.PartialTranscript
		partialUpdated = make(chan domain.PartialTranscript, 64)
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/realtime":
			connID := wsConnCount.Add(1)
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer conn.CloseNow()
			localAppends := 0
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
					ack, _ := json.Marshal(map[string]any{
						"type":       "transcription_session.updated",
						"session_id": fmt.Sprintf("rt-long-%d", connID),
					})
					_ = conn.Write(r.Context(), websocket.MessageText, ack)
				case "input_audio_buffer.append":
					localAppends++
					n := totalAppends.Add(1)
					// Emit live segment updates throughout the stream.
					if localAppends == 1 || localAppends%10 == 0 {
						segText := fmt.Sprintf("段%d词%d", connID, n)
						seg, _ := json.Marshal(map[string]any{
							"type":        "transcription.segment",
							"event_index": localAppends,
							"segment_id":  localAppends / 300,
							"text":        segText,
							"is_final":    false,
						})
						_ = conn.Write(r.Context(), websocket.MessageText, seg)
					}
					// Simulate server-side error on the first WS after ~30s of audio (300 frames).
					if connID == 1 && localAppends == 300 {
						errEv, _ := json.Marshal(map[string]any{
							"type": "error",
							"error": map[string]any{
								"type": "server_error",
								"code": "realtime_decode_failed",
							},
						})
						_ = conn.Write(r.Context(), websocket.MessageText, errEv)
						return
					}
					// Simulate a temporary slow server stall on the second WS to trigger backpressure recovery.
					if connID == 2 && localAppends == 50 {
						time.Sleep(150 * time.Millisecond)
					}
				}
			}
		case "/v1/audio/transcriptions":
			if err := r.ParseMultipartForm(64 << 20); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			form := map[string]string{
				"language":            r.FormValue("language"),
				"realtime_session":    r.FormValue("realtime_session"),
				"realtime_piece_end":  r.FormValue("realtime_piece_end"),
				"guess_auto_language": r.FormValue("guess_auto_language"),
			}
			mu.Lock()
			gotFinalForms = append(gotFinalForms, form)
			idx := len(gotFinalForms)
			mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, "data: {\"type\":\"transcript.text.done\",\"text\":\"片%d\",\"generation_metadata\":{\"generated_token_count\":6,\"language\":\"zh\",\"finish_reason\":\"stop\"}}\n\n", idx)
			_, _ = fmt.Fprintf(w, "data: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var port int
	_, _ = fmt.Sscanf(strings.TrimPrefix(srv.URL, "http://127.0.0.1:"), "%d", &port)
	engine := NewOmni(nil)
	// Fast reconnect & proactive rollover before 128s cap, using real 20s/10s/15s/25s EarlyPieces math on 96s audio.
	engine.reconnectInit = 20 * time.Millisecond
	engine.reconnectMax = 50 * time.Millisecond
	engine.rolloverBytes = 40 * omniSampleRate * 2 // trigger proactive rollover well inside 96s
	engine.maxQueuedBytes = 10 * omniSampleRate * 2
	engine.endpointFn = func(context.Context, string) (*omniLease, error) {
		return &omniLease{
			mgr: NewOmniManager(WithOmniManagerHome(func() (string, error) { return t.TempDir(), nil })),
			ep:  OmniEndpoint{Host: "127.0.0.1", Port: port, ModelID: "Qwen3-ASR-1.7B-4bit", Model: "Qwen3-ASR-1.7B-4bit"},
		}, nil
	}

	opts := defaultOmniOpts()
	opts.Config.Language = "" // verify guess_auto_language is NOT sent even in auto mode
	session, err := engine.StartStream(context.Background(), opts, func(p domain.PartialTranscript) {
		mu.Lock()
		gotPartials = append(gotPartials, p)
		mu.Unlock()
		select {
		case partialUpdated <- p:
		default:
		}
	})
	if err != nil {
		t.Fatalf("StartStream: %v", err)
	}

	// Push 96s of audio (loud speech blocks with 0.4s pauses every 15s) in 100ms chunks.
	// At ~30s, conn #1 returns an error event -> client must reconnect automatically.
	// Across >60s -> client must keep emitting live partials including text from post-60s WS connections.
	loud := makeLoudChunk(0.1, 0.3)
	silent := makeSilentChunk(0.1)
	for sec := 0; sec < 96; sec++ {
		for sub := 0; sub < 10; sub++ {
			if sec%15 == 14 && sub >= 6 {
				_ = session.PushAudio(silent)
			} else {
				_ = session.PushAudio(loud)
			}
			// Give background WS loops/reconnects time to process frames smoothly after the injected error at ~30s.
			if sec == 30 && sub == 5 {
				time.Sleep(150 * time.Millisecond)
			} else if sec == 75 && sub == 5 {
				time.Sleep(100 * time.Millisecond)
			} else {
				time.Sleep(2 * time.Millisecond)
			}
		}
	}

	// Wait briefly for trailing post-60s segment updates.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if wsConnCount.Load() >= 2 && totalAppends.Load() > 650 {
			mu.Lock()
			hasPost60 := len(gotPartials) > 0 && strings.Contains(gotPartials[len(gotPartials)-1].Text, "段2")
			mu.Unlock()
			if hasPost60 {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Also allow EarlyPieces to catch up before Finish.
	time.Sleep(150 * time.Millisecond)

	tr, err := session.Finish(context.Background())
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}

	mu.Lock()
	partials := append([]domain.PartialTranscript(nil), gotPartials...)
	forms := append([]map[string]string(nil), gotFinalForms...)
	mu.Unlock()

	if wsConnCount.Load() < 2 {
		t.Fatalf("expected WS reconnect/rollover (>=2 connections), got %d", wsConnCount.Load())
	}
	if len(partials) == 0 {
		t.Fatal("expected live partials during 96s stream, got none")
	}
	lastPartial := partials[len(partials)-1].Text
	if !strings.Contains(lastPartial, "段1词") {
		t.Fatalf("expected pre-rollover prefix preserved in live partial, got %q", lastPartial)
	}
	if !strings.Contains(lastPartial, "段2词") {
		t.Fatalf("expected post-reconnect live partial updates after 30s/60s, got %q", lastPartial)
	}
	if len(forms) < 4 {
		t.Fatalf("expected multiple EarlyPieces + tail Final (>=4 requests) for 96s audio, got %d", len(forms))
	}
	var wantParts []string
	for i, f := range forms {
		wantParts = append(wantParts, fmt.Sprintf("片%d", i+1))
		if f["guess_auto_language"] != "" {
			t.Fatalf("request %d unexpectedly sent guess_auto_language=%q", i+1, f["guess_auto_language"])
		}
	}
	wantText := strings.Join(wantParts, "")
	if tr.Text != wantText {
		t.Fatalf("Finish text = %q, want %q (forms=%d)", tr.Text, wantText, len(forms))
	}
}

func TestOmniStreamLanguageHintAndNoGuessAutoLanguage(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		wantHint string
	}{
		{name: "zh hint", input: "zh", wantHint: "zh"},
		{name: "explicit en", input: "en", wantHint: "en"},
		{name: "auto empty", input: "", wantHint: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var (
				mu         sync.Mutex
				sessionCfg map[string]any
				finalForm  map[string]string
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
						if msg["type"] == "session.update" {
							sess, _ := msg["session"].(map[string]any)
							mu.Lock()
							sessionCfg = sess
							mu.Unlock()
							ack, _ := json.Marshal(map[string]any{
								"type":       "transcription_session.updated",
								"session_id": "rt-lang-1",
							})
							_ = conn.Write(r.Context(), websocket.MessageText, ack)
						}
					}
				case "/v1/audio/transcriptions":
					_ = r.ParseMultipartForm(8 << 20)
					mu.Lock()
					finalForm = map[string]string{
						"language":            r.FormValue("language"),
						"guess_auto_language": r.FormValue("guess_auto_language"),
					}
					mu.Unlock()
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = fmt.Fprintf(w, "data: {\"type\":\"transcript.text.done\",\"text\":\"ok\",\"generation_metadata\":{\"generated_token_count\":2,\"language\":\"zh\",\"finish_reason\":\"stop\"}}\n\n")
					_, _ = fmt.Fprintf(w, "data: [DONE]\n\n")
				}
			}))
			defer srv.Close()

			var port int
			_, _ = fmt.Sscanf(strings.TrimPrefix(srv.URL, "http://127.0.0.1:"), "%d", &port)
			engine := NewOmni(nil)
			engine.endpointFn = func(context.Context, string) (*omniLease, error) {
				return &omniLease{
					mgr: NewOmniManager(WithOmniManagerHome(func() (string, error) { return t.TempDir(), nil })),
					ep:  OmniEndpoint{Host: "127.0.0.1", Port: port, ModelID: "Qwen3-ASR-0.6B-4bit", Model: "Qwen3-ASR-0.6B-4bit"},
				}, nil
			}

			opts := defaultOmniOpts()
			opts.Config.Language = tc.input
			session, err := engine.StartStream(context.Background(), opts, nil)
			if err != nil {
				t.Fatalf("StartStream: %v", err)
			}
			_ = session.PushAudio(makeLoudChunk(0.2, 0.3))
			if _, err := session.Finish(context.Background()); err != nil {
				t.Fatalf("Finish: %v", err)
			}

			mu.Lock()
			defer mu.Unlock()
			gotLang, hasLang := sessionCfg["language"]
			if tc.wantHint == "" {
				if hasLang && gotLang != "" {
					t.Fatalf("expected no language in session.update, got %v", gotLang)
				}
			} else if gotLang != tc.wantHint {
				t.Fatalf("session.update language = %v, want %q", gotLang, tc.wantHint)
			}
			if finalForm["language"] != tc.wantHint {
				t.Fatalf("Final language = %q, want %q", finalForm["language"], tc.wantHint)
			}
			if finalForm["guess_auto_language"] != "" {
				t.Fatalf("expected guess_auto_language unset, got %q", finalForm["guess_auto_language"])
			}
		})
	}
}

func TestOmniSilentRolloverRecovery(t *testing.T) {
	var connections atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		id := connections.Add(1)
		if _, _, err := conn.Read(r.Context()); err != nil {
			return
		}
		_ = writeOmniWSJSON(r.Context(), conn, map[string]string{"type": "transcription_session.updated", "session_id": fmt.Sprint(id)})
		for i := 1; ; i++ {
			if _, _, err := conn.Read(r.Context()); err != nil {
				return
			}
			if id != 2 && i == 1 {
				_ = writeOmniWSJSON(r.Context(), conn, map[string]any{"type": "transcription.segment", "event_index": 1, "text": fmt.Sprintf("第%d段", id)})
			}
		}
	}))
	defer srv.Close()
	var port int
	_, _ = fmt.Sscanf(strings.TrimPrefix(srv.URL, "http://127.0.0.1:"), "%d", &port)
	engine := NewOmni(nil)
	engine.endpointFn = func(context.Context, string) (*omniLease, error) {
		return &omniLease{mgr: NewOmniManager(WithOmniManagerHome(func() (string, error) { return t.TempDir(), nil })), ep: OmniEndpoint{Host: "127.0.0.1", Port: port, ModelID: "Qwen3-ASR-1.7B-4bit", Model: "Qwen3-ASR-1.7B-4bit"}}, nil
	}
	updates := make(chan string, 4)
	stream, err := engine.StartStream(t.Context(), defaultOmniOpts(), func(p domain.PartialTranscript) { updates <- p.Text })
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Cancel()
	s := stream.(*omniStreamSession)
	s.mu.Lock()
	s.wsSentBytes = omniWSRolloverBytes - 2*omniFrameBytes
	s.mu.Unlock()
	frame := domain.AudioChunk{Format: domain.AudioFormat{SampleRate: omniSampleRate, Channels: 1}, Samples: make([]float32, omniFrameBytes/2)}
	for i := range frame.Samples {
		frame.Samples[i] = .05
	}
	push := func() {
		if err := s.PushAudio(frame); err != nil {
			t.Fatal(err)
		}
	}
	push()
	select {
	case <-updates:
	case <-time.After(2 * time.Second):
		t.Fatal("missing initial segment")
	}
	push()
	waitSession := func(id string) {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			s.mu.Lock()
			active := s.sessionID
			s.mu.Unlock()
			if active == id {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("session %s never attached", id)
	}
	waitSession("2")
	for range 110 {
		push()
	}
	waitSession("3")
	select {
	case text := <-updates:
		if !strings.Contains(text, "第1段") || !strings.Contains(text, "第3段") {
			t.Fatal(text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("preview stalled")
	}
}

func TestSharedOmniShortFinish(t *testing.T) {
	for _, tc := range []struct {
		name        string
		want        string
		incremental bool
		calls       int32
	}{
		{"silent", "预览", true, 0},
		{"late", "完整", true, 0},
		{"tail", "预览补录", true, 1},
		{"conservative", "补录", false, 1},
		{"empty", "补录", false, 1},
		{"disconnect", "补录", false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			var size atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/audio/transcriptions" {
					calls.Add(1)
					file, header, err := r.FormFile("file")
					if err != nil {
						t.Error(err)
						return
					}
					file.Close()
					size.Store(header.Size - wavHeaderSize)
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "data: {\"type\":\"transcript.text.done\",\"text\":\"补录\",\"generation_metadata\":{\"generated_token_count\":2,\"language\":\"zh\",\"finish_reason\":\"stop\"}}\n\ndata: [DONE]\n\n")
					return
				}
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer conn.CloseNow()
				if _, _, err := conn.Read(r.Context()); err != nil {
					return
				}
				_ = writeOmniWSJSON(r.Context(), conn, map[string]string{"type": "transcription_session.updated", "session_id": "short"})
				for i := 1; ; i++ {
					if _, _, err := conn.Read(r.Context()); err != nil {
						return
					}
					if i == 30 && tc.name != "empty" {
						_ = writeOmniWSJSON(r.Context(), conn, omniRealtimeEvent{Type: "transcription.segment", Index: 1, Text: "预览"})
						if tc.name == "disconnect" {
							return
						}
					}
					if i == 36 && tc.name == "late" {
						_ = writeOmniWSJSON(r.Context(), conn, omniRealtimeEvent{Type: "transcription.segment", Index: 2, Text: "完整"})
					}
				}
			}))
			defer srv.Close()
			var port int
			fmt.Sscanf(strings.TrimPrefix(srv.URL, "http://127.0.0.1:"), "%d", &port)
			engine := NewOmni(nil)
			engine.endpointFn = func(context.Context, string) (*omniLease, error) {
				return &omniLease{mgr: NewOmniManager(), ep: OmniEndpoint{Host: "127.0.0.1", Port: port, ModelID: "Qwen3-ASR-1.7B-4bit", Model: "Qwen3-ASR-1.7B-4bit"}}, nil
			}
			partial := make(chan struct{}, 2)
			session, err := engine.StartStream(t.Context(), defaultOmniOpts(), func(domain.PartialTranscript) { partial <- struct{}{} })
			if err != nil {
				t.Fatal(err)
			}
			defer session.Cancel()
			s := session.(*omniStreamSession)
			_ = s.PushAudio(makeLoudChunk(3, .3))
			if tc.name != "empty" {
				select {
				case <-partial:
				case <-time.After(2 * time.Second):
					t.Fatal("missing preview")
				}
			}
			switch tc.name {
			case "silent":
				_ = s.PushAudio(makeSilentChunk(.5))
			case "late", "tail":
				_ = s.PushAudio(makeLoudChunk(.55, .2))
			case "disconnect":
				deadline := time.Now().Add(time.Second)
				for {
					s.mu.Lock()
					dropped := s.wsGen > 1
					s.mu.Unlock()
					if dropped {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("socket still attached")
					}
					time.Sleep(time.Millisecond)
				}
			}
			var result domain.Transcription
			var incremental bool
			if tc.name == "conservative" {
				result, err = s.Finish(t.Context())
			} else {
				result, incremental, err = s.FinishIncremental(t.Context())
			}
			if err != nil || result.Text != tc.want || incremental != tc.incremental || calls.Load() != tc.calls {
				t.Fatal(result, incremental, calls.Load(), err)
			}
			if tc.calls > 0 && (size.Load() < 3*omniSampleRate*2) != (tc.name == "tail") {
				t.Fatalf("unexpected PCM size %d", size.Load())
			}
		})
	}
}
