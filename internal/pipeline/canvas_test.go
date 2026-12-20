package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/canvas"
	"github.com/ybbapp/mypeless/internal/domain"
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
		s.LiveCanvas = true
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
	var factoryCalled atomic.Int32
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
	native := &fakeNative{activeApp: domain.ActiveAppContext{BundleID: "com.example.editor"}}
	ctrl, sub, emit := canvasTestFixture(t, factory, nil, native, client, func(s *domain.Settings) {
		s.LiveCanvas = false
		s.DisablePolishFastPath = true
	})
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	emit("你好世界，今天天气真不错")
	if err := ctrl.StopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleSuccess)
	if factoryCalled.Load() != 0 {
		t.Fatalf("canvas driver must not be called when LiveCanvas is false")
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
		t.Fatal(got)
	}
	snap.Segments[0].RawText = strings.Repeat("字", 45)
	if got := ctrl.canvasFlushBudget(snap); got != 6*time.Second {
		t.Fatal(got)
	}
	snap.Segments[0].RawText = "短句"
	snap.Segments = append(snap.Segments, domain.SubtitleSegment{State: domain.SegmentEdited}, domain.SubtitleSegment{State: domain.SegmentDraft})
	if got := ctrl.canvasFlushBudget(snap); got != 6*time.Second {
		t.Fatal(got)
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
	text, _, _, edited, _, err := cs.flushAndCommit(t.Context(), "刚刚识别成功率很低。撤销上一句")
	if err != nil || !edited || text != "" {
		t.Fatalf("edited=%t text=%q err=%v", edited, text, err)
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
	ctrl, sub, emit := canvasTestFixture(t, factory, nil, &fakeNative{}, nil, nil)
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
