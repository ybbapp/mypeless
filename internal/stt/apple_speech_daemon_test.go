package stt

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

// TestSpeechHelperProcess acts as a deterministic stdio JSON-Lines daemon when
// invoked with GO_WANT_SPEECH_HELPER=1.
func TestSpeechHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_SPEECH_HELPER") != "1" {
		return
	}
	pid := os.Getpid()
	crashOnceFile := os.Getenv("SPEECH_HELPER_CRASH_ONCE_FILE")
	out := bufio.NewWriter(os.Stdout)
	var outMu sync.Mutex
	writeJSON := func(v any) {
		b, err := json.Marshal(v)
		if err != nil {
			return
		}
		outMu.Lock()
		_, _ = out.Write(b)
		_ = out.WriteByte('\n')
		_ = out.Flush()
		outMu.Unlock()
	}

	reader := bufio.NewReaderSize(os.Stdin, 64*1024)
	var activeSession string
	var chunkCount int
	var lastCancelFile = os.Getenv("SPEECH_HELPER_CANCEL_FILE")
	var eofExitFile = os.Getenv("SPEECH_HELPER_EOF_FILE")
	var pidFile = os.Getenv("SPEECH_HELPER_PID_FILE")
	if pidFile != "" {
		f, err := os.OpenFile(pidFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err == nil {
			_, _ = fmt.Fprintf(f, "%d\n", pid)
			_ = f.Close()
		}
	}

	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			if err == io.EOF && eofExitFile != "" {
				_ = os.WriteFile(eofExitFile, []byte("eof"), 0600)
			}
			os.Exit(0)
		}
		if len(line) == 0 {
			continue
		}
		var req speechDaemonRequest
		if err := json.Unmarshal(line, &req); err != nil {
			writeJSON(speechDaemonResponse{OK: false, Status: "invalidJSON", Error: err.Error()})
			continue
		}
		switch req.Cmd {
		case "ping":
			writeJSON(speechDaemonResponse{ID: req.ID, OK: true, Status: "ok"})
		case "shutdown":
			writeJSON(speechDaemonResponse{ID: req.ID, OK: true, Status: "ok"})
			os.Exit(0)
		case "warmup":
			lang := req.Language
			if lang == "" {
				lang = "en-US"
			}
			writeJSON(speechDaemonResponse{
				ID:          req.ID,
				OK:          true,
				Status:      "ok",
				Language:    lang,
				AssetStatus: "installed",
				SampleRate:  16000,
				Channels:    1,
				LatencyMS:   12,
			})
		case "transcribe_pcm":
			if crashOnceFile != "" {
				if _, statErr := os.Stat(crashOnceFile); statErr == nil {
					_ = os.Remove(crashOnceFile)
					os.Exit(2)
				}
			}
			pcm, err := base64.StdEncoding.DecodeString(req.PCM)
			if err != nil {
				writeJSON(speechDaemonResponse{ID: req.ID, OK: false, Status: "failed", Error: err.Error()})
				continue
			}
			if len(req.ContextualStrings) > 100 {
				writeJSON(speechDaemonResponse{ID: req.ID, OK: false, Status: "failed", Error: "too many contextual strings"})
				continue
			}
			text := fmt.Sprintf("pcm:%d:ctx:%d:pid:%d", len(pcm), len(req.ContextualStrings), pid)
			writeJSON(speechDaemonResponse{
				ID:        req.ID,
				OK:        true,
				Status:    "ok",
				Language:  "zh-CN",
				Text:      text,
				LatencyMS: 9,
			})
		case "transcribe_file":
			writeJSON(speechDaemonResponse{
				ID:        req.ID,
				OK:        true,
				Status:    "ok",
				Language:  "en-US",
				Text:      "file:" + filepath.Base(req.Path),
				LatencyMS: 11,
			})
		case "stream_start":
			activeSession = req.SessionID
			chunkCount = 0
			lang := req.Language
			if lang == "" {
				lang = "zh-CN"
			}
			writeJSON(speechDaemonResponse{
				ID:          req.ID,
				OK:          true,
				Status:      "ok",
				SessionID:   activeSession,
				Language:    lang,
				AssetStatus: "installed",
				SampleRate:  16000,
				Channels:    1,
				LatencyMS:   7,
			})
		case "stream_audio":
			if req.SessionID != activeSession {
				writeJSON(speechDaemonResponse{ID: req.ID, OK: false, Status: "noSession"})
				continue
			}
			chunkCount++
			writeJSON(speechDaemonResponse{ID: req.ID, OK: true, Status: "ok", SessionID: activeSession})
			if chunkCount == 1 {
				writeJSON(speechDaemonEvent{
					Event:        "partial",
					SessionID:    activeSession,
					Text:         "你好",
					Segment:      "你好",
					Language:     "zh-CN",
					Final:        false,
					RangeStartMS: 0,
					RangeEndMS:   400,
				})
			} else if chunkCount == 2 {
				writeJSON(speechDaemonEvent{
					Event:        "partial",
					SessionID:    activeSession,
					Text:         "你好世界",
					Segment:      "你好世界",
					Language:     "zh-CN",
					Final:        false,
					RangeStartMS: 0,
					RangeEndMS:   800,
				})
			}
		case "stream_finish":
			if req.SessionID != activeSession {
				writeJSON(speechDaemonResponse{ID: req.ID, OK: false, Status: "noSession"})
				continue
			}
			writeJSON(speechDaemonEvent{
				Event:        "final_segment",
				SessionID:    activeSession,
				Text:         "你好，世界！",
				Segment:      "你好，世界！",
				Language:     "zh-CN",
				Final:        true,
				RangeStartMS: 0,
				RangeEndMS:   1200,
			})
			writeJSON(speechDaemonResponse{
				ID:        req.ID,
				OK:        true,
				Status:    "ok",
				SessionID: activeSession,
				Language:  "zh-CN",
				Text:      "你好，世界！",
				LatencyMS: 18,
			})
			activeSession = ""
		case "stream_cancel":
			if lastCancelFile != "" {
				_ = os.WriteFile(lastCancelFile, []byte(req.SessionID), 0600)
			}
			activeSession = ""
			writeJSON(speechDaemonResponse{ID: req.ID, OK: true, Status: "ok", SessionID: req.SessionID})
		default:
			writeJSON(speechDaemonResponse{ID: req.ID, OK: false, Status: "unknownCommand"})
		}
	}
}

func newFakeSpeechDaemon(t *testing.T) *speechDaemonClient {
	t.Helper()
	t.Setenv("GO_WANT_SPEECH_HELPER", "1")
	c := newSpeechDaemonClient(func() string { return os.Args[0] })
	c.helperArgs = []string{"-test.run=TestSpeechHelperProcess"}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestSpeechDaemonWarmupAndTranscribe(t *testing.T) {
	c := newFakeSpeechDaemon(t)
	eofFile := filepath.Join(t.TempDir(), "eof")
	t.Setenv("SPEECH_HELPER_EOF_FILE", eofFile)

	resp, err := c.Warm(t.Context(), "zh-CN")
	if err != nil || !resp.OK || resp.Language != "zh-CN" || resp.AssetStatus != "installed" {
		t.Fatalf("Warm = %+v, %v", resp, err)
	}

	// Verify >100 contextual strings are clamped to 100.
	words := make([]string, 120)
	for i := range words {
		words[i] = fmt.Sprintf("w%d", i)
	}
	pcm := make([]byte, 3200)
	tResp, pid, err := c.TranscribePCM(t.Context(), pcm, 16000, 1, "zh-CN", words)
	if err != nil || !tResp.OK || pid <= 0 {
		t.Fatalf("TranscribePCM = %+v, pid=%d, err=%v", tResp, pid, err)
	}
	want := fmt.Sprintf("pcm:%d:ctx:100:pid:%d", len(pcm), pid)
	if tResp.Text != want {
		t.Fatalf("TranscribePCM text = %q, want %q", tResp.Text, want)
	}

	fResp, _, err := c.TranscribeFile(t.Context(), "/tmp/demo.wav", "en-US", nil)
	if err != nil || !fResp.OK || fResp.Text != "file:demo.wav" {
		t.Fatalf("TranscribeFile = %+v, %v", fResp, err)
	}

	// Close sends stdin EOF; helper must exit cleanly with EOF marker.
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	data, err := os.ReadFile(eofFile)
	if err != nil || string(data) != "eof" {
		t.Fatalf("expected helper to exit via stdin EOF, read=%q err=%v", string(data), err)
	}
}

func TestSpeechDaemonStreamingPartialsAndFinal(t *testing.T) {
	c := newFakeSpeechDaemon(t)
	var metricsMu sync.Mutex
	var metrics []domain.STTMetrics
	ctx := domain.WithSTTMetricsObserver(t.Context(), func(m domain.STTMetrics) {
		metricsMu.Lock()
		metrics = append(metrics, m)
		metricsMu.Unlock()
	})

	var partialsMu sync.Mutex
	var partials []domain.PartialTranscript
	session, err := c.StartStream(ctx, domain.TranscribeOptions{
		Config: domain.STTConfig{Language: "zh-CN"},
	}, func(p domain.PartialTranscript) {
		partialsMu.Lock()
		partials = append(partials, p)
		partialsMu.Unlock()
	})
	if err != nil {
		t.Fatalf("StartStream: %v", err)
	}

	chunk := domain.AudioChunk{
		Format:  domain.AudioFormat{SampleRate: 16000, Channels: 1},
		Samples: []float32{0.1, -0.1, 0.2, -0.2},
	}
	if err := session.PushAudio(chunk); err != nil {
		t.Fatalf("PushAudio #1: %v", err)
	}
	if err := session.PushAudio(chunk); err != nil {
		t.Fatalf("PushAudio #2: %v", err)
	}

	// Wait briefly for async partial events before Finish.
	deadline := time.Now().Add(2 * time.Second)
	for {
		partialsMu.Lock()
		n := len(partials)
		partialsMu.Unlock()
		if n >= 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	got, err := session.Finish(ctx)
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if got.Text != "你好，世界！" || got.Language != "zh-CN" {
		t.Fatalf("Finish = %+v, want text=你好，世界！ lang=zh-CN", got)
	}

	partialsMu.Lock()
	gotTexts := make([]string, 0, len(partials))
	for _, p := range partials {
		gotTexts = append(gotTexts, p.Text)
	}
	partialsMu.Unlock()
	if len(gotTexts) == 0 || !slices.Contains(gotTexts, "你好") {
		t.Fatalf("expected streaming partial '你好', got %v", gotTexts)
	}

	metricsMu.Lock()
	sawPartial, sawFinal := false, false
	for _, m := range metrics {
		if m.Engine != "Apple Speech" || m.Model != "SpeechAnalyzer" {
			t.Errorf("unexpected metrics engine/model: %+v", m)
		}
		if m.Partial {
			sawPartial = true
		} else {
			sawFinal = true
		}
	}
	metricsMu.Unlock()
	if !sawPartial || !sawFinal {
		t.Fatalf("expected both partial and final STTMetrics, sawPartial=%v sawFinal=%v", sawPartial, sawFinal)
	}
}

func TestSpeechDaemonStreamCancel(t *testing.T) {
	c := newFakeSpeechDaemon(t)
	cancelFile := filepath.Join(t.TempDir(), "cancelled")
	t.Setenv("SPEECH_HELPER_CANCEL_FILE", cancelFile)

	session, err := c.StartStream(t.Context(), domain.TranscribeOptions{
		Config: domain.STTConfig{Language: "zh-CN"},
	}, func(domain.PartialTranscript) {})
	if err != nil {
		t.Fatalf("StartStream: %v", err)
	}
	if err := session.Cancel(); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if err := session.Cancel(); err != nil {
		t.Fatalf("second Cancel: %v", err)
	}
	if err := session.PushAudio(domain.AudioChunk{
		Format:  domain.AudioFormat{SampleRate: 16000, Channels: 1},
		Samples: []float32{0.1},
	}); err == nil {
		t.Fatal("expected PushAudio after Cancel to fail")
	}
	data, err := os.ReadFile(cancelFile)
	if err != nil || len(data) == 0 {
		t.Fatalf("expected stream_cancel to reach helper, data=%q err=%v", string(data), err)
	}
}

func TestSpeechDaemonAutoReconnectAfterCrash(t *testing.T) {
	c := newFakeSpeechDaemon(t)
	crashFlag := filepath.Join(t.TempDir(), "crash-once")
	pidFile := filepath.Join(t.TempDir(), "pids")
	t.Setenv("SPEECH_HELPER_PID_FILE", pidFile)
	t.Setenv("SPEECH_HELPER_CRASH_ONCE_FILE", crashFlag)

	// Warm first instance.
	if _, err := c.Warm(t.Context(), "en-US"); err != nil {
		t.Fatalf("Warm: %v", err)
	}
	// Arm crash-once so the first transcribe_pcm exits mid-request; client must respawn and retry.
	if err := os.WriteFile(crashFlag, []byte("1"), 0600); err != nil {
		t.Fatal(err)
	}

	resp, newPID, err := c.TranscribePCM(t.Context(), []byte{0, 0, 1, 0}, 16000, 1, "en-US", nil)
	if err != nil || !resp.OK {
		t.Fatalf("expected transparent reconnect after crash, got resp=%+v err=%v", resp, err)
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	var pids []int
	for _, line := range splitNonEmptyLines(string(raw)) {
		if id, convErr := strconv.Atoi(line); convErr == nil {
			pids = append(pids, id)
		}
	}
	if len(pids) < 2 || pids[0] == pids[len(pids)-1] || newPID != pids[len(pids)-1] {
		t.Fatalf("expected new PID after crash reconnect, pids=%v newPID=%d", pids, newPID)
	}
}

func TestSpeechDaemonIdleTimeout(t *testing.T) {
	c := newFakeSpeechDaemon(t)
	c.idleTimeout = 80 * time.Millisecond
	eofFile := filepath.Join(t.TempDir(), "eof")
	t.Setenv("SPEECH_HELPER_EOF_FILE", eofFile)

	// While a stream is open, idle timeout must NOT stop the helper.
	session, err := c.StartStream(t.Context(), domain.TranscribeOptions{
		Config: domain.STTConfig{Language: "zh-CN"},
	}, nil)
	if err != nil {
		t.Fatalf("StartStream: %v", err)
	}
	time.Sleep(150 * time.Millisecond)
	if _, err := os.Stat(eofFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("helper exited while stream was still active")
	}
	_ = session.Cancel()

	// Once idle, helper should exit automatically.
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(eofFile); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("expected idle daemon to exit cleanly after idleTimeout")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAppleSpeechWarmAndCloseSafe(t *testing.T) {
	e := NewAppleSpeech()
	// Override helper lookup with a nonexistent path to guarantee no spawn.
	e.daemon = newSpeechDaemonClient(func() string { return "" })
	e.Warm(t.Context())
	if err := e.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	var nilEngine *AppleSpeech
	nilEngine.Warm(t.Context())
	if err := nilEngine.Close(); err != nil {
		t.Fatalf("nil Close: %v", err)
	}
}

func splitNonEmptyLines(s string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == '\n' {
			if i > start {
				out = append(out, s[start:i])
			}
			start = i + 1
		}
	}
	return out
}
