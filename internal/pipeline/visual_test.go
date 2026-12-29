package pipeline

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/canvas"
	"github.com/ybbapp/mypeless/internal/domain"
)

func TestVisualCaptureCollectorAndMarkers(t *testing.T) {
	started := time.Now()
	c := NewVisualCaptureCollector(started)
	if !c.Add([]byte{1, 2, 3}, "image/jpeg", 100, 50, started.Add(8200*time.Millisecond)) {
		t.Fatal("expected first image to be accepted")
	}
	if !c.Add([]byte{4, 5}, "image/jpeg", 80, 40, started.Add(1200*time.Millisecond)) {
		t.Fatal("expected second image to be accepted")
	}
	if !c.Add([]byte{6}, "image/jpeg", 10, 10, started.Add(500*time.Millisecond)) {
		t.Fatal("expected third image to be accepted")
	}
	if c.Add([]byte{7}, "image/jpeg", 10, 10, started.Add(600*time.Millisecond)) {
		t.Fatal("expected fourth image to be rejected by cap")
	}
	imgs := c.Images()
	if imgs[0].Marker != "[img_1]" || imgs[1].Marker != "[img_2]" || imgs[2].Marker != "[img_3]" {
		t.Fatalf("unexpected image markers: %+v", imgs)
	}
	markers := VisualMarkers(imgs)
	if !strings.Contains(markers, "[image-1 at 8.2s]") {
		t.Fatalf("unexpected markers: %q", markers)
	}
	combined := CombineScreenContext(markers, "Error: nil pointer")
	if !strings.Contains(combined, "[image-1 at 8.2s]") || !strings.Contains(combined, "Error: nil pointer") {
		t.Fatalf("unexpected combined context: %q", combined)
	}
}

func TestProjectMarkersIntoTranscriptThreeLayers(t *testing.T) {
	t.Run("level 1 exact prefix", func(t *testing.T) {
		anchors := []visualAnchorState{
			{seq: 1, marker: "[img_1]", anchorRawFull: "帮我看看这里"},
			{seq: 2, marker: "[img_2]", anchorRawFull: "帮我看看这里和那里"},
		}
		got := ProjectMarkersIntoTranscript("帮我看看这里和那里的区别", 5000, anchors)
		want := "帮我看看这里 [img_1] 和那里 [img_2] 的区别"
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("level 2 normalized sliding window after punctuation and homophone edit", func(t *testing.T) {
		anchors := []visualAnchorState{
			{seq: 1, marker: "[img_1]", anchorRawFull: "帮我看看左边这个按钮"},
		}
		// STT added a comma and fixed a character earlier in the prefix.
		got := ProjectMarkersIntoTranscript("帮我，看一看左边这个按钮的颜色", 4000, anchors)
		if !strings.Contains(got, "左边这个按钮 [img_1] 的颜色") {
			t.Fatalf("unexpected level 2 projection: %q", got)
		}
	})

	t.Run("level 3 audio time ratio never splits english word", func(t *testing.T) {
		anchors := []visualAnchorState{
			{seq: 1, marker: "[img_1]", anchorAtMS: 2100},
		}
		raw := "Please check authentication configuration carefully"
		got := ProjectMarkersIntoTranscript(raw, 5000, anchors)
		if !strings.Contains(got, "[img_1]") {
			t.Fatalf("missing marker in %q", got)
		}
		// Ensure marker is surrounded by spaces (never embedded inside an English word).
		idx := strings.Index(got, "[img_1]")
		if idx > 0 && got[idx-1] != ' ' {
			t.Fatalf("marker split preceding word in %q", got)
		}
		if end := idx + len("[img_1]"); end < len(got) && got[end] != ' ' {
			t.Fatalf("marker split following word in %q", got)
		}
	})
}

func TestLiveCanvasVisualMarkerImmuneToSTTOverwriteAndRemovable(t *testing.T) {
	doc := canvas.NewSubtitleDocument("test-vis", nil)
	feed := canvas.NewFeedPolicy(doc, canvas.FeedConfig{}, nil)
	now := time.Now()

	// Partial arrives, user presses MouseDown at "帮我看看这里".
	feed.OnPartial("帮我看看这里", now)
	anchor := "帮我看看这里"
	// While dragging, STT emits more words.
	feed.OnPartial("帮我看看这里和那", now.Add(300*time.Millisecond))

	segID := feed.InsertVisualMarker(1, "[img_1]", anchor, now.Add(400*time.Millisecond))
	if segID == "" {
		t.Fatal("expected non-empty visual marker segment ID")
	}

	// Subsequent cumulative STT partial overwrites full sentence.
	feed.OnPartial("帮我看看这里和那里的区别", now.Add(700*time.Millisecond))
	snap := doc.Snapshot()
	var buf strings.Builder
	for _, seg := range snap.Segments {
		if seg.State != domain.SegmentDeleted {
			buf.WriteString(seg.DisplayText)
		}
	}
	got := buf.String()
	want := "帮我看看这里[img_1]和那里的区别"
	if got != want {
		t.Fatalf("expected locked marker untouched by STT partial:\n got: %q\nwant: %q", got, want)
	}

	// Agent cannot delete a committed visual_marker segment.
	patchResp := doc.ApplyPatch(canvas.PatchRequest{
		Epoch: doc.Epoch(),
		Ops:   []canvas.PatchOp{{SegID: segID, Op: "delete"}},
	})
	if patchResp.OK {
		t.Fatal("agent must not be allowed to delete committed visual_marker segment")
	}

	// User removal deletes the marker cleanly.
	if !doc.RemoveVisualMarker(segID, "[img_1]") {
		t.Fatal("expected RemoveVisualMarker to succeed")
	}
	if strings.Contains(doc.CommitText(), "[img_1]") {
		t.Fatalf("expected marker removed after RemoveVisualMarker, got %q", doc.CommitText())
	}
}

func TestEnsureVisualMarkersPreserved(t *testing.T) {
	imgs := []domain.ImageAttachment{
		{Seq: 1, Marker: "[img_1]"},
		{Seq: 2, Marker: "[img_2]"},
	}
	src := "帮我看看 [img_1] 和 [img_2] 的区别"
	// Simulate LLM dropping [img_2].
	got := EnsureVisualMarkersPreserved(src, "帮我对比 [img_1] 和另一张图的差异。", imgs)
	if !strings.Contains(got, "[img_1]") || !strings.Contains(got, "[img_2]") {
		t.Fatalf("expected both markers preserved, got %q", got)
	}
}

func TestTryZeroLatencyCommitBlockedWithVisualCaptures(t *testing.T) {
	doc := canvas.NewSubtitleDocument("z", nil)
	seg := doc.AppendListening("fix this error")
	_, _ = doc.SealDraft(seg.ID, false)
	text := "Fix this error."
	_ = doc.ApplyPatch(canvas.PatchRequest{
		Epoch: doc.Epoch(),
		Ops:   []canvas.PatchOp{{SegID: seg.ID, Op: "replace", DisplayText: &text}},
	})
	rec := &recordingSession{visual: NewVisualCaptureCollector(time.Now())}
	rec.visual.Add([]byte{1, 2, 3}, "image/png", 10, 10, time.Now())
	cs := &canvasSession{doc: doc, rec: rec}
	if _, ok := cs.tryZeroLatencyCommit("fix this error", domain.DefaultSettings(), domain.ActiveAppContext{}, domain.Scene{ID: "polish", Kind: domain.ScenePolish}); ok {
		t.Fatal("tryZeroLatencyCommit must return false when screenshots are attached")
	}
}

func TestIsImageUnsupportedError(t *testing.T) {
	if !IsImageUnsupportedError(errors.New("model does not support image input")) {
		t.Fatal("expected image unsupported error")
	}
	if !IsImageUnsupportedError(errors.New("unknown variant `image`")) {
		t.Fatal("expected image unsupported error")
	}
	if IsImageUnsupportedError(errors.New("rate limit exceeded")) {
		t.Fatal("did not expect rate limit to be classified as image unsupported")
	}
}

type fallbackLLM struct {
	calls     atomic.Int32
	sawImages atomic.Bool
	sawOCR    atomic.Bool
}

func (f *fallbackLLM) Polish(_ context.Context, _ domain.LLMConfig, req domain.PolishRequest) (string, error) {
	n := f.calls.Add(1)
	if len(req.Images) > 0 {
		f.sawImages.Store(true)
	}
	if strings.Contains(req.ScreenContext, "OCR_TOKEN") {
		f.sawOCR.Store(true)
	}
	if n == 1 && len(req.Images) > 0 {
		return "", errors.New("400 model does not support image input")
	}
	return "polished ok", nil
}
func (f *fallbackLLM) Translate(context.Context, domain.LLMConfig, domain.TranslateRequest) (string, error) {
	return "", nil
}
func (f *fallbackLLM) Complete(context.Context, domain.LLMConfig, domain.CompletionRequest) (string, error) {
	return "", nil
}
func (f *fallbackLLM) TestConnection(context.Context, domain.LLMConfig) error { return nil }
func (f *fallbackLLM) ListModels(context.Context, domain.LLMConfig) ([]string, error) {
	return nil, nil
}

func TestPolishDictationSilentImageFallback(t *testing.T) {
	llm := &fallbackLLM{}
	c := NewController(Deps{LLM: llm})
	c.mu.Lock()
	c.procActive = true
	c.procGen = 1
	c.mu.Unlock()
	req := domain.PolishRequest{
		Text:          "fix this error",
		ScreenContext: "[image-1 at 1.0s]\nOCR_TOKEN",
		Images:        []domain.ImageAttachment{{Seq: 1, MIME: "image/jpeg", Data: []byte{0xff, 0xd8}}},
	}
	out, skipped, err := c.polishDictationWithSuppress(context.Background(), 1, domain.LLMConfig{Provider: "openai", Model: "text-only"}, req, false)
	if err != nil || skipped || out != "polished ok" {
		t.Fatalf("expected silent fallback success, got out=%q skipped=%v err=%v", out, skipped, err)
	}
	if llm.calls.Load() != 2 {
		t.Fatalf("expected 2 LLM calls (with image + text-only retry), got %d", llm.calls.Load())
	}
	if !llm.sawImages.Load() || !llm.sawOCR.Load() {
		t.Fatalf("expected first call to include images and OCR context")
	}
}

func TestControllerVisualCaptureFullRemoveAndNotice(t *testing.T) {
	c := NewController(Deps{})
	c.mu.Lock()
	c.rec = &recordingSession{visual: NewVisualCaptureCollector(time.Now()), partial: domain.PartialTranscript{Text: "hello world"}}
	c.snapshot.Capsule.Phase = domain.CapsuleListening
	c.mu.Unlock()

	for i := 0; i < 3; i++ {
		if c.VisualCaptureFull() {
			t.Fatalf("should not be full at %d captures", i)
		}
		if !c.AddVisualCapture([]byte{1, 2, 3}, "image/jpeg", 100, 100) {
			t.Fatalf("expected capture %d to succeed", i+1)
		}
	}
	if !c.VisualCaptureFull() || c.VisualCaptureCount() != 3 {
		t.Fatalf("expected full at 3 captures, got count=%d full=%v", c.VisualCaptureCount(), c.VisualCaptureFull())
	}
	if len(c.Snapshot().Capsule.VisualThumbs) != 3 {
		t.Fatalf("expected 3 visual thumbs in snapshot, got %d", len(c.Snapshot().Capsule.VisualThumbs))
	}
	if c.AddVisualCapture([]byte{4, 5}, "image/jpeg", 100, 100) {
		t.Fatal("expected 4th capture to be rejected")
	}

	if !c.RemoveVisualCapture(2) {
		t.Fatal("expected RemoveVisualCapture(2) to succeed")
	}
	if c.VisualCaptureCount() != 2 || len(c.Snapshot().Capsule.VisualThumbs) != 2 {
		t.Fatalf("expected 2 captures after removal, got %d", c.VisualCaptureCount())
	}

	c.NotifyVisualNotice(domain.Message{Key: "screen.select.limitReached"})
	if snap := c.Snapshot(); snap.Capsule.VisualNotice.Key != "screen.select.limitReached" {
		t.Fatalf("expected limitReached visual notice in snapshot, got %+v", snap.Capsule.VisualNotice)
	}
}

func TestVisualSelectionStaysWithOriginalRecording(t *testing.T) {
	c := NewController(Deps{})
	first := &recordingSession{visual: NewVisualCaptureCollector(time.Now()), partial: domain.PartialTranscript{Text: "keep this"}}
	c.rec = first
	c.snapshot.Capsule.Phase = domain.CapsuleListening
	selection := c.VisualSelection()
	banner := &domain.VisualSelectBanner{Max: domain.MaxVisualCaptures, RemainingMS: 6000, TotalMS: 6000}
	if !selection.SetBanner(banner) {
		t.Fatal("active recording rejected the banner")
	}
	snapshot := c.Snapshot()
	snapshot.Capsule.VisualSelect.RemainingMS = 1
	if got := c.Snapshot().Capsule.VisualSelect.RemainingMS; got != 6000 {
		t.Fatalf("snapshot mutated published banner: %d", got)
	}
	anchor := selection.Anchor()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if selection.Attach(ctx, []byte{1}, 12, 12, anchor) {
		t.Fatal("cancelled capture attached")
	}
	for i := range domain.MaxVisualCaptures {
		if count, seq := selection.Progress(); count != i || seq != i+1 {
			t.Fatalf("capture progress = %d, next marker = %d", count, seq)
		}
		if !selection.Attach(context.Background(), []byte{1}, 24, 24, anchor) {
			t.Fatalf("capture %d failed", i+1)
		}
	}
	if got := c.Snapshot().Capsule; len(got.VisualThumbs) != 3 || !strings.Contains(got.PartialText, "keep this") {
		t.Fatalf("capture did not retain text and thumbnails: %+v", got)
	}
	c.rec = &recordingSession{visual: NewVisualCaptureCollector(time.Now())}
	c.snapshot.Capsule.VisualSelect = nil
	if selection.SetBanner(banner) || selection.Attach(context.Background(), []byte{1}, 24, 24, anchor) || selection.Anchor().Captured {
		t.Fatal("ended selection affected a new recording")
	}
}

func TestRecordingEndClearsVisualSelectBeforeProcessing(t *testing.T) {
	for _, stop := range []bool{true, false} {
		name := "cancel"
		if stop {
			name = "stop"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			var ctrl *Controller
			ended := false
			engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: "keep this"}, nil
			}}
			ctrl, _ = dictationFixture(t, Deps{
				Audio: &fakeAudio{stopBuf: domain.AudioBuffer{Samples: []float32{0.1}}},
				OnRecordingActive: func(active bool) {
					if !active {
						ended = true
						capsule := ctrl.Snapshot().Capsule
						if capsule.VisualSelect != nil || capsule.VisualNotice.Key != "" {
							t.Errorf("selection UI survived recording end: %+v", capsule)
						}
					}
				},
			}, engine, func(*domain.Settings) {})
			if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
				t.Fatal(err)
			}
			selection := ctrl.VisualSelection()
			selection.SetBanner(&domain.VisualSelectBanner{Dragging: true, Max: domain.MaxVisualCaptures})
			selection.Notify(domain.Message{Key: "screen.select.captureFailed"})
			end := ctrl.CancelRecording
			if stop {
				end = ctrl.StopRecording
			}
			if err := end(ctx); err != nil {
				t.Fatal(err)
			}
			if !ended || selection.SetBanner(&domain.VisualSelectBanner{Max: domain.MaxVisualCaptures}) {
				t.Fatal("selection remained active after recording ended")
			}
		})
	}
}
