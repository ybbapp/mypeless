package pipeline

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/canvas"
	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/llm"
	"github.com/ybbapp/mypeless/internal/storage"
	"github.com/ybbapp/mypeless/internal/stt"
)

type fakeCanvasDriverSession struct {
	name        string
	runTurn     func(ctx context.Context, turn canvas.DeltaTurn, onTool canvas.ToolCallHandler) (canvas.TurnMeta, error)
	interrupted atomic.Int32
	closed      atomic.Int32
}

func (s *fakeCanvasDriverSession) RunTurn(ctx context.Context, turn canvas.DeltaTurn, onTool canvas.ToolCallHandler) (canvas.TurnMeta, error) {
	if s.runTurn != nil {
		return s.runTurn(ctx, turn, onTool)
	}
	return canvas.TurnMeta{Driver: s.name}, nil
}

func (s *fakeCanvasDriverSession) Interrupt() error {
	s.interrupted.Add(1)
	return nil
}

func (s *fakeCanvasDriverSession) Close() error {
	s.closed.Add(1)
	return nil
}

func (s *fakeCanvasDriverSession) DriverName() string {
	if s.name != "" {
		return s.name
	}
	return "fake"
}

type recordingVocab struct {
	*stt.Vocabulary
	mu          sync.Mutex
	terms       []string
	corrections map[string]string
	learnedCh   chan struct{}
}

func newRecordingVocab(t *testing.T) *recordingVocab {
	t.Helper()
	v, err := stt.OpenVocabulary(filepath.Join(t.TempDir(), "vocab.json"))
	if err != nil {
		t.Fatal(err)
	}
	return &recordingVocab{
		Vocabulary:  v,
		corrections: make(map[string]string),
		learnedCh:   make(chan struct{}, 4),
	}
}

func (v *recordingVocab) LearnExtracted(terms []string, corrections map[string]string) error {
	v.mu.Lock()
	v.terms = append(v.terms, terms...)
	for k, val := range corrections {
		v.corrections[k] = val
	}
	v.mu.Unlock()
	err := v.Vocabulary.LearnExtracted(terms, corrections)
	select {
	case v.learnedCh <- struct{}{}:
	default:
	}
	return err
}

func canvasTestFixture(
	t *testing.T,
	factory canvas.DriverFactory,
	vocab domain.Vocabulary,
	native *fakeNative,
	llmClient domain.LLMClient,
	configure func(*domain.Settings),
) (*Controller, <-chan domain.AppSnapshot, func(string)) {
	t.Helper()
	var mu sync.Mutex
	var latest string
	var currentPartial func(domain.PartialTranscript)
	ready := make(chan struct{}, 4)
	engine := &fakeStreamEngine{
		fakeSTTEngine: &fakeSTTEngine{
			id: domain.STTAppleSpeech,
			fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				mu.Lock()
				text := latest
				mu.Unlock()
				return domain.Transcription{Text: text, Language: "zh-CN"}, nil
			},
		},
		start: func(_ context.Context, _ domain.TranscribeOptions, partial func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
			mu.Lock()
			currentPartial = partial
			mu.Unlock()
			select {
			case ready <- struct{}{}:
			default:
			}
			return &fakeStreamSession{
				push:   func(domain.AudioChunk) error { return nil },
				cancel: func() {},
				finish: func(context.Context) (domain.Transcription, error) {
					mu.Lock()
					text := latest
					mu.Unlock()
					return domain.Transcription{Text: text, Language: "zh-CN"}, nil
				},
			}, nil
		},
	}
	ctrl, sub := dictationFixture(t, Deps{
		Audio:                   &fakeAudio{stopBuf: domain.AudioBuffer{Duration: time.Second}},
		Native:                  native,
		LLM:                     llmClient,
		Vocabulary:              vocab,
		CanvasDriverFactory:     factory,
		CanvasFinalFlushTimeout: 120 * time.Millisecond,
		CanvasTickInterval:      15 * time.Millisecond,
		CanvasFeedConfig: canvas.FeedConfig{
			PauseTimeout:    40 * time.Millisecond,
			PunctTimeout:    25 * time.Millisecond,
			MaxSegmentRunes: 45,
		},
	}, engine, func(s *domain.Settings) {
		s.AutoPolish = true
		s.LiveStreaming = true
		s.LLM = domain.LLMConfig{Provider: "omlx", Model: "test"}
		if configure != nil {
			configure(s)
		}
	})
	return ctrl, sub, func(text string) {
		mu.Lock()
		latest = text
		p := currentPartial
		mu.Unlock()
		if p == nil {
			select {
			case <-ready:
			case <-time.After(2 * time.Second):
				t.Fatalf("stream never started")
			}
			mu.Lock()
			p = currentPartial
			mu.Unlock()
		}
		p(domain.PartialTranscript{Text: text, Language: "zh-CN"})
	}
}

func TestLiveCanvasDisabledUsesLegacyPath(t *testing.T) {
	var factoryCalled, streamStarted atomic.Int32
	factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
		factoryCalled.Add(1)
		return &fakeCanvasDriverSession{name: "fake"}, nil
	}
	client := &liveTestClient{
		fakePolishClient: &fakePolishClient{polish: func(_ context.Context, req domain.PolishRequest) (string, error) {
			return "LEGACY:" + req.Text, nil
		}},
		requests:  make(chan domain.LivePolishRequest, 4),
		replies:   make(chan string, 1),
		cancelled: make(chan struct{}),
	}
	engine := &fakeStreamEngine{
		fakeSTTEngine: &fakeSTTEngine{
			id: domain.STTAppleSpeech,
			fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: "你好世界，今天天气真不错", Language: "zh-CN"}, nil
			},
		},
		start: func(context.Context, domain.TranscribeOptions, func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
			streamStarted.Add(1)
			return nil, errors.New("unexpected streaming start when LiveStreaming is false")
		},
	}
	native := &fakeNative{activeApp: domain.ActiveAppContext{BundleID: "com.example.editor"}}
	ctrl, sub := dictationFixture(t, Deps{
		Audio:               &fakeAudio{stopBuf: domain.AudioBuffer{Duration: time.Second}},
		Native:              native,
		LLM:                 client,
		CanvasDriverFactory: factory,
	}, engine, func(s *domain.Settings) {
		s.AutoPolish = true
		s.LiveStreaming = false
		s.DisablePolishFastPath = true
		s.LLM = domain.LLMConfig{Provider: "omlx", Model: "test"}
	})
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.StopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleSuccess)
	if factoryCalled.Load() != 0 {
		t.Fatalf("canvas driver must not be called when LiveStreaming is false")
	}
	if streamStarted.Load() != 0 {
		t.Fatalf("native stream must not start when LiveStreaming is false")
	}
	if len(native.injections) != 1 || native.injections[0].Text != "LEGACY:你好世界，今天天气真不错" {
		t.Fatalf("unexpected injection: %+v", native.injections)
	}
}

func TestLiveCanvasMutuallyExclusiveWithLivePolishAndLearnsVocab(t *testing.T) {
	var mu sync.Mutex
	var batchSizes []int
	var livePolishCalls atomic.Int32

	vocab := newRecordingVocab(t)
	factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
		return &fakeCanvasDriverSession{
			name: "codex",
			runTurn: func(ctx context.Context, turn canvas.DeltaTurn, onTool canvas.ToolCallHandler) (canvas.TurnMeta, error) {
				mu.Lock()
				batchSizes = append(batchSizes, len(turn.Segments))
				mu.Unlock()
				ops := make([]map[string]any, 0, len(turn.Segments))
				for _, seg := range turn.Segments {
					edited := strings.ReplaceAll(seg.RawText, "绘画", "会话")
					ops = append(ops, map[string]any{
						"seg_id":       seg.ID,
						"op":           "replace",
						"display_text": edited,
						"kind":         "correction",
						"reason":       "谐音校准",
						"terms": []map[string]any{
							{"text": "Mypeless", "kind": "term", "source": "inferred"},
							{"text": "会话", "kind": "correction", "original": "绘画", "source": "inferred"},
						},
					})
				}
				args, _ := json.Marshal(map[string]any{"ops": ops})
				onTool(ctx, "subtitle_patch", args)
				return canvas.TurnMeta{Driver: "codex"}, nil
			},
		}, nil
	}
	client := &liveTestClient{
		fakePolishClient: &fakePolishClient{polish: func(_ context.Context, req domain.PolishRequest) (string, error) {
			livePolishCalls.Add(1)
			return req.Text, nil
		}},
		requests:  make(chan domain.LivePolishRequest, 4),
		replies:   make(chan string, 1),
		cancelled: make(chan struct{}),
	}
	native := &fakeNative{activeApp: domain.ActiveAppContext{BundleID: "com.example.editor"}}
	ctrl, sub, emit := canvasTestFixture(t, factory, vocab, native, client, nil)
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	emit("请帮我优化 Mypeless 的绘画。")
	time.Sleep(80 * time.Millisecond)
	if err := ctrl.StopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleSuccess)

	if len(client.requests) != 0 || livePolishCalls.Load() != 0 {
		t.Fatalf("legacy live_polish / Polish must be skipped when LiveCanvas is enabled")
	}
	if len(native.injections) != 1 || native.injections[0].Text != "请帮我优化 Mypeless 的会话。" {
		t.Fatalf("unexpected injected text: %+v", native.injections)
	}

	select {
	case <-vocab.learnedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async LearnExtracted")
	}
	vocab.mu.Lock()
	defer vocab.mu.Unlock()
	if len(vocab.terms) != 1 || vocab.terms[0] != "Mypeless" {
		t.Fatalf("expected Mypeless learned, got %v", vocab.terms)
	}
	if vocab.corrections["绘画"] != "会话" {
		t.Fatalf("expected correction 绘画->会话, got %v", vocab.corrections)
	}
}

func TestLiveCanvasTimeoutFallsBackWithoutDroppingText(t *testing.T) {
	factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
		return &fakeCanvasDriverSession{
			name: "api",
			runTurn: func(ctx context.Context, turn canvas.DeltaTurn, _ canvas.ToolCallHandler) (canvas.TurnMeta, error) {
				<-ctx.Done()
				return canvas.TurnMeta{Driver: "api"}, errors.New("timed out")
			},
		}, nil
	}
	native := &fakeNative{activeApp: domain.ActiveAppContext{BundleID: "com.example.notes"}}
	ctrl, sub, emit := canvasTestFixture(t, factory, nil, native, nil, nil)
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	raw := "这段语音即使超时也必须完整上屏不能丢字"
	emit(raw)
	if err := ctrl.StopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleSuccess)
	if len(native.injections) != 1 || native.injections[0].Text != raw {
		t.Fatalf("expected fallback raw text %q, got %+v", raw, native.injections)
	}
}

func TestLiveCanvasSpaceSkipAndAppSwitchResetsEpoch(t *testing.T) {
	var seenEpochs []uint64
	var mu sync.Mutex
	turnStarted := make(chan struct{}, 2)

	factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
		return &fakeCanvasDriverSession{
			name: "codex",
			runTurn: func(ctx context.Context, turn canvas.DeltaTurn, onTool canvas.ToolCallHandler) (canvas.TurnMeta, error) {
				mu.Lock()
				seenEpochs = append(seenEpochs, turn.Epoch)
				mu.Unlock()
				select {
				case turnStarted <- struct{}{}:
				default:
				}
				<-ctx.Done()
				return canvas.TurnMeta{Driver: "codex"}, ctx.Err()
			},
		}, nil
	}
	native := &fakeNative{activeApp: domain.ActiveAppContext{BundleID: "com.example.appA"}}
	ctrl, sub, emit := canvasTestFixture(t, factory, nil, native, nil, func(s *domain.Settings) {
		// Longer flush budget so Space skip clearly triggers before timeout.
	})
	ctrl.deps.CanvasFinalFlushTimeout = 2 * time.Second

	// Session 1 in appA with Space skip
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	emit("第一段正在校准的文本")
	if err := ctrl.StopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-turnStarted:
	case <-time.After(time.Second):
		t.Fatal("turn did not start")
	}
	if err := ctrl.SkipPolish(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleSuccess)
	if len(native.injections) != 1 || native.injections[0].Text != "第一段正在校准的文本" {
		t.Fatalf("unexpected skipped injection: %+v", native.injections)
	}

	// Session 2 in appB -> epoch must advance!
	native.activeApp = domain.ActiveAppContext{BundleID: "com.example.appB"}
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	emit("第二段切换应用后的文本")
	if err := ctrl.CancelRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleCancelled)

	// Start Session 3 so we verify epoch incremented past session 1.
	ctrl.deps.CanvasFinalFlushTimeout = 120 * time.Millisecond
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	emit("第三段文本")
	if err := ctrl.StopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleSuccess)

	mu.Lock()
	defer mu.Unlock()
	if len(seenEpochs) < 2 {
		t.Fatalf("expected at least 2 turns, got %v", seenEpochs)
	}
	if seenEpochs[len(seenEpochs)-1] <= seenEpochs[0] {
		t.Fatalf("expected epoch to increase across app switch & cancel, got %v", seenEpochs)
	}
}

func TestLiveCanvasCancelSkipsVocabLearning(t *testing.T) {
	vocab := newRecordingVocab(t)
	factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
		return &fakeCanvasDriverSession{
			name: "codex",
			runTurn: func(ctx context.Context, turn canvas.DeltaTurn, onTool canvas.ToolCallHandler) (canvas.TurnMeta, error) {
				args, _ := json.Marshal(map[string]any{
					"ops": []map[string]any{{
						"seg_id":       turn.Segments[0].ID,
						"op":           "replace",
						"display_text": "不要学这个词",
						"kind":         "correction",
						"terms":        []map[string]any{{"text": "不要学", "kind": "term", "source": "inferred"}},
					}},
				})
				onTool(ctx, "subtitle_patch", args)
				return canvas.TurnMeta{Driver: "codex"}, nil
			},
		}, nil
	}
	native := &fakeNative{activeApp: domain.ActiveAppContext{BundleID: "com.example.editor"}}
	ctrl, sub, emit := canvasTestFixture(t, factory, vocab, native, nil, nil)
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	emit("取消前的测试句子。")
	time.Sleep(80 * time.Millisecond)
	if err := ctrl.CancelRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleCancelled)

	select {
	case <-vocab.learnedCh:
		t.Fatal("cancelled session must not learn vocabulary")
	case <-time.After(80 * time.Millisecond):
	}
}

func TestCanvasFinalBudget(t *testing.T) {
	ctrl := &Controller{}
	snap := domain.SubtitleCanvas{Segments: []domain.SubtitleSegment{{State: domain.SegmentDraft}}}
	if got := ctrl.canvasFlushBudget(snap); got != 4500*time.Millisecond {
		t.Fatalf("short budget = %v, want 4.5s", got)
	}
	snap.Segments[0].RawText = strings.Repeat("字", 45)
	if got := ctrl.canvasFlushBudget(snap); got != 10*time.Second {
		t.Fatalf("long single segment budget = %v, want 10s", got)
	}
	// Two segments totaling >= 45 runes also get full 10s budget.
	snap.Segments = []domain.SubtitleSegment{
		{State: domain.SegmentDraft, RawText: strings.Repeat("字", 23)},
		{State: domain.SegmentDraft, RawText: strings.Repeat("字", 22)},
	}
	if got := ctrl.canvasFlushBudget(snap); got != 10*time.Second {
		t.Fatalf("long two-segment budget = %v, want 10s", got)
	}
	// Three short segments also get 10s budget.
	snap.Segments = []domain.SubtitleSegment{
		{State: domain.SegmentDraft, RawText: "短句一"},
		{State: domain.SegmentEdited, RawText: "短句二"},
		{State: domain.SegmentDraft, RawText: "短句三"},
	}
	if got := ctrl.canvasFlushBudget(snap); got != 10*time.Second {
		t.Fatalf("three-segment budget = %v, want 10s", got)
	}
}

func TestCanvasDeleteOnlyIsEdited(t *testing.T) {
	doc := canvas.NewSubtitleDocument("delete", nil)
	orch := canvas.NewOrchestrator(doc, func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
		return &fakeCanvasDriverSession{runTurn: func(ctx context.Context, turn canvas.DeltaTurn, tool canvas.ToolCallHandler) (canvas.TurnMeta, error) {
			id := turn.Segments[0].ID
			args, _ := json.Marshal(map[string]any{"ops": []canvas.PatchOp{{Op: "delete", SegID: id}}})
			if _, ok := tool(ctx, "subtitle_patch", args); !ok {
				return canvas.TurnMeta{}, errors.New("delete failed")
			}
			return canvas.TurnMeta{PatchedSegIDs: []string{id}}, nil
		}}, nil
	})
	defer orch.Close()
	cs := canvasSession{ctrl: &Controller{now: time.Now}, doc: doc, orch: orch, feed: canvas.NewFeedPolicy(doc, canvas.FeedConfig{}, nil)}
	res := cs.flushAndCommit(t.Context(), "刚刚识别成功率很低。撤销上一句")
	if res.flushErr != nil || !res.edited || !res.finalApplied || !res.hasSelfEdit || res.text != "" {
		t.Fatalf("unexpected commit result: %+v", res)
	}
}

func TestCanvasFinalTimeoutAfterLiveEdit(t *testing.T) {
	edited := make(chan struct{}, 1)
	factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
		return &fakeCanvasDriverSession{runTurn: func(ctx context.Context, turn canvas.DeltaTurn, tool canvas.ToolCallHandler) (canvas.TurnMeta, error) {
			if turn.Final {
				<-ctx.Done()
				return canvas.TurnMeta{}, ctx.Err()
			}
			revised := "已经改过的句子。"
			args, _ := json.Marshal(map[string]any{"ops": []canvas.PatchOp{{Op: "replace", SegID: turn.Segments[0].ID, DisplayText: &revised}}})
			if _, ok := tool(ctx, "subtitle_patch", args); ok {
				edited <- struct{}{}
			}
			return canvas.TurnMeta{}, nil
		}}, nil
	}
	ctrl, sub, emit := canvasTestFixture(t, factory, nil, &fakeNative{}, nil, func(s *domain.Settings) {
		s.DisablePolishFastPath = true
	})
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	emit("现在要修改的第一个句子。")
	awaitValue(t, edited)
	if err := ctrl.StopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleSuccess)
	page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{})
	if err != nil || len(page.Entries) != 1 {
		t.Fatalf("history=%v err=%v", page, err)
	}
	entry := page.Entries[0]
	if entry.PolishStatus != domain.PolishFailed || entry.PolishMessage.Key != "history.polishReason.timeout" || entry.ProcessedText != "已经改过的句子。" {
		t.Fatal(entry)
	}
}

func TestLiveCanvasTimeoutFallsBackToStandardPolish(t *testing.T) {
	var seenReq domain.PolishRequest
	var polishCalls atomic.Int32
	formatted := "请帮我完成以下两件事：\n\n1. 修复超时兜底。\n2. 保持多要点分段输出。"

	factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
		return &fakeCanvasDriverSession{
			name: "codex",
			runTurn: func(ctx context.Context, turn canvas.DeltaTurn, tool canvas.ToolCallHandler) (canvas.TurnMeta, error) {
				if turn.Final {
					<-ctx.Done()
					return canvas.TurnMeta{Driver: "codex"}, ctx.Err()
				}
				// Simulate a partial live edit that is NOT a self_edit; fallback must use clean rawText.
				partial := "半成品中间稿"
				args, _ := json.Marshal(map[string]any{"ops": []canvas.PatchOp{{Op: "replace", SegID: turn.Segments[0].ID, DisplayText: &partial, Kind: "polish"}}})
				tool(ctx, "subtitle_patch", args)
				return canvas.TurnMeta{Driver: "codex"}, nil
			},
		}, nil
	}
	client := &fakePolishClient{
		polish: func(_ context.Context, req domain.PolishRequest) (string, error) {
			polishCalls.Add(1)
			seenReq = req
			return formatted, nil
		},
	}
	native := &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Herdr", BundleID: "dev.herdr.app"}}
	ctrl, sub, emit := canvasTestFixture(t, factory, nil, native, client, func(s *domain.Settings) {
		s.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost:1234/v1", Model: "gpt-fallback"}
	})

	raw := "帮我完成两件事，第一修复超时兜底，第二保持多要点分段输出。"
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	emit(raw)
	time.Sleep(80 * time.Millisecond)
	if err := ctrl.StopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleSuccess)

	if polishCalls.Load() != 1 {
		t.Fatalf("expected 1 fallback polishDictation call, got %d", polishCalls.Load())
	}
	if seenReq.Text != raw {
		t.Fatalf("expected fallback input to use clean rawText %q, got %q", raw, seenReq.Text)
	}
	if seenReq.Scene.Kind != domain.SceneCodeComment {
		t.Fatalf("expected SceneCodeComment on Herdr, got %+v", seenReq.Scene)
	}
	if len(native.injections) != 1 || native.injections[0].Text != formatted {
		t.Fatalf("expected formatted multi-paragraph injection %q, got %+v", formatted, native.injections)
	}
	page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{})
	if err != nil || len(page.Entries) != 1 {
		t.Fatalf("history=%v err=%v", page, err)
	}
	entry := page.Entries[0]
	if entry.PolishStatus != domain.PolishDone || entry.SceneID != string(domain.SceneCodeComment) || entry.LLMProvider != "openai" || entry.ProcessedText != formatted {
		t.Fatalf("unexpected history entry after fallback: %+v", entry)
	}
}

func TestLiveCanvasUnappliedFinalFallsBackToStandardPolish(t *testing.T) {
	var polishCalls atomic.Int32
	formatted := "- 第一点\n- 第二点"

	// Final turn succeeds with nil error but applies zero subtitle_patch ops -> finalApplied == false!
	factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
		return &fakeCanvasDriverSession{
			name: "codex",
			runTurn: func(_ context.Context, _ canvas.DeltaTurn, _ canvas.ToolCallHandler) (canvas.TurnMeta, error) {
				return canvas.TurnMeta{Driver: "codex"}, nil
			},
		}, nil
	}
	client := &fakePolishClient{
		polish: func(_ context.Context, req domain.PolishRequest) (string, error) {
			polishCalls.Add(1)
			return formatted, nil
		},
	}
	native := &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Herdr"}}
	ctrl, sub, emit := canvasTestFixture(t, factory, nil, native, client, func(s *domain.Settings) {
		s.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost:1234/v1", Model: "gpt-fallback"}
	})

	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	emit("第一点排查缓存第二点排查超时")
	if err := ctrl.StopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleSuccess)

	if polishCalls.Load() != 1 {
		t.Fatalf("expected fallback polish when finalApplied=false, got %d calls", polishCalls.Load())
	}
	if len(native.injections) != 1 || native.injections[0].Text != formatted {
		t.Fatalf("expected fallback formatted text %q, got %+v", formatted, native.injections)
	}
}

func TestLiveCanvasSkipNeverTriggersFallbackPolish(t *testing.T) {
	var polishCalls atomic.Int32
	turnStarted := make(chan struct{}, 2)

	factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
		return &fakeCanvasDriverSession{
			name: "codex",
			runTurn: func(ctx context.Context, _ canvas.DeltaTurn, _ canvas.ToolCallHandler) (canvas.TurnMeta, error) {
				select {
				case turnStarted <- struct{}{}:
				default:
				}
				<-ctx.Done()
				return canvas.TurnMeta{Driver: "codex"}, ctx.Err()
			},
		}, nil
	}
	client := &fakePolishClient{
		polish: func(_ context.Context, req domain.PolishRequest) (string, error) {
			polishCalls.Add(1)
			return "SHOULD_NOT_RUN", nil
		},
	}
	native := &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Herdr"}}
	ctrl, sub, emit := canvasTestFixture(t, factory, nil, native, client, func(s *domain.Settings) {
		s.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost:1234/v1", Model: "gpt-fallback"}
	})
	ctrl.deps.CanvasFinalFlushTimeout = 2 * time.Second

	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	emit("把前面删掉，用户主动按空格跳过不能触发兜底")
	if err := ctrl.StopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitValue(t, turnStarted)
	if err := ctrl.SkipPolish(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleSuccess)

	if polishCalls.Load() != 0 {
		t.Fatalf("expected zero fallback polish calls when skipped, got %d", polishCalls.Load())
	}
	if len(native.injections) != 1 || native.injections[0].Text != "把前面删掉，用户主动按空格跳过不能触发兜底" {
		t.Fatalf("unexpected skipped text: %+v", native.injections)
	}
	page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{})
	if err != nil || len(page.Entries) != 1 || page.Entries[0].PolishStatus != domain.PolishSkipped {
		t.Fatalf("expected PolishSkipped in history, got %+v err=%v", page, err)
	}
}

func TestLiveCanvasTimeoutAfterSelfEditPreservesSelfEditInFallback(t *testing.T) {
	selfEdited := make(chan struct{}, 1)
	var seenFallbackInput string

	factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
		return &fakeCanvasDriverSession{
			name: "codex",
			runTurn: func(ctx context.Context, turn canvas.DeltaTurn, tool canvas.ToolCallHandler) (canvas.TurnMeta, error) {
				if turn.Final {
					<-ctx.Done()
					return canvas.TurnMeta{Driver: "codex"}, ctx.Err()
				}
				revised := "保留最终意图的内容。"
				args, _ := json.Marshal(map[string]any{"ops": []canvas.PatchOp{{
					Op:          "replace",
					SegID:       turn.Segments[0].ID,
					DisplayText: &revised,
					Kind:        "self_edit",
					Reason:      "口头自纠",
				}}})
				if _, ok := tool(ctx, "subtitle_patch", args); ok {
					select {
					case selfEdited <- struct{}{}:
					default:
					}
				}
				return canvas.TurnMeta{Driver: "codex"}, nil
			},
		}, nil
	}
	client := &fakePolishClient{
		polish: func(_ context.Context, req domain.PolishRequest) (string, error) {
			seenFallbackInput = req.Text
			return "精排：" + req.Text, nil
		},
	}
	native := &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Herdr"}}
	ctrl, sub, emit := canvasTestFixture(t, factory, nil, native, client, func(s *domain.Settings) {
		s.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost:1234/v1", Model: "gpt-fallback"}
	})

	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	emit("前面这段不要了，删掉，保留最终意图的内容。")
	awaitValue(t, selfEdited)
	if err := ctrl.StopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleSuccess)

	if seenFallbackInput != "保留最终意图的内容。" {
		t.Fatalf("expected fallback input to preserve self_edit committedText, got %q", seenFallbackInput)
	}
	if len(native.injections) != 1 || native.injections[0].Text != "精排：保留最终意图的内容。" {
		t.Fatalf("unexpected injected text: %+v", native.injections)
	}
}

func TestLiveCanvasFallbackPolishFailureMarksFailedAndDeliversText(t *testing.T) {
	factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
		return &fakeCanvasDriverSession{
			name: "codex",
			runTurn: func(ctx context.Context, _ canvas.DeltaTurn, _ canvas.ToolCallHandler) (canvas.TurnMeta, error) {
				<-ctx.Done()
				return canvas.TurnMeta{Driver: "codex"}, ctx.Err()
			},
		}, nil
	}
	client := &fakePolishClient{
		polish: func(_ context.Context, _ domain.PolishRequest) (string, error) {
			return "", context.DeadlineExceeded
		},
	}
	native := &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Herdr"}}
	ctrl, sub, emit := canvasTestFixture(t, factory, nil, native, client, func(s *domain.Settings) {
		s.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost:1234/v1", Model: "gpt-fallback"}
	})

	raw := "超时后兜底模型也失败时仍然交付原文"
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	emit(raw)
	if err := ctrl.StopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleSuccess)

	if len(native.injections) != 1 || native.injections[0].Text != raw {
		t.Fatalf("expected raw fallback text %q, got %+v", raw, native.injections)
	}
	page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{})
	if err != nil || len(page.Entries) != 1 {
		t.Fatalf("history=%v err=%v", page, err)
	}
	entry := page.Entries[0]
	if entry.PolishStatus != domain.PolishFailed || entry.PolishMessage.Key != "history.polishReason.timeout" {
		t.Fatalf("expected PolishFailed timeout, got %+v", entry)
	}
}

func TestLiveCanvasReleaseRouting_NonSelfEditDirectPolishVsSelfEditCanvas(t *testing.T) {
	t.Run("non-self-edit long utterance stays on same active Live Canvas session instead of aborting to direct polish", func(t *testing.T) {
		var factoryCalls atomic.Int32
		var finalCanvasTurns atomic.Int32
		var polishCalls atomic.Int32

		formatted := "把现在这个自建逻辑改成备选方案。\n\n恢复之前直接使用官方 SDK 的版本。"
		factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
			factoryCalls.Add(1)
			return &fakeCanvasDriverSession{
				name: "codex",
				runTurn: func(ctx context.Context, turn canvas.DeltaTurn, tool canvas.ToolCallHandler) (canvas.TurnMeta, error) {
					if turn.Final {
						finalCanvasTurns.Add(1)
						ops := []canvas.PatchOp{{
							Op:          "replace",
							SegID:       turn.Segments[0].ID,
							DisplayText: &formatted,
							Kind:        "polish",
						}}
						for _, seg := range turn.Segments[1:] {
							ops = append(ops, canvas.PatchOp{Op: "delete", SegID: seg.ID})
						}
						args, _ := json.Marshal(map[string]any{"ops": ops})
						tool(ctx, "subtitle_patch", args)
						return canvas.TurnMeta{Driver: "codex"}, nil
					}
					revised := "实时字幕：" + turn.Segments[0].RawText
					args, _ := json.Marshal(map[string]any{"ops": []canvas.PatchOp{{
						Op:          "replace",
						SegID:       turn.Segments[0].ID,
						DisplayText: &revised,
						Kind:        "polish",
					}}})
					tool(ctx, "subtitle_patch", args)
					return canvas.TurnMeta{Driver: "codex"}, nil
				},
			}, nil
		}
		client := &fakePolishClient{
			polish: func(_ context.Context, req domain.PolishRequest) (string, error) {
				polishCalls.Add(1)
				return "SHOULD_NOT_BYPASS_ACTIVE_CANVAS:" + req.Text, nil
			},
		}
		native := &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Herdr", BundleID: "dev.herdr.app"}}
		ctrl, sub, emit := canvasTestFixture(t, factory, nil, native, client, func(s *domain.Settings) {
			s.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost:1234/v1", Model: "gpt-fast"}
		})

		// Real-world engineering dictation (>65 runes) must finalize inside the SAME active Live Canvas agent.
		raw := "把现在这个自建逻辑改成备选方案，可能不会上线，但可以保留用于简单对比。现在需要找回之前那一版，直接使用官方 SDK。"
		if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		emit(raw)
		time.Sleep(70 * time.Millisecond)
		if err := ctrl.StopRecording(t.Context()); err != nil {
			t.Fatal(err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)

		if factoryCalls.Load() != 1 {
			t.Fatalf("expected 1 active Canvas session reused across live and final turns, got %d", factoryCalls.Load())
		}
		if finalCanvasTurns.Load() != 1 {
			t.Fatalf("expected Canvas final turn to run on active session, got %d", finalCanvasTurns.Load())
		}
		if polishCalls.Load() != 0 {
			t.Fatalf("expected 0 standalone direct polish calls when active Canvas succeeds, got %d", polishCalls.Load())
		}
		if len(native.injections) != 1 || native.injections[0].Text != formatted {
			t.Fatalf("unexpected injected text: %+v", native.injections)
		}
	})

	t.Run("tail self-edit command routes to Canvas final instead of skipping", func(t *testing.T) {
		var finalCanvasTurns atomic.Int32
		var polishCalls atomic.Int32

		factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
			return &fakeCanvasDriverSession{
				name: "codex",
				runTurn: func(ctx context.Context, turn canvas.DeltaTurn, tool canvas.ToolCallHandler) (canvas.TurnMeta, error) {
					if turn.Final {
						finalCanvasTurns.Add(1)
					}
					revised := "只保留最终内容。"
					ops := []canvas.PatchOp{{
						Op:          "replace",
						SegID:       turn.Segments[0].ID,
						DisplayText: &revised,
						Kind:        "self_edit",
					}}
					for _, seg := range turn.Segments[1:] {
						ops = append(ops, canvas.PatchOp{Op: "delete", SegID: seg.ID})
					}
					args, _ := json.Marshal(map[string]any{"ops": ops})
					tool(ctx, "subtitle_patch", args)
					return canvas.TurnMeta{Driver: "codex"}, nil
				},
			}, nil
		}
		client := &fakePolishClient{
			polish: func(_ context.Context, req domain.PolishRequest) (string, error) {
				polishCalls.Add(1)
				return "SHOULD_NOT_BYPASS_CANVAS", nil
			},
		}
		native := &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Herdr"}}
		ctrl, sub, emit := canvasTestFixture(t, factory, nil, native, client, func(s *domain.Settings) {
			s.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost:1234/v1", Model: "gpt-fast"}
		})

		if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		emit("先测试一段废话，把前面那句删掉，只保留最终内容。")
		if err := ctrl.StopRecording(t.Context()); err != nil {
			t.Fatal(err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)

		if finalCanvasTurns.Load() != 1 {
			t.Fatalf("expected Canvas final turn to run for tail self-edit, got %d", finalCanvasTurns.Load())
		}
		if polishCalls.Load() != 0 {
			t.Fatalf("expected 0 direct polish calls when Canvas final succeeded, got %d", polishCalls.Load())
		}
		if len(native.injections) != 1 || native.injections[0].Text != "只保留最终内容。" {
			t.Fatalf("unexpected injected text: %+v", native.injections)
		}
	})
}

func TestLiveCanvasZeroLatencyShortCommit(t *testing.T) {
	liveDone := make(chan struct{}, 2)
	var finalCanvasTurns atomic.Int32
	var polishCalls atomic.Int32

	factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
		return &fakeCanvasDriverSession{
			name: "codex",
			runTurn: func(ctx context.Context, turn canvas.DeltaTurn, tool canvas.ToolCallHandler) (canvas.TurnMeta, error) {
				if turn.Final {
					finalCanvasTurns.Add(1)
				}
				revised := "检查一下 SDK 状态。"
				args, _ := json.Marshal(map[string]any{"ops": []canvas.PatchOp{{
					Op:          "replace",
					SegID:       turn.Segments[0].ID,
					DisplayText: &revised,
					Kind:        "term_fix",
				}}})
				if _, ok := tool(ctx, "subtitle_patch", args); ok && !turn.Final {
					select {
					case liveDone <- struct{}{}:
					default:
					}
				}
				return canvas.TurnMeta{Driver: "codex"}, nil
			},
		}, nil
	}
	client := &fakePolishClient{
		polish: func(_ context.Context, req domain.PolishRequest) (string, error) {
			polishCalls.Add(1)
			return "POLISHED:" + req.Text, nil
		},
	}
	native := &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Herdr"}}
	ctrl, sub, emit := canvasTestFixture(t, factory, nil, native, client, func(s *domain.Settings) {
		s.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost:1234/v1", Model: "gpt-fast"}
	})

	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	emit("检查一下 s d k 状态。")
	awaitValue(t, liveDone)
	if err := ctrl.StopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleSuccess)

	if finalCanvasTurns.Load() != 0 || polishCalls.Load() != 0 {
		t.Fatalf("expected 0ms direct commit with zero final Canvas and zero polish calls, got canvas=%d polish=%d", finalCanvasTurns.Load(), polishCalls.Load())
	}
	if len(native.injections) != 1 || native.injections[0].Text != "检查一下 SDK 状态。" {
		t.Fatalf("unexpected injected text: %+v", native.injections)
	}
}

func TestVocabOnDemandRecallAndCanvasNoDuplication(t *testing.T) {
	vocab, err := stt.OpenVocabulary(filepath.Join(t.TempDir(), "vocab.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Populate > 50 long words and > 30 long corrections so core floor saturates rune budget
	// and target terms sort past the compact core floor.
	for i := range 35 {
		word := string(rune('A'+i%26)) + "aaLongCoreTerm" + string(rune('0'+i%10)) + string(rune('a'+i/10))
		if err := vocab.SetWord(word, true); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 25 {
		from := "aa长纠错原词" + string(rune('a'+i))
		to := "aa长纠错正词" + string(rune('a'+i))
		if err := vocab.SetCorrection(from, to, true); err != nil {
			t.Fatal(err)
		}
	}
	// Late-alphabetical targets outside the Top-25/Top-20 core floor.
	for _, w := range []string{"SDK", "Mypeless", "空中云汇", "合养宠物", "JSBridge"} {
		if err := vocab.SetWord(w, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := vocab.SetCorrection("g s bridge", "JSBridge", true); err != nil {
		t.Fatal(err)
	}
	if err := vocab.SetCorrection("软加载", "懒加载", true); err != nil {
		t.Fatal(err)
	}

	// 1. Spaced acronym "s d k" recalls "SDK"; alias/correction "g s bridge" recalls "JSBridge";
	//    CJK homophone bigram "空中云会" recalls "空中云汇"; "合养宠物" and "软加载" recalled on demand.
	recalled := RecallPolishGlossary(vocab, "帮我看看 s d k 还有 g s bridge 在空中云会上的合养宠物和软加载问题")
	for _, want := range []string{"SDK", "g s bridge→JSBridge", "空中云汇", "合养宠物", "软加载→懒加载"} {
		if !strings.Contains(recalled, want) {
			t.Fatalf("expected on-demand recall of %q in:\n%s", want, recalled)
		}
	}

	// 2. Short ASCII acronym boundary check: "said" must NOT falsely match "AI".
	if recallMatchesText("he said hello", "hesaidhello", "AI") {
		t.Fatal("said must not falsely match AI")
	}
	if !recallMatchesText("use s d k now", "usesdknow", "SDK") {
		t.Fatal("spaced 's d k' should match SDK")
	}

	// 3. Canvas prompt caps vocab words <= 40, corrections <= 25, and never duplicates between ScenePrompt and VocabWords.
	ctrl := NewController(Deps{Vocabulary: vocab})
	in, matcher := ctrl.toolPromptInput(domain.ActiveAppContext{AppName: "Herdr"}, domain.DefaultSettings())
	if len(in.VocabWords) > canvasCoreTermsLimit {
		t.Fatalf("expected canvas vocabWords capped at %d, got %d", canvasCoreTermsLimit, len(in.VocabWords))
	}
	// Local matcher still holds the full vocabulary for deterministic highlighting.
	if len(matcher.Words()) < 40 {
		t.Fatalf("expected full VocabMatcher preserved locally, got %d words", len(matcher.Words()))
	}
	for _, w := range in.VocabWords {
		if strings.Contains(in.ScenePrompt, "→"+w) {
			t.Fatalf("word %q duplicated between ScenePrompt corrections and VocabWords", w)
		}
	}
}

type slowInterruptDriverSession struct {
	name             string
	interruptDelay   time.Duration
	turnStarted      chan struct{}
	interruptEntered chan struct{}
	interruptDone    chan struct{}
	closed           atomic.Int32
}

func (s *slowInterruptDriverSession) RunTurn(ctx context.Context, _ canvas.DeltaTurn, _ canvas.ToolCallHandler) (canvas.TurnMeta, error) {
	select {
	case s.turnStarted <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return canvas.TurnMeta{Driver: s.name}, ctx.Err()
}

func (s *slowInterruptDriverSession) Interrupt() error {
	select {
	case s.interruptEntered <- struct{}{}:
	default:
	}
	time.Sleep(s.interruptDelay)
	select {
	case s.interruptDone <- struct{}{}:
	default:
	}
	return nil
}

func (s *slowInterruptDriverSession) Close() error {
	s.closed.Add(1)
	return nil
}

func (s *slowInterruptDriverSession) DriverName() string {
	return s.name
}

func TestAbortForDirectPolishAsyncCleanupDoesNotBlockAndCoordinatesNextStart(t *testing.T) {
	sess := &slowInterruptDriverSession{
		name:             "codex",
		interruptDelay:   200 * time.Millisecond,
		turnStarted:      make(chan struct{}, 2),
		interruptEntered: make(chan struct{}, 2),
		interruptDone:    make(chan struct{}, 2),
	}
	factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
		return sess, nil
	}
	native := &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Herdr", BundleID: "dev.herdr.app"}}
	ctrl, _, emit := canvasTestFixture(t, factory, nil, native, nil, func(s *domain.Settings) {
		s.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost:1234/v1", Model: "gpt-fast"}
	})

	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	emit("这是一句正在实时校准的长句，松键时不能被慢中断阻塞。")
	awaitValue(t, sess.turnStarted)

	ctrl.mu.Lock()
	rec := ctrl.rec
	ctrl.mu.Unlock()
	if rec == nil || rec.canvas == nil {
		t.Fatal("expected active canvas session")
	}

	// abortForDirectPolish must return immediately (< 30ms) even while Interrupt blocks for 200ms.
	start := time.Now()
	skipped, _ := rec.canvas.abortForDirectPolish("这是一句正在实时校准的长句，松键时不能被慢中断阻塞。")
	elapsed := time.Since(start)
	if skipped {
		t.Fatal("expected skipped=false")
	}
	if elapsed >= 30*time.Millisecond {
		t.Fatalf("abortForDirectPolish blocked for %v, want < 30ms (interrupt takes 200ms)", elapsed)
	}

	// Active canvas must already be cleared so stale snapshots cannot pollute Polishing UI.
	ctrl.canvasMu.Lock()
	activeAfterAbort := ctrl.activeCanvas
	ctrl.canvasMu.Unlock()
	if activeAfterAbort != nil {
		t.Fatal("expected activeCanvas cleared synchronously by abortForDirectPolish")
	}

	// Wait until the background async reset has entered Interrupt().
	awaitValue(t, sess.interruptEntered)

	// Starting a new Live Canvas immediately while the previous async reset is still in flight
	// MUST safely wait for the previous async reset to finish before reusing the runtime.
	nextRec := &recordingSession{
		mode:     domain.HotkeyPTT,
		target:   native.activeApp,
		settings: ctrl.Snapshot().Settings,
	}
	startNext := time.Now()
	ok := ctrl.startLiveCanvas(t.Context(), nextRec)
	nextElapsed := time.Since(startNext)
	if !ok {
		t.Fatal("expected subsequent startLiveCanvas to succeed")
	}
	select {
	case <-sess.interruptDone:
	default:
		t.Fatal("startLiveCanvas returned before previous async reset finished Interrupt")
	}
	if nextElapsed < 100*time.Millisecond {
		t.Fatalf("expected startLiveCanvas to wait for in-flight 200ms async reset, returned in %v", nextElapsed)
	}

	nextRec.canvas.cancelAndReset()
	if err := ctrl.CancelRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestTryZeroLatencyCommitMediumUtteranceAndFallbacks(t *testing.T) {
	t.Run("medium_single_intent_multi_segment_commits_in_0ms", func(t *testing.T) {
		liveEdited := make(chan string, 4)
		var finalCanvasTurns atomic.Int32
		var polishCalls atomic.Int32

		factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
			return &fakeCanvasDriverSession{
				name: "codex",
				runTurn: func(ctx context.Context, turn canvas.DeltaTurn, tool canvas.ToolCallHandler) (canvas.TurnMeta, error) {
					if turn.Final {
						finalCanvasTurns.Add(1)
					}
					ops := make([]canvas.PatchOp, 0, len(turn.Segments))
					for _, seg := range turn.Segments {
						revised := strings.ReplaceAll(seg.RawText, "s d k", "SDK")
						ops = append(ops, canvas.PatchOp{
							Op:          "replace",
							SegID:       seg.ID,
							DisplayText: &revised,
							Kind:        "polish",
						})
					}
					args, _ := json.Marshal(map[string]any{"ops": ops})
					if _, ok := tool(ctx, "subtitle_patch", args); ok && !turn.Final {
						for _, seg := range turn.Segments {
							liveEdited <- seg.ID
						}
					}
					return canvas.TurnMeta{Driver: "codex"}, nil
				},
			}, nil
		}
		client := &fakePolishClient{
			polish: func(_ context.Context, req domain.PolishRequest) (string, error) {
				polishCalls.Add(1)
				return "SHOULD_NOT_POLISH:" + req.Text, nil
			},
		}
		native := &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Herdr", BundleID: "dev.herdr.app"}}
		ctrl, sub, emit := canvasTestFixture(t, factory, nil, native, client, func(s *domain.Settings) {
			s.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost:1234/v1", Model: "gpt-fast"}
		})

		// ~42 runes (between 15 and 60 runes), split across two segments via punctuation pause.
		part1 := "帮我检查一下这个 s d k 初始化流程，"
		full := part1 + "确认在 macOS 下面不会因为重复注册导致崩溃。"
		if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		emit(part1)
		awaitValue(t, liveEdited)
		emit(full)
		awaitValue(t, liveEdited)

		if err := ctrl.StopRecording(t.Context()); err != nil {
			t.Fatal(err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)

		if finalCanvasTurns.Load() != 0 || polishCalls.Load() != 0 {
			t.Fatalf("expected 0ms zero-latency commit for medium single-intent utterance, got canvasFinal=%d polish=%d", finalCanvasTurns.Load(), polishCalls.Load())
		}
		want := "帮我检查一下这个 SDK 初始化流程，确认在 macOS 下面不会因为重复注册导致崩溃。"
		if len(native.injections) != 1 || native.injections[0].Text != want {
			t.Fatalf("unexpected injected text: %+v, want %q", native.injections, want)
		}
	})

	t.Run("fallback_guards_for_multipoint_selfedit_trailing_words_scenes_and_length", func(t *testing.T) {
		codeScene := domain.Scene{ID: string(domain.SceneCodeComment), Kind: domain.SceneCodeComment}
		emailScene := domain.Scene{ID: string(domain.SceneEmail), Kind: domain.SceneEmail}
		meetingScene := domain.Scene{ID: string(domain.SceneMeetingNotes), Kind: domain.SceneMeetingNotes}
		translateScene := domain.Scene{ID: string(domain.SceneTranslation), Kind: domain.SceneTranslation}

		cases := []struct {
			name         string
			segRaw       string
			segDisp      string
			segState     domain.SegmentState
			selfEdit     bool
			finalRaw     string
			scene        domain.Scene
			selectedText string
			disableFast  bool
			wantCommit   bool
		}{
			{
				name:       "30_rune_clean_code_scene_commits",
				segRaw:     "请帮我检查一下缓存前缀在并发调用时的稳定性表现如何。",
				segDisp:    "请帮我检查一下缓存前缀在并发调用时的稳定性表现如何。",
				segState:   domain.SegmentEdited,
				finalRaw:   "请帮我检查一下缓存前缀在并发调用时的稳定性表现如何。",
				scene:      codeScene,
				wantCommit: true,
			},
			{
				name:       "version_number_1_2_is_not_multipoint",
				segRaw:     "帮我把依赖升级到 v1.2 版本然后跑一下单测。",
				segDisp:    "帮我把依赖升级到 v1.2 版本，然后跑一下单测。",
				segState:   domain.SegmentEdited,
				finalRaw:   "帮我把依赖升级到 v1.2 版本然后跑一下单测。",
				scene:      codeScene,
				wantCommit: true,
			},
			{
				name:       "multipoint_lingwai_falls_back",
				segRaw:     "先修一下缓存问题，另外把日志级别调低一点。",
				segDisp:    "先修一下缓存问题，另外把日志级别调低一点。",
				segState:   domain.SegmentEdited,
				finalRaw:   "先修一下缓存问题，另外把日志级别调低一点。",
				scene:      codeScene,
				wantCommit: false,
			},
			{
				name:       "multipoint_numbered_list_falls_back",
				segRaw:     "1.检查缓存命中率 2.检查线程释放情况",
				segDisp:    "1. 检查缓存命中率 2. 检查线程释放情况",
				segState:   domain.SegmentEdited,
				finalRaw:   "1.检查缓存命中率 2.检查线程释放情况",
				scene:      codeScene,
				wantCommit: false,
			},
			{
				name:       "multipoint_qici_falls_back",
				segRaw:     "先把接口限流打开，其次把超时缩短到三秒。",
				segDisp:    "先把接口限流打开，其次把超时缩短到三秒。",
				segState:   domain.SegmentEdited,
				finalRaw:   "先把接口限流打开，其次把超时缩短到三秒。",
				scene:      codeScene,
				wantCommit: false,
			},
			{
				name:       "multipoint_haiyoujiushi_falls_back",
				segRaw:     "今天先把编译错误修掉，还有就是补一个单测。",
				segDisp:    "今天先把编译错误修掉，还有就是补一个单测。",
				segState:   domain.SegmentEdited,
				finalRaw:   "今天先把编译错误修掉，还有就是补一个单测。",
				scene:      codeScene,
				wantCommit: false,
			},
			{
				name:       "self_edit_doc_flag_falls_back",
				segRaw:     "帮我检查一下缓存逻辑有没有问题。",
				segDisp:    "帮我检查一下缓存逻辑有没有问题。",
				segState:   domain.SegmentEdited,
				selfEdit:   true,
				finalRaw:   "帮我检查一下缓存逻辑有没有问题。",
				scene:      codeScene,
				wantCommit: false,
			},
			{
				name:       "spoken_revision_falls_back",
				segRaw:     "明天下午三点开会不对改成四点开会。",
				segDisp:    "明天下午四点开会。",
				segState:   domain.SegmentEdited,
				finalRaw:   "明天下午三点开会不对改成四点开会。",
				scene:      codeScene,
				wantCommit: false,
			},
			{
				name:       "uncovered_trailing_words_falls_back",
				segRaw:     "帮我检查一下缓存前缀的稳定性",
				segDisp:    "帮我检查一下缓存前缀的稳定性",
				segState:   domain.SegmentEdited,
				finalRaw:   "帮我检查一下缓存前缀的稳定性以及耗时。",
				scene:      codeScene,
				wantCommit: false,
			},
			{
				name:       "residual_draft_falls_back",
				segRaw:     "帮我检查一下缓存逻辑。",
				segDisp:    "帮我检查一下缓存逻辑。",
				segState:   domain.SegmentDraft,
				finalRaw:   "帮我检查一下缓存逻辑。",
				scene:      codeScene,
				wantCommit: false,
			},
			{
				name:       "email_scene_falls_back",
				segRaw:     "麻烦确认一下下周三的项目评审时间。",
				segDisp:    "麻烦确认一下下周三的项目评审时间。",
				segState:   domain.SegmentEdited,
				finalRaw:   "麻烦确认一下下周三的项目评审时间。",
				scene:      emailScene,
				wantCommit: false,
			},
			{
				name:       "meeting_notes_scene_falls_back",
				segRaw:     "今天同步了客户端发布节奏和灰度计划。",
				segDisp:    "今天同步了客户端发布节奏和灰度计划。",
				segState:   domain.SegmentEdited,
				finalRaw:   "今天同步了客户端发布节奏和灰度计划。",
				scene:      meetingScene,
				wantCommit: false,
			},
			{
				name:       "translation_scene_falls_back",
				segRaw:     "请把这句话翻译成自然一点的英文。",
				segDisp:    "请把这句话翻译成自然一点的英文。",
				segState:   domain.SegmentEdited,
				finalRaw:   "请把这句话翻译成自然一点的英文。",
				scene:      translateScene,
				wantCommit: false,
			},
			{
				name:       "over_65_runes_falls_back",
				segRaw:     strings.Repeat("测", 66),
				segDisp:    strings.Repeat("测", 66),
				segState:   domain.SegmentEdited,
				finalRaw:   strings.Repeat("测", 66),
				scene:      codeScene,
				wantCommit: false,
			},
			{
				name:         "selected_text_falls_back",
				segRaw:       "润色这段选中内容。",
				segDisp:      "润色这段选中内容。",
				segState:     domain.SegmentEdited,
				finalRaw:     "润色这段选中内容。",
				scene:        codeScene,
				selectedText: "old text",
				wantCommit:   false,
			},
			{
				name:        "disable_fast_path_falls_back",
				segRaw:      "检查一下缓存命中率。",
				segDisp:     "检查一下缓存命中率。",
				segState:    domain.SegmentEdited,
				finalRaw:    "检查一下缓存命中率。",
				scene:       codeScene,
				disableFast: true,
				wantCommit:  false,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				doc := canvas.NewSubtitleDocument("test-zero", nil)
				seg := doc.AppendListening(tc.segRaw)
				if _, err := doc.SealDraft(seg.ID, false); err != nil {
					t.Fatalf("SealDraft failed: %v", err)
				}
				if tc.segState == domain.SegmentEdited {
					kind := "polish"
					if tc.selfEdit {
						kind = "self_edit"
					}
					disp := tc.segDisp
					resp := doc.ApplyPatch(canvas.PatchRequest{
						Epoch: doc.Epoch(),
						Ops: []canvas.PatchOp{{
							Op:          "replace",
							SegID:       seg.ID,
							DisplayText: &disp,
							Kind:        kind,
						}},
					})
					if !resp.OK {
						t.Fatalf("ApplyPatch failed: %+v", resp)
					}
				}
				ctrl := NewController(Deps{})
				cs := &canvasSession{
					ctrl:   ctrl,
					doc:    doc,
					feed:   canvas.NewFeedPolicy(doc, canvas.FeedConfig{}, nil),
					active: true,
				}
				settings := domain.DefaultSettings()
				settings.DisablePolishFastPath = tc.disableFast
				target := domain.ActiveAppContext{SelectedText: tc.selectedText}
				res, got := cs.tryZeroLatencyCommit(tc.finalRaw, settings, target, tc.scene)
				ctrl.workersWg.Wait()
				if got != tc.wantCommit {
					t.Fatalf("tryZeroLatencyCommit() = %v, want %v (res=%+v)", got, tc.wantCommit, res)
				}
				if tc.wantCommit && res.text != tc.segDisp {
					t.Fatalf("got committed text %q, want %q", res.text, tc.segDisp)
				}
			})
		}
	})
}

type fakeCooldownLLM struct {
	*fakePolishClient
	mu        sync.Mutex
	cooldowns []domain.LLMModelCooldown
}

func (f *fakeCooldownLLM) ModelCooldowns() []domain.LLMModelCooldown {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.LLMModelCooldown, len(f.cooldowns))
	copy(out, f.cooldowns)
	return out
}

func (f *fakeCooldownLLM) ClearModelCooldown(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	next := f.cooldowns[:0]
	for _, cd := range f.cooldowns {
		if cd.Key != key {
			next = append(next, cd)
		}
	}
	f.cooldowns = next
}

func (f *fakeCooldownLLM) ClearAllModelCooldowns() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cooldowns = nil
}

func TestLiveCanvasFollowsActiveLLMCandidateOnCooldown(t *testing.T) {
	var mu sync.Mutex
	var seenConfigs []domain.LLMConfig
	var factoryCreates atomic.Int32

	cdLLM := &fakeCooldownLLM{
		fakePolishClient: &fakePolishClient{
			polish: func(_ context.Context, req domain.PolishRequest) (string, error) {
				return req.Text, nil
			},
		},
	}

	ctrl := NewController(Deps{
		LLM:            cdLLM,
		CodexAvailable: func() bool { return true },
		CanvasDriverProvider: func(llmCfg domain.LLMConfig) canvas.DriverFactory {
			mu.Lock()
			seenConfigs = append(seenConfigs, llmCfg)
			mu.Unlock()
			return func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
				factoryCreates.Add(1)
				name := "api"
				if llmCfg.IsCodex() {
					name = "codex"
				}
				return &fakeCanvasDriverSession{name: name}, nil
			}
		},
	})
	defer func() { _ = ctrl.Stop(context.Background()) }()

	primaryCodex := domain.LLMConfig{
		Provider:        string(domain.LLMCodex),
		Model:           "gpt-6-luna",
		ReasoningEffort: "none",
		Fallbacks: []domain.LLMConfig{
			{
				Provider:        string(domain.LLMCodex),
				Model:           "gpt-5.4-mini",
				ReasoningEffort: "low",
			},
			{
				Provider:      "deepseek",
				BaseURL:       "https://api.deepseek.com/v1",
				Model:         "deepseek-chat",
				CredentialKey: "llm.deepseek",
			},
		},
	}
	settings := domain.DefaultSettings()
	settings.AutoPolish = true
	settings.LiveStreaming = true
	settings.LLM = primaryCodex

	startOne := func(s domain.Settings) *canvasSession {
		rec := &recordingSession{
			mode:     domain.HotkeyPTT,
			settings: s,
			target:   domain.ActiveAppContext{BundleID: "com.example.editor"},
		}
		if !ctrl.startLiveCanvas(t.Context(), rec) {
			t.Fatal("startLiveCanvas returned false")
		}
		cs := rec.canvas
		cs.cancelAndReset()
		return cs
	}

	// 1. No cooldown -> uses primary Codex (gpt-6-luna).
	cs1 := startOne(settings)
	if cs1.driverName != string(domain.CanvasDriverCodex) {
		t.Fatalf("cs1.driverName = %q, want codex", cs1.driverName)
	}

	// 2. Primary Codex cooling down -> switches Live Canvas to #2 Codex (gpt-5.4-mini, low).
	cdLLM.mu.Lock()
	cdLLM.cooldowns = []domain.LLMModelCooldown{{
		Key:      primaryCodex.CanonicalKey(),
		Provider: string(domain.LLMCodex),
		Model:    "gpt-6-luna",
		Until:    time.Now().Add(time.Minute),
	}}
	cdLLM.mu.Unlock()
	cs2 := startOne(settings)
	if cs2.driverName != string(domain.CanvasDriverCodex) {
		t.Fatalf("cs2.driverName = %q, want codex", cs2.driverName)
	}
	if cs2.orch == cs1.orch {
		t.Fatal("expected new canvas orchestrator when switching from primary Codex to fallback Codex model")
	}

	// 3. Both Codex models cooling down -> switches Live Canvas to #3 DeepSeek API.
	cdLLM.mu.Lock()
	cdLLM.cooldowns = append(cdLLM.cooldowns, domain.LLMModelCooldown{
		Key:      primaryCodex.Fallbacks[0].CanonicalKey(),
		Provider: string(domain.LLMCodex),
		Model:    "gpt-5.4-mini",
		Until:    time.Now().Add(2 * time.Minute),
	})
	cdLLM.mu.Unlock()
	cs3 := startOne(settings)
	if cs3.driverName != string(domain.CanvasDriverAPI) {
		t.Fatalf("cs3.driverName = %q, want api", cs3.driverName)
	}
	if cs3.orch == cs2.orch {
		t.Fatal("expected new canvas orchestrator when switching from Codex to API fallback")
	}

	// 4. Primary recovers -> switches Live Canvas back to #1 Codex (gpt-6-luna).
	cdLLM.ClearAllModelCooldowns()
	cs4 := startOne(settings)
	if cs4.driverName != string(domain.CanvasDriverCodex) {
		t.Fatalf("cs4.driverName = %q, want codex", cs4.driverName)
	}

	// 5. Third-party primary (LiveCanvas=true) cooling down -> switches to Codex fallback model.
	thirdParty := domain.DefaultSettings()
	thirdParty.AutoPolish = true
	thirdParty.LiveStreaming = true
	thirdParty.LLM = domain.LLMConfig{
		Provider: "openai",
		BaseURL:  "https://api.openai.com/v1",
		Model:    "gpt-4.1",
		Fallbacks: []domain.LLMConfig{
			{Provider: string(domain.LLMCodex), Model: "gpt-5.3-codex", ReasoningEffort: "medium"},
		},
	}
	cdLLM.mu.Lock()
	cdLLM.cooldowns = []domain.LLMModelCooldown{{
		Key:      thirdParty.LLM.CanonicalKey(),
		Provider: "openai",
		Model:    "gpt-4.1",
		Until:    time.Now().Add(time.Minute),
	}}
	cdLLM.mu.Unlock()
	cs5 := startOne(thirdParty)
	if cs5.driverName != string(domain.CanvasDriverCodex) {
		t.Fatalf("cs5.driverName = %q, want codex", cs5.driverName)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seenConfigs) != 5 {
		t.Fatalf("seenConfigs len = %d, want 5: %+v", len(seenConfigs), seenConfigs)
	}
	if !seenConfigs[0].IsCodex() || seenConfigs[0].Model != "gpt-6-luna" {
		t.Fatalf("seenConfigs[0] = %+v, want codex gpt-6-luna", seenConfigs[0])
	}
	if !seenConfigs[1].IsCodex() || seenConfigs[1].Model != "gpt-5.4-mini" || seenConfigs[1].ReasoningEffort != "low" {
		t.Fatalf("seenConfigs[1] = %+v, want codex gpt-5.4-mini low", seenConfigs[1])
	}
	if seenConfigs[2].Provider != "deepseek" || seenConfigs[2].Model != "deepseek-chat" {
		t.Fatalf("seenConfigs[2] = %+v, want deepseek deepseek-chat", seenConfigs[2])
	}
	if !seenConfigs[3].IsCodex() || seenConfigs[3].Model != "gpt-6-luna" {
		t.Fatalf("seenConfigs[3] = %+v, want recovered codex gpt-6-luna", seenConfigs[3])
	}
	if !seenConfigs[4].IsCodex() || seenConfigs[4].Model != "gpt-5.3-codex" || seenConfigs[4].ReasoningEffort != "medium" {
		t.Fatalf("seenConfigs[4] = %+v, want codex gpt-5.3-codex medium", seenConfigs[4])
	}
}

func TestHelperFakeCodexFallbackRouter(t *testing.T) {
	if os.Getenv("MYPELESS_FAKE_CODEX_FALLBACK") == "" {
		return
	}
	write := func(v any) {
		data, _ := json.Marshal(v)
		_, _ = fmt.Fprintf(os.Stdout, "%s\n", data)
	}
	reader := bufio.NewReader(os.Stdin)
	seq := 0
	threadMeta := make(map[string]string)
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			return
		}
		var req map[string]any
		if json.Unmarshal(line, &req) != nil {
			continue
		}
		method, _ := req["method"].(string)
		id := req["id"]
		switch method {
		case "initialize":
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}})
		case "model/list":
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result": map[string]any{
					"data": []map[string]any{
						{"id": "gpt-6-luna", "supportedReasoningEfforts": []map[string]any{{"reasoningEffort": "none"}, {"reasoningEffort": "low"}}},
						{"id": "gpt-5.4-mini", "supportedReasoningEfforts": []map[string]any{{"reasoningEffort": "low"}, {"reasoningEffort": "medium"}, {"reasoningEffort": "high"}}},
					},
				},
			})
		case "thread/start":
			params, _ := req["params"].(map[string]any)
			reqModel, _ := params["model"].(string)
			respModel := reqModel
			if respModel == "" {
				respModel = "gpt-6-luna"
			}
			seq++
			tid := fmt.Sprintf("tf-%d", seq)
			threadMeta[tid] = respModel
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result": map[string]any{
					"thread":               map[string]any{"id": tid},
					"model":                respModel,
					"isolatedDynamicTools": true,
					"instructionSources":   []string{},
				},
			})
		case "turn/start":
			params, _ := req["params"].(map[string]any)
			tid, _ := params["threadId"].(string)
			effort, _ := params["effort"].(string)
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"turn": map[string]any{"id": "turn-1"}}})
			reply := threadMeta[tid] + "|" + effort
			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "item/agentMessage/delta",
				"params":  map[string]any{"threadId": tid, "delta": reply},
			})
			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "turn/completed",
				"params":  map[string]any{"threadId": tid, "turn": map[string]any{"status": "completed"}},
			})
		}
	}
}

func TestRouterThirdPartyToCodexAndCodexToCodexPassesModelAndEffort(t *testing.T) {
	t.Setenv("MYPELESS_FAKE_CODEX_FALLBACK", "1")
	pool := codexrpc.NewCodexPool(codexrpc.CodexConfig{
		BinaryPath:   os.Args[0],
		Args:         []string{"-test.run=^TestHelperFakeCodexFallbackRouter$"},
		StartTimeout: 3 * time.Second,
		IdleTimeout:  30 * time.Second,
	})
	defer pool.Close()

	// Failing OpenAI primary server returning 429.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"rate limited"}}`))
	}))
	defer srv.Close()

	openaiClient := llm.NewOpenAIClient(nil, llm.WithHTTPClient(srv.Client()))
	codexClient := llm.NewCodexClient(pool)
	defer codexClient.Close()
	router := llm.NewRouterClient(openaiClient, codexClient)

	// 1. Third-party primary fails -> falls back to Codex with explicit model & effort.
	cfg1 := domain.LLMConfig{
		Provider: "openai",
		BaseURL:  srv.URL + "/v1",
		Model:    "gpt-4.1",
		Fallbacks: []domain.LLMConfig{
			{
				Provider:        string(domain.LLMCodex),
				Model:           "gpt-5.4-mini",
				ReasoningEffort: "high",
			},
		},
	}
	got, err := router.Polish(t.Context(), cfg1, domain.PolishRequest{Text: "hello world"})
	if err != nil {
		t.Fatalf("Polish third-party->codex failed: %v", err)
	}
	if got != "gpt-5.4-mini|high" {
		t.Fatalf("got %q, want %q", got, "gpt-5.4-mini|high")
	}

	// 2. Primary Codex (model A) vs Fallback Codex (model B, effort low):
	// both candidates have distinct CanonicalKey() and each passes its own Model & ReasoningEffort.
	cfg2 := domain.LLMConfig{
		Provider:        string(domain.LLMCodex),
		Model:           "gpt-6-luna",
		ReasoningEffort: "none",
		Fallbacks: []domain.LLMConfig{
			{
				Provider:        string(domain.LLMCodex),
				Model:           "gpt-5.4-mini",
				ReasoningEffort: "low",
			},
		},
	}
	gotPrimary, err := router.Polish(t.Context(), cfg2, domain.PolishRequest{Text: "hello"})
	if err != nil || gotPrimary != "gpt-6-luna|none" {
		t.Fatalf("primary codex Polish = %q, err = %v (want gpt-6-luna|none)", gotPrimary, err)
	}
	gotFallbackOnly, err := router.Polish(t.Context(), cfg2.Fallbacks[0], domain.PolishRequest{Text: "hello"})
	if err != nil || gotFallbackOnly != "gpt-5.4-mini|low" {
		t.Fatalf("fallback codex Polish = %q, err = %v (want gpt-5.4-mini|low)", gotFallbackOnly, err)
	}
}

func TestHarnessHistoryAcrossRecordings(t *testing.T) {
	t.Setenv("MYPELESS_FAKE_CODEX_FALLBACK", "1")
	pool := codexrpc.NewCodexPool(codexrpc.CodexConfig{BinaryPath: os.Args[0], Args: []string{"-test.run=^TestHelperFakeCodexFallbackRouter$"}})
	defer pool.Close()
	store, err := storage.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctrl := &Controller{deps: Deps{Store: store}}
	ctx := t.Context()
	thread, err := pool.OpenThread(ctx, codexrpc.ThreadInit{Model: "gpt-6-luna", ReasoningEffort: "none"})
	if err != nil {
		t.Fatal(err)
	}
	for i, app := range []string{"Editor", "Browser"} {
		rec := &recordingSession{target: domain.ActiveAppContext{AppName: app}}
		observed := ctrl.observeUsage(ctx, rec, domain.UsageFeaturePolish)
		if _, err := thread.RunTextTurn(observed, "<context>Active scene: plain</context><transcript>one &amp; two</transcript>", nil); err != nil {
			t.Fatal(err)
		}
		ctrl.finishUsage(rec, int64(i+1))
	}
	thread.Close()
	deadline := time.Now().Add(3 * time.Second)
	for {
		sessions, err := ctrl.ListHarnessSessions(ctx, 10, 0)
		if err != nil {
			t.Fatal(err)
		}
		turns, err := ctrl.GetHarnessSessionTurns(ctx, thread.ID())
		if err != nil {
			t.Fatal(err)
		}
		if len(sessions) == 1 && sessions[0].TurnCount == 2 && !sessions[0].EndedAt.IsZero() && len(turns) == 2 && turns[0].DictationID == 1 && turns[1].DictationID == 2 {
			if turns[0].RotationReason != "cold_start" || turns[1].RotationReason != "reuse" || turns[1].AppName != "Browser" || turns[0].RawInput != "one & two" || turns[1].OutputText != "gpt-6-luna|none" || turns[0].SceneID != "plain" {
				t.Fatalf("history %+v", turns)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("history delivery timed out: %+v %+v", sessions, turns)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestLivePaperEditThroughInjection(t *testing.T) {
	for _, live := range []bool{true, false} {
		t.Run(fmt.Sprint("canvas=", live), func(t *testing.T) {
			ctx := t.Context()
			turns := make(chan string, 8)
			factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
				return &fakeCanvasDriverSession{runTurn: func(_ context.Context, turn canvas.DeltaTurn, _ canvas.ToolCallHandler) (canvas.TurnMeta, error) {
					turns <- canvas.FormatDeltaEnvelope(turn)
					return canvas.TurnMeta{}, nil
				}}, nil
			}
			polished := make(chan string, 4)
			client := &fakePolishClient{polish: func(_ context.Context, req domain.PolishRequest) (string, error) {
				polished <- req.Text
				return "旧稿", nil
			}}
			var testFactory canvas.DriverFactory
			if live {
				testFactory = factory
			}
			native := &fakeNative{activeApp: domain.ActiveAppContext{BundleID: "com.example.editor"}}
			ctrl, sub, emit := canvasTestFixture(t, testFactory, nil, native, client, func(s *domain.Settings) {
				s.LiveStreaming = true
				s.DisablePolishFastPath = true
			})
			if err := ctrl.ApplyLivePaperEdit(ctx, "idle"); !errors.Is(err, domain.ErrNotFound) {
				t.Fatal(err)
			}
			if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
				t.Fatal(err)
			}
			emit("旧稿")
			if err := ctrl.ApplyLivePaperEdit(ctx, "第一次改稿"); err != nil {
				t.Fatal(err)
			}
			emit("旧稿继续")
			if got := ctrl.Snapshot().Capsule.PartialText; got != "第一次改稿继续" {
				t.Fatal(got)
			}
			const edited = "第二次改稿\n继续"
			if err := ctrl.ApplyLivePaperEdit(ctx, edited); err != nil {
				t.Fatal(err)
			}
			if got := ctrl.Snapshot().Capsule.PartialText; got != edited {
				t.Fatal(got)
			}
			emit("旧稿继续 追加一段新内容")
			const want = edited + " 追加一段新内容"
			snap := ctrl.Snapshot().Capsule
			if snap.PartialText != want || live && (snap.Canvas == nil || canvasDisplayText(*snap.Canvas) != want) {
				t.Fatalf("partial=%q canvas=%+v", snap.PartialText, snap.Canvas)
			}
			if err := ctrl.StopRecording(ctx); err != nil {
				t.Fatal(err)
			}
			awaitPhase(t, sub, domain.CapsuleSuccess)
			if len(native.injections) != 1 || native.injections[0].Text != want {
				t.Fatalf("injections=%+v", native.injections)
			}
			if live {
				found := false
				for len(turns) > 0 {
					if prompt := <-turns; strings.Contains(prompt, edited) && strings.Contains(prompt, "追加一段新内容") {
						found = true
					}
				}
				if !found || len(polished) > 0 {
					t.Fatal("missing edited context or unprotected fallback")
				}
			} else if len(polished) != 1 || <-polished != want {
				t.Fatal("wrong input to polish")
			}
		})
	}
}

func TestLiveCanvasNoSpeechSecondRecordingDoesNotDeadlock(t *testing.T) {
	runCase := func(t *testing.T, emitRound1LiveTurn bool) {
		t.Helper()

		var mu sync.Mutex
		var round int
		var currentPartial func(domain.PartialTranscript)
		streamReady := make(chan struct{}, 4)
		liveTurnDone := make(chan struct{}, 2)

		engine := &fakeStreamEngine{
			fakeSTTEngine: &fakeSTTEngine{
				id: domain.STTAppleSpeech,
				fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
					mu.Lock()
					r := round
					mu.Unlock()
					if r == 1 {
						return domain.Transcription{}, domain.ErrNoSpeech
					}
					return domain.Transcription{Text: "第二轮正常语音转写。", Language: "zh-CN"}, nil
				},
			},
			start: func(_ context.Context, _ domain.TranscribeOptions, partial func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
				mu.Lock()
				round++
				r := round
				currentPartial = partial
				mu.Unlock()
				select {
				case streamReady <- struct{}{}:
				default:
				}
				return &fakeStreamSession{
					push:   func(domain.AudioChunk) error { return nil },
					cancel: func() {},
					finish: func(context.Context) (domain.Transcription, error) {
						if r == 1 {
							return domain.Transcription{}, domain.ErrNoSpeech
						}
						return domain.Transcription{Text: "第二轮正常语音转写。", Language: "zh-CN"}, nil
					},
				}, nil
			},
		}

		var factoryCalls atomic.Int32
		factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
			factoryCalls.Add(1)
			return &fakeCanvasDriverSession{
				name: "codex",
				runTurn: func(ctx context.Context, turn canvas.DeltaTurn, onTool canvas.ToolCallHandler) (canvas.TurnMeta, error) {
					ops := make([]canvas.PatchOp, 0, len(turn.Segments))
					for _, seg := range turn.Segments {
						revised := strings.ReplaceAll(seg.RawText, "语音转写", "Live Canvas 上屏")
						ops = append(ops, canvas.PatchOp{
							Op:          "replace",
							SegID:       seg.ID,
							DisplayText: &revised,
							Kind:        "polish",
						})
					}
					args, _ := json.Marshal(map[string]any{"ops": ops})
					onTool(ctx, "subtitle_patch", args)
					if !turn.Final {
						select {
						case liveTurnDone <- struct{}{}:
						default:
						}
					}
					return canvas.TurnMeta{Driver: "codex", Model: "gpt-5.4-mini"}, nil
				},
			}, nil
		}

		native := &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Herdr", BundleID: "dev.herdr.app"}}
		ctrl, sub := dictationFixture(t, Deps{
			Audio:                   &fakeAudio{stopBuf: domain.AudioBuffer{Duration: time.Second}},
			Native:                  native,
			CanvasDriverFactory:     factory,
			CanvasFinalFlushTimeout: 200 * time.Millisecond,
			CanvasTickInterval:      15 * time.Millisecond,
			CanvasFeedConfig: canvas.FeedConfig{
				PauseTimeout:    40 * time.Millisecond,
				PunctTimeout:    25 * time.Millisecond,
				MaxSegmentRunes: 45,
			},
		}, engine, func(s *domain.Settings) {
			s.AutoPolish = true
			s.LiveStreaming = true
			s.CodexContextPolicy = domain.CodexContextReuse
			s.LLM = domain.LLMConfig{Provider: "omlx", Model: "test"}
		})

		// Round 1: StartRecording -> (optional live turn) -> StopRecording -> ErrNoSpeech -> CapsuleError.
		if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
			t.Fatalf("round 1 StartRecording: %v", err)
		}
		awaitValue(t, streamReady)

		ctrl.canvasMu.Lock()
		firstRT := ctrl.canvasRT
		var firstOrch *canvas.Orchestrator
		if firstRT != nil {
			firstOrch = firstRT.orch
		}
		firstActive := ctrl.activeCanvas
		ctrl.canvasMu.Unlock()
		if firstOrch == nil || firstActive == nil {
			t.Fatalf("expected active live canvas in round 1, orch=%v active=%v", firstOrch, firstActive)
		}
		firstEpoch := firstActive.epoch

		if emitRound1LiveTurn {
			mu.Lock()
			p := currentPartial
			mu.Unlock()
			p(domain.PartialTranscript{Text: "第一轮有杂音。", Language: "zh-CN"})
			awaitValue(t, liveTurnDone)
		}

		if err := ctrl.StopRecording(t.Context()); err != nil {
			t.Fatalf("round 1 StopRecording: %v", err)
		}
		awaitPhase(t, sub, domain.CapsuleError)

		// No activeCanvas leak after ErrNoSpeech failure.
		ctrl.canvasMu.Lock()
		leaked := ctrl.activeCanvas
		ctrl.canvasMu.Unlock()
		if leaked != nil {
			t.Fatalf("expected activeCanvas cleared after ErrNoSpeech, still have epoch=%d", leaked.epoch)
		}

		// Round 2: Immediately trigger StartRecording reusing the same warm Orchestrator.
		// Previously this self-deadlocked on Controller.mu inside ResetDocument -> Interrupt -> SetAgentStatus -> onCanvasSnapshot.
		startErrCh := make(chan error, 1)
		go func() {
			startErrCh <- ctrl.StartRecording(t.Context(), domain.HotkeyPTT)
		}()
		select {
		case err := <-startErrCh:
			if err != nil {
				t.Fatalf("round 2 StartRecording failed: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("round 2 StartRecording deadlocked after round 1 ErrNoSpeech")
		}

		// Controller.Snapshot() must stay completely responsive (Controller.mu not deadlocked).
		snapCh := make(chan domain.AppSnapshot, 1)
		go func() {
			snapCh <- ctrl.Snapshot()
		}()
		var snap domain.AppSnapshot
		select {
		case snap = <-snapCh:
		case <-time.After(2 * time.Second):
			t.Fatal("ctrl.Snapshot() deadlocked after round 2 StartRecording")
		}
		if snap.Capsule.Phase != domain.CapsuleListening {
			t.Fatalf("round 2 phase = %v, want CapsuleListening", snap.Capsule.Phase)
		}

		awaitValue(t, streamReady)

		ctrl.canvasMu.Lock()
		secondOrch := ctrl.canvasRT.orch
		secondActive := ctrl.activeCanvas
		ctrl.canvasMu.Unlock()
		if secondOrch != firstOrch {
			t.Fatal("expected round 2 to reuse warm Orchestrator")
		}
		if secondActive == nil || secondActive.epoch <= firstEpoch {
			t.Fatalf("expected round 2 epoch > %d, got %+v", firstEpoch, secondActive)
		}

		mu.Lock()
		p := currentPartial
		mu.Unlock()
		p(domain.PartialTranscript{Text: "第二轮正常语音转写。", Language: "zh-CN"})
		if err := ctrl.StopRecording(t.Context()); err != nil {
			t.Fatalf("round 2 StopRecording: %v", err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)

		if len(native.injections) != 1 || native.injections[0].Text != "第二轮正常Live Canvas 上屏。" {
			t.Fatalf("unexpected round 2 injections: %+v", native.injections)
		}
		if emitRound1LiveTurn && factoryCalls.Load() != 1 {
			t.Fatalf("expected single warm driver session reused across rounds, got %d", factoryCalls.Load())
		}
	}

	t.Run("cold_no_speech_then_reuse_orchestrator", func(t *testing.T) {
		runCase(t, false)
	})

	t.Run("warm_live_turn_then_no_speech_then_reuse_orchestrator", func(t *testing.T) {
		runCase(t, true)
	})

	t.Run("prepare_live_canvas_runs_outside_controller_mutex", func(t *testing.T) {
		var ctrl *Controller
		providerChecked := make(chan struct{}, 1)
		engine := &fakeStreamEngine{
			fakeSTTEngine: &fakeSTTEngine{id: domain.STTAppleSpeech},
			start: func(_ context.Context, _ domain.TranscribeOptions, _ func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
				return &fakeStreamSession{cancel: func() {}}, nil
			},
		}
		var sub <-chan domain.AppSnapshot
		ctrl, sub = dictationFixture(t, Deps{
			Audio:  &fakeAudio{stopBuf: domain.AudioBuffer{Duration: time.Second}},
			Native: &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Herdr"}},
			CanvasDriverProvider: func(domain.LLMConfig) canvas.DriverFactory {
				// Calling ctrl.Snapshot() synchronously here would self-deadlock if StartRecording held ctrl.mu.
				_ = ctrl.Snapshot()
				select {
				case providerChecked <- struct{}{}:
				default:
				}
				return func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
					return &fakeCanvasDriverSession{name: "codex"}, nil
				}
			},
		}, engine, func(s *domain.Settings) {
			s.AutoPolish = true
			s.LiveStreaming = true
			s.LLM = domain.LLMConfig{Provider: "omlx", Model: "test"}
		})
		_ = sub

		done := make(chan error, 1)
		go func() {
			done <- ctrl.StartRecording(t.Context(), domain.HotkeyPTT)
		}()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("StartRecording: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("StartRecording deadlocked while CanvasDriverProvider called ctrl.Snapshot()")
		}
		awaitValue(t, providerChecked)
		if err := ctrl.CancelRecording(t.Context()); err != nil {
			t.Fatalf("CancelRecording: %v", err)
		}
	})
}

func TestRemoteStreamLiveCanvasNoSpeechSecondRoundDoesNotDeadlock(t *testing.T) {
	var mu sync.Mutex
	var round int

	engine := &fakeStreamEngine{
		fakeSTTEngine: &fakeSTTEngine{
			id: domain.STTAppleSpeech,
			fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				mu.Lock()
				r := round
				mu.Unlock()
				if r == 1 {
					return domain.Transcription{}, domain.ErrNoSpeech
				}
				return domain.Transcription{Text: "手表第二轮正常上屏。", Language: "zh-CN"}, nil
			},
		},
		start: func(_ context.Context, _ domain.TranscribeOptions, partial func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
			mu.Lock()
			round++
			r := round
			mu.Unlock()
			return &fakeStreamSession{
				push:   func(domain.AudioChunk) error { return nil },
				cancel: func() {},
				finish: func(context.Context) (domain.Transcription, error) {
					if r == 1 {
						return domain.Transcription{}, domain.ErrNoSpeech
					}
					partial(domain.PartialTranscript{Text: "手表第二轮正常上屏。", Language: "zh-CN"})
					return domain.Transcription{Text: "手表第二轮正常上屏。", Language: "zh-CN"}, nil
				},
			}, nil
		},
	}

	factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
		return &fakeCanvasDriverSession{
			name: "codex",
			runTurn: func(ctx context.Context, turn canvas.DeltaTurn, onTool canvas.ToolCallHandler) (canvas.TurnMeta, error) {
				ops := make([]canvas.PatchOp, 0, len(turn.Segments))
				for _, seg := range turn.Segments {
					revised := seg.RawText
					ops = append(ops, canvas.PatchOp{
						Op:          "replace",
						SegID:       seg.ID,
						DisplayText: &revised,
						Kind:        "polish",
					})
				}
				args, _ := json.Marshal(map[string]any{"ops": ops})
				onTool(ctx, "subtitle_patch", args)
				return canvas.TurnMeta{Driver: "codex", Model: "gpt-5.4-mini"}, nil
			},
		}, nil
	}

	native := &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Notes", BundleID: "com.apple.Notes", ProcessID: 88}}
	ctrl, _ := dictationFixture(t, Deps{
		Audio:                   &fakeAudio{},
		Native:                  native,
		CanvasDriverFactory:     factory,
		CanvasFinalFlushTimeout: 200 * time.Millisecond,
		CanvasTickInterval:      15 * time.Millisecond,
		CanvasFeedConfig: canvas.FeedConfig{
			PauseTimeout:    40 * time.Millisecond,
			PunctTimeout:    25 * time.Millisecond,
			MaxSegmentRunes: 45,
		},
	}, engine, func(s *domain.Settings) {
		s.AutoPolish = true
		s.LiveStreaming = true
		s.CodexContextPolicy = domain.CodexContextReuse
		s.LLM = domain.LLMConfig{Provider: "omlx", Model: "test"}
	})

	pcm := makeSinePCM16(16000, 1920, 0.25)

	// Round 1: RunRemoteStream with ErrNoSpeech -> CapsuleError & clean activeCanvas.
	chunks1 := make(chan []byte, 2)
	chunks1 <- pcm
	close(chunks1)
	_, _, err := ctrl.RunRemoteStream(
		t.Context(),
		domain.ComputeRequest{DeviceName: "Apple Watch", SessionID: "ws-no-speech-1"},
		domain.AudioFormat{SampleRate: 16000, Channels: 1},
		chunks1,
		nil,
		func(context.Context, string) (domain.InjectionResult, error) {
			return domain.InjectionResult{Status: domain.OutputInserted}, nil
		},
	)
	if !errors.Is(err, domain.ErrNoSpeech) {
		t.Fatalf("round 1 RunRemoteStream err = %v, want ErrNoSpeech", err)
	}
	ctrl.canvasMu.Lock()
	firstOrch := ctrl.canvasRT.orch
	leaked := ctrl.activeCanvas
	ctrl.canvasMu.Unlock()
	if firstOrch == nil {
		t.Fatal("expected live canvas orchestrator initialized in round 1")
	}
	if leaked != nil {
		t.Fatalf("expected activeCanvas cleared after round 1 ErrNoSpeech, got epoch=%d", leaked.epoch)
	}

	// Round 2: Immediately run RunRemoteStream reusing warm Orchestrator — must not deadlock!
	type streamResult struct {
		res     domain.ComputeResult
		outcome domain.RemoteInjectOutcome
		err     error
	}
	done := make(chan streamResult, 1)
	var injectedText string
	go func() {
		chunks2 := make(chan []byte, 2)
		chunks2 <- pcm
		close(chunks2)
		res, out, rErr := ctrl.RunRemoteStream(
			t.Context(),
			domain.ComputeRequest{DeviceName: "Apple Watch", SessionID: "ws-no-speech-2"},
			domain.AudioFormat{SampleRate: 16000, Channels: 1},
			chunks2,
			nil,
			func(_ context.Context, text string) (domain.InjectionResult, error) {
				injectedText = text
				return domain.InjectionResult{Status: domain.OutputInserted}, nil
			},
		)
		done <- streamResult{res: res, outcome: out, err: rErr}
	}()

	var r2 streamResult
	select {
	case r2 = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("round 2 RunRemoteStream deadlocked after round 1 ErrNoSpeech")
	}
	if r2.err != nil || !r2.outcome.Injected || r2.res.FinalText != "手表第二轮正常上屏。" || injectedText != "手表第二轮正常上屏。" {
		t.Fatalf("unexpected round 2 RunRemoteStream result: res=%+v outcome=%+v err=%v injected=%q", r2.res, r2.outcome, r2.err, injectedText)
	}

	snapCh := make(chan domain.AppSnapshot, 1)
	go func() {
		snapCh <- ctrl.Snapshot()
	}()
	select {
	case snap := <-snapCh:
		if snap.Capsule.Phase != domain.CapsuleSuccess {
			t.Fatalf("round 2 final capsule phase = %v, want CapsuleSuccess", snap.Capsule.Phase)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ctrl.Snapshot() deadlocked after round 2 RunRemoteStream")
	}

	ctrl.canvasMu.Lock()
	secondOrch := ctrl.canvasRT.orch
	ctrl.canvasMu.Unlock()
	if secondOrch != firstOrch {
		t.Fatal("expected round 2 RunRemoteStream to reuse warm Orchestrator")
	}
}

func TestLiveCanvasFinalSubsumedDedupAndReplaceAllPipeline(t *testing.T) {
	const fullPolished = "还有补充的需求点：交给他在这个 PR 里实现，把之前的预估公式统一更新到最新版本"

	for _, tc := range []struct {
		name string
		op   func(turn canvas.DeltaTurn) []byte
	}{
		{
			name: "issue_817_replace_s1_forgets_s2_to_s4",
			op: func(turn canvas.DeltaTurn) []byte {
				return []byte(fmt.Sprintf(`{"ops":[{"seg_id":%q,"op":"replace","display_text":%q,"kind":"polish"}]}`, turn.Segments[0].ID, fullPolished))
			},
		},
		{
			name: "atomic_replace_all",
			op: func(canvas.DeltaTurn) []byte {
				return []byte(fmt.Sprintf(`{"ops":[{"op":"replace_all","display_text":%q,"kind":"polish"}]}`, fullPolished))
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
				return &fakeCanvasDriverSession{
					name: "codex",
					runTurn: func(ctx context.Context, turn canvas.DeltaTurn, onTool canvas.ToolCallHandler) (canvas.TurnMeta, error) {
						if !turn.Final {
							// Live pass: light polish each incoming segment.
							var ops []canvas.PatchOp
							for _, seg := range turn.Segments {
								txt := seg.RawText
								ops = append(ops, canvas.PatchOp{SegID: seg.ID, Op: "replace", DisplayText: &txt, Kind: "polish"})
							}
							args, _ := json.Marshal(map[string]any{"ops": ops})
							onTool(ctx, "subtitle_patch", args)
							return canvas.TurnMeta{Driver: "codex", EarlyExit: true}, nil
						}
						resp, ok := onTool(ctx, "subtitle_patch", tc.op(turn))
						if !ok {
							t.Errorf("final subtitle_patch failed: %s", string(resp))
						}
						return canvas.TurnMeta{Driver: "codex", EarlyExit: true}, nil
					},
				}, nil
			}
			native := &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Herdr"}}
			ctrl, sub, _ := canvasTestFixture(t, factory, nil, native, &fakePolishClient{}, func(s *domain.Settings) {
				s.LiveStreaming = true
				s.DisablePolishFastPath = true
			})

			if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
				t.Fatal(err)
			}
			// Build 4 distinct segments s1..s4 as captured during a live canvas session.
			ctrl.canvasMu.Lock()
			cs := ctrl.activeCanvas
			ctrl.canvasMu.Unlock()
			if cs == nil {
				t.Fatal("expected active canvas session")
			}
			cs.doc.AddDraft("还有补充的需求点", false)
			cs.doc.AddDraft("交给他在这个 PR 里实现", false)
			cs.doc.AddDraft("把之前的预估公式", false)
			cs.doc.AddDraft("统一更新到最新版本", false)
			// Exercise flushAndCommit directly to verify the exact final_canvas pipeline path.
			res := cs.flushAndCommit(t.Context(), "")
			if res.flushErr != nil || !res.finalApplied {
				t.Fatalf("flushAndCommit failed: err=%v finalApplied=%v", res.flushErr, res.finalApplied)
			}
			if res.text != fullPolished {
				t.Fatalf("expected clean deduplicated final text:\ngot:  %q\nwant: %q", res.text, fullPolished)
			}
			// Clean up recording cleanly.
			_ = ctrl.CancelRecording(t.Context())
			awaitPhase(t, sub, domain.CapsuleIdle)
		})
	}
}

func TestLiveCanvasFinalShrinkWarningLog(t *testing.T) {
	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(origOut)

	const longRaw = "我希望正式版本打开设置页之后摇晃手机会出现一个隐藏选项点进去打开开发者模式菜单方便排查问题也可以自己装开发包只要正式版有个配置项控制即可"
	const shortOut = "正式版留个配置项。"

	factory := func(context.Context, canvas.SessionInit) (canvas.DriverSession, error) {
		return &fakeCanvasDriverSession{
			name: "codex",
			runTurn: func(ctx context.Context, turn canvas.DeltaTurn, onTool canvas.ToolCallHandler) (canvas.TurnMeta, error) {
				if !turn.Final {
					return canvas.TurnMeta{Driver: "codex", EarlyExit: true}, nil
				}
				args, _ := json.Marshal(map[string]any{
					"ops": []map[string]any{
						{"op": "replace_all", "display_text": shortOut, "kind": "self_edit"},
					},
				})
				onTool(ctx, "subtitle_patch", args)
				return canvas.TurnMeta{Driver: "codex", EarlyExit: true}, nil
			},
		}, nil
	}
	native := &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Herdr"}}
	ctrl, sub, _ := canvasTestFixture(t, factory, nil, native, &fakePolishClient{}, func(s *domain.Settings) {
		s.LiveStreaming = true
		s.DisablePolishFastPath = true
	})

	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	ctrl.canvasMu.Lock()
	cs := ctrl.activeCanvas
	ctrl.canvasMu.Unlock()
	if cs == nil {
		t.Fatal("expected active canvas session")
	}
	cs.doc.AddDraft(longRaw, false)
	res := cs.flushAndCommit(t.Context(), longRaw)
	if res.flushErr != nil || !res.finalApplied {
		t.Fatalf("flushAndCommit failed: err=%v finalApplied=%v", res.flushErr, res.finalApplied)
	}
	// Explicit self_edit is preserved verbatim while still logging a diagnostic warning.
	if res.text != shortOut {
		t.Fatalf("expected explicit self_edit preserved, got %q want %q", res.text, shortOut)
	}
	if !strings.Contains(logBuf.String(), "final_output_shrunk") {
		t.Fatalf("expected final_output_shrunk warning in log, got:\n%s", logBuf.String())
	}
	_ = ctrl.CancelRecording(t.Context())
	awaitPhase(t, sub, domain.CapsuleIdle)
}
