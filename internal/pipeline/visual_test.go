package pipeline

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
	markers := VisualMarkers(imgs)
	if !strings.Contains(markers, "[image-1 at 8.2s]") {
		t.Fatalf("unexpected markers: %q", markers)
	}
	combined := CombineScreenContext(markers, "Error: nil pointer")
	if !strings.Contains(combined, "[image-1 at 8.2s]") || !strings.Contains(combined, "Error: nil pointer") {
		t.Fatalf("unexpected combined context: %q", combined)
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

func TestControllerVisualCaptureFullAndNotice(t *testing.T) {
	c := NewController(Deps{})
	c.mu.Lock()
	c.rec = &recordingSession{visual: NewVisualCaptureCollector(time.Now())}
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
	if c.AddVisualCapture([]byte{4, 5}, "image/jpeg", 100, 100) {
		t.Fatal("expected 4th capture to be rejected")
	}

	c.NotifyVisualNotice(domain.Message{Key: "screen.select.limitReached"})
	if snap := c.Snapshot(); snap.Capsule.VisualNotice.Key != "screen.select.limitReached" {
		t.Fatalf("expected limitReached visual notice in snapshot, got %+v", snap.Capsule.VisualNotice)
	}
}
