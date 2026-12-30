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

func TestOmniEchoTrimmingRegression891AndHardening(t *testing.T) {
	// Exact #891 prompt suffix: term #39 ("蒋老师") followed by 60 terms in exact prompt order.
	prompt891 := []string{
		"占位词", "蒋老师", "CEC", "HDMI", "DB", "PR", "SQL", "TZ", "CA", "Decision",
		"Prompt", "Vegetable", "CO", "HomeKit", "iCloud", "叶哥", "ELI5", "JS", "Command", "WebSocket",
		"Gemini", "ID", "Tab", "Agent", "RTK", "QA", "V2EX", "Android", "Windows", "iOS",
		"macOS", "Apple", "JSON", "微信", "Plus", "API", "Agent Loop", "Antigravity", "Apple TV", "BlackHole",
		"CID", "CLI", "DDL", "DeepSeek", "Git", "Git Flow", "Herdr", "JSBridge", "MAC 地址", "Mac mini",
		"Mypeless", "OTel", "OpenAI", "Potato Mode", "Profile", "Sense Local", "Skill", "Spotify", "Surge", "Team Leader",
		"Typeless", "Vibe Coding",
	}
	echo891 := "Ning老师， CEC， HDMI， DB， PR， SQL， TZ， CA， Decision， Prompt， Vegetable， CO， HomeKit， iCloud，叶哥，ELI5，JS， Command， WebSocket，Gemini，ID，Tab，Agent，RTK，QA，V2EX，Android，Windows，iOS，macOS，Apple，JSON，微信，Plus，API，Agent Loop，Antigravity，Apple TV，BlackHole，CID，CLI，DDL，DeepSeek，Git，Git Flow，Herdr，JSBridge，MAC 地址，Mac mini，Mypeless，OTel，OpenAI，Potato Mode，Profile，Sense Local，Skill，Spotify，Surge，Team Leader，Typeless，Vibe Coding。"

	t.Run("exact 891 after spoken sentence", func(t *testing.T) {
		spoken := "把这个安装位置变成薄片。"
		full := spoken + echo891
		recheckCalls := 0
		got := trimOmniEcho(context.Background(), full, false, prompt891, func(context.Context) (string, error) {
			recheckCalls++
			return spoken, nil
		})
		if got != spoken || recheckCalls != 1 {
			t.Fatalf("got=%q calls=%d, want %q (1 call)", got, recheckCalls, spoken)
		}
		// Must also trim cleanly with nil recheck (WS preview guard).
		if gotNil := trimOmniEcho(context.Background(), full, false, prompt891, nil); gotNil != spoken {
			t.Fatalf("nil recheck got=%q, want %q", gotNil, spoken)
		}
	})

	t.Run("exact 891 standalone tail", func(t *testing.T) {
		got := trimOmniEcho(context.Background(), echo891, false, prompt891, func(context.Context) (string, error) {
			return "", nil
		})
		if got != "" {
			t.Fatalf("standalone 891 got=%q, want empty", got)
		}
		if gotNil := trimOmniEcho(context.Background(), echo891, false, prompt891, nil); gotNil != "" {
			t.Fatalf("standalone 891 nil recheck got=%q, want empty", gotNil)
		}
	})

	t.Run("mid-list garbled item in 5-term prompt-order echo", func(t *testing.T) {
		terms := []string{"Alpha", "Beta", "Gamma", "Delta", "Epsilon"}
		input := "今天先这样。Alpha, Beta, Gammma, Delta, Epsilon。"
		got := trimOmniEcho(context.Background(), input, false, terms, func(context.Context) (string, error) {
			return "今天先这样。", nil
		})
		if got != "今天先这样。" {
			t.Fatalf("mid-list garbled got=%q, want %q", got, "今天先这样。")
		}
		if gotNil := trimOmniEcho(context.Background(), input, false, terms, nil); gotNil != "今天先这样。" {
			t.Fatalf("mid-list garbled nil recheck got=%q, want %q", gotNil, "今天先这样。")
		}
	})

	t.Run("normal prose followed by terms not falsely eaten", func(t *testing.T) {
		terms := []string{"Mypeless", "Qwen3-ASR", "PureGo"}

		// Normal speech without list comma before first term: zero recheck, kept intact.
		for _, text := range []string{
			"我们用 Mypeless。",
			"我们用 Mypeless 和 Qwen3-ASR 做测试。",
			"我们用 Mypeless, Qwen3-ASR, PureGo。",
		} {
			calls := 0
			got := trimOmniEcho(context.Background(), text, false, terms, func(context.Context) (string, error) {
				calls++
				return "", nil
			})
			if got != text || calls != 0 {
				t.Fatalf("normal prose %q: got=%q calls=%d", text, got, calls)
			}
		}

		// Prose clause + comma + 3 terms when plain transcript actually heard them: kept intact.
		spokenWithList := "今天我们要测试，Mypeless, Qwen3-ASR, PureGo。"
		got := trimOmniEcho(context.Background(), spokenWithList, false, terms, func(context.Context) (string, error) {
			return spokenWithList, nil
		})
		if got != spokenWithList {
			t.Fatalf("heard prose+list mutated: got=%q, want %q", got, spokenWithList)
		}

		// Prose clause + comma + 3 echoed terms when plain only heard the prose clause:
		// trims only the echoed list and preserves the spoken prose prefix.
		gotTrimmed := trimOmniEcho(context.Background(), spokenWithList, false, terms, func(context.Context) (string, error) {
			return "今天我们要测试。", nil
		})
		if gotTrimmed != "今天我们要测试" {
			t.Fatalf("prose prefix eaten: got=%q, want %q", gotTrimmed, "今天我们要测试")
		}

		// With nil recheck (WS preview), 3-term comma list after prose clause is not dropped.
		proseClause := "今天我们要测试的是，Mypeless, Qwen3-ASR, PureGo。"
		if gotNil := trimOmniEcho(context.Background(), proseClause, false, terms, nil); gotNil != proseClause {
			t.Fatalf("nil recheck mutated prose+3-term list: got=%q, want %q", gotNil, proseClause)
		}
	})
}

func makeAmbientNoiseChunk(seconds float64) domain.AudioChunk {
	// Deterministic ambient noise matching real Mac mic noise floor:
	// RMS ~0.0071 (< 0.012 omniPauseThreshold) with peaks of 0.025.
	n := int(seconds * omniSampleRate)
	samples := make([]float32, n)
	for i := range samples {
		v := float32(0.006)
		if i%40 == 0 {
			v = 0.025
		}
		if i%2 == 1 {
			v = -v
		}
		samples[i] = v
	}
	return domain.AudioChunk{
		Format:  domain.AudioFormat{SampleRate: omniSampleRate, Channels: 1},
		Samples: samples,
	}
}

func TestOmniSilentTailWindowRMS(t *testing.T) {
	loudSessionVAD := AdaptiveVAD{P15: 0.007, P90: 0.3, Threshold: adaptiveMaxThreshold}
	if !testOmniSilentTail(nil, loudSessionVAD) || !testOmniSilentTail([]byte{}, loudSessionVAD) {
		t.Fatal("empty buffer must be silent")
	}

	// Real-world ambient noise floor (RMS ~0.0071, peak 0.025) under a loud-mic session must be treated as silent.
	ambientPCM := convertChunkToPCM16(makeAmbientNoiseChunk(1.4))
	if !testOmniSilentTail(ambientPCM, loudSessionVAD) {
		t.Fatal("ambient noise tail (RMS ~0.007, peak 0.025) should be silent")
	}

	// Speech window (RMS 0.03) must be treated as voiced.
	speechPCM := convertChunkToPCM16(makeLoudChunk(0.2, 0.03))
	if testOmniSilentTail(speechPCM, loudSessionVAD) {
		t.Fatal("speech window (RMS 0.03) should not be silent")
	}

	// Ambient noise followed by a short trailing partial window of speech (20ms at RMS 0.03) must be voiced.
	mixed := append(convertChunkToPCM16(makeAmbientNoiseChunk(0.5)), convertChunkToPCM16(makeLoudChunk(0.02, 0.03))...)
	if testOmniSilentTail(mixed, loudSessionVAD) {
		t.Fatal("ambient noise with voiced trailing partial window should not be silent")
	}

	// Single loud spike producing window RMS >= 0.015 (0.5 / sqrt(800) ≈ 0.0177) must be non-silent.
	spikeChunk := makeSilentChunk(0.05)
	spikeChunk.Samples[10] = 0.5
	if testOmniSilentTail(convertChunkToPCM16(spikeChunk), loudSessionVAD) {
		t.Fatal("loud spike with window RMS >= adaptive threshold should not be silent")
	}
}

func TestOmniFinishIncrementalSkipsAmbientNoiseTailAndTrimsPreviewEcho(t *testing.T) {
	t.Run("skips transcribeFinal on ambient noise tail after preview", func(t *testing.T) {
		var finalCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/audio/transcriptions" {
				finalCalls.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, "data: {\"type\":\"transcript.text.done\",\"text\":\"N.\",\"generation_metadata\":{\"generated_token_count\":2,\"language\":\"zh\",\"finish_reason\":\"stop\"}}\n\ndata: [DONE]\n\n")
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
			_ = writeOmniWSJSON(r.Context(), conn, map[string]string{"type": "transcription_session.updated", "session_id": "ambient-tail"})
			for i := 1; ; i++ {
				if _, _, err := conn.Read(r.Context()); err != nil {
					return
				}
				if i == 30 {
					_ = writeOmniWSJSON(r.Context(), conn, omniRealtimeEvent{
						Type:  "transcription.segment",
						Index: 1,
						Text:  "实时预览已经完整。",
					})
				}
			}
		}))
		defer srv.Close()

		var port int
		_, _ = fmt.Sscanf(strings.TrimPrefix(srv.URL, "http://127.0.0.1:"), "%d", &port)
		engine := NewOmni(nil)
		engine.endpointFn = func(context.Context, string) (*omniLease, error) {
			return &omniLease{
				mgr: NewOmniManager(WithOmniManagerHome(func() (string, error) { return t.TempDir(), nil })),
				ep:  OmniEndpoint{Host: "127.0.0.1", Port: port, ModelID: "Qwen3-ASR-1.7B-4bit", Model: "Qwen3-ASR-1.7B-4bit"},
			}, nil
		}

		partial := make(chan struct{}, 2)
		session, err := engine.StartStream(t.Context(), defaultOmniOpts(), func(domain.PartialTranscript) {
			select {
			case partial <- struct{}{}:
			default:
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		defer session.Cancel()

		_ = session.PushAudio(makeLoudChunk(3.0, 0.3))
		select {
		case <-partial:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for realtime preview")
		}
		// Push 1.4s of ambient-noise PTT release tail (RMS ~0.007, peak 0.025).
		_ = session.PushAudio(makeAmbientNoiseChunk(1.4))

		tr, incremental, err := session.(domain.IncrementalStreamingSTTSession).FinishIncremental(t.Context())
		if err != nil || !incremental {
			t.Fatalf("FinishIncremental: incremental=%v err=%v", incremental, err)
		}
		if tr.Text != "实时预览已经完整。" {
			t.Fatalf("text = %q, want %q", tr.Text, "实时预览已经完整。")
		}
		if got := finalCalls.Load(); got != 0 {
			t.Fatalf("expected 0 final HTTP calls for ambient-noise tail, got %d", got)
		}
	})

	t.Run("trims certain prompt echo from WS preview with zero final calls", func(t *testing.T) {
		var finalCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/audio/transcriptions" {
				finalCalls.Add(1)
				http.Error(w, "unexpected final call", http.StatusInternalServerError)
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
			_ = writeOmniWSJSON(r.Context(), conn, map[string]string{"type": "transcription_session.updated", "session_id": "preview-echo"})
			for i := 1; ; i++ {
				if _, _, err := conn.Read(r.Context()); err != nil {
					return
				}
				if i == 10 {
					_ = writeOmniWSJSON(r.Context(), conn, omniRealtimeEvent{
						Type:  "transcription.segment",
						Index: 1,
						Text:  "正常内容。Ning老师， CEC， HDMI， DB， PR。",
					})
				}
			}
		}))
		defer srv.Close()

		var port int
		_, _ = fmt.Sscanf(strings.TrimPrefix(srv.URL, "http://127.0.0.1:"), "%d", &port)
		engine := NewOmni(nil)
		engine.endpointFn = func(context.Context, string) (*omniLease, error) {
			return &omniLease{
				mgr: NewOmniManager(WithOmniManagerHome(func() (string, error) { return t.TempDir(), nil })),
				ep:  OmniEndpoint{Host: "127.0.0.1", Port: port, ModelID: "Qwen3-ASR-1.7B-4bit", Model: "Qwen3-ASR-1.7B-4bit"},
			}, nil
		}

		opts := defaultOmniOpts()
		opts.ContextualStrings = []string{"蒋老师", "CEC", "HDMI", "DB", "PR"}
		partial := make(chan struct{}, 2)
		session, err := engine.StartStream(t.Context(), opts, func(domain.PartialTranscript) {
			select {
			case partial <- struct{}{}:
			default:
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		defer session.Cancel()

		_ = session.PushAudio(makeLoudChunk(1.0, 0.3))
		select {
		case <-partial:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for realtime preview")
		}
		_ = session.PushAudio(makeAmbientNoiseChunk(0.5))

		tr, incremental, err := session.(domain.IncrementalStreamingSTTSession).FinishIncremental(t.Context())
		if err != nil || !incremental {
			t.Fatalf("FinishIncremental: incremental=%v err=%v", incremental, err)
		}
		if tr.Text != "正常内容。" {
			t.Fatalf("text = %q, want %q", tr.Text, "正常内容。")
		}
		if got := finalCalls.Load(); got != 0 {
			t.Fatalf("expected 0 final HTTP calls, got %d", got)
		}
	})

	t.Run("skips transcribeFinal on ambient noise tail after early piece", func(t *testing.T) {
		var finalCalls atomic.Int32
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
						_ = writeOmniWSJSON(r.Context(), conn, map[string]string{"type": "transcription_session.updated", "session_id": "ep-silent-tail"})
					}
				}
			case "/v1/audio/transcriptions":
				n := finalCalls.Add(1)
				text := "第一段内容。"
				if n > 1 {
					text = "N."
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprintf(w, "data: {\"type\":\"transcript.text.done\",\"text\":%q,\"generation_metadata\":{\"generated_token_count\":6,\"language\":\"zh\",\"finish_reason\":\"stop\"}}\n\ndata: [DONE]\n\n", text)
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

		// Loud speech + 0.7s ambient noise tail (1.2s total); EarlyPieces cuts once at the pause,
		// leaving ~0.35s (< pieceTarget) of ambient noise tail for finish() to skip.
		_ = session.PushAudio(makeLoudChunk(0.5, 0.3))
		_ = session.PushAudio(makeAmbientNoiseChunk(0.7))

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if finalCalls.Load() >= 1 {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if finalCalls.Load() < 1 {
			t.Fatal("timed out waiting for early piece")
		}
		// Give earlyPiecesLoop a moment to record pieceCommitted before FinishIncremental.
		s := session.(*omniStreamSession)
		for time.Now().Before(deadline) {
			s.mu.Lock()
			committed := s.pieceCommitted
			s.mu.Unlock()
			if committed > 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		tr, incremental, err := session.(domain.IncrementalStreamingSTTSession).FinishIncremental(t.Context())
		if err != nil || !incremental {
			t.Fatalf("FinishIncremental: incremental=%v err=%v", incremental, err)
		}
		if tr.Text != "第一段内容。" {
			t.Fatalf("text = %q, want %q", tr.Text, "第一段内容。")
		}
		if got := finalCalls.Load(); got != 1 {
			t.Fatalf("expected only 1 final HTTP call (early piece only, silent tail skipped), got %d", got)
		}
	})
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
