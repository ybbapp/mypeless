//go:build darwin

package screen

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
	"time"
)

func TestEncodeImageJPEGDownscaleAndMemory(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 2048, 1024))
	for y := 0; y < 1024; y++ {
		for x := 0; x < 2048; x++ {
			src.SetRGBA(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 180, A: 255})
		}
	}
	data, w, h, err := EncodeImageJPEG(src, MaxCaptureLongEdge, DefaultCaptureJPEGQuality)
	if err != nil {
		t.Fatalf("EncodeImageJPEG failed: %v", err)
	}
	if w != 1024 || h != 512 {
		t.Fatalf("expected 1024x512, got %dx%d", w, h)
	}
	if len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 {
		t.Fatalf("expected JPEG magic bytes, got %x", data[:min(4, len(data))])
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("jpeg.DecodeConfig failed: %v", err)
	}
	if cfg.Width != 1024 || cfg.Height != 512 {
		t.Fatalf("decoded size mismatch: %dx%d", cfg.Width, cfg.Height)
	}
}

func TestCleanOCRTextAndSecureField(t *testing.T) {
	raw := "  Error:   timeout \r\n\nError: timeout\n  foo  bar \n"
	got := CleanOCRText(raw, 50)
	want := "Error: timeout\nfoo bar"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if truncated := CleanOCRText("abcdef", 3); truncated != "abc" {
		t.Fatalf("expected truncated abc, got %q", truncated)
	}
	if !IsSecureOCRField("AXSecureTextField") || !IsSecureOCRField("password") {
		t.Fatal("expected secure roles to be detected")
	}
	if IsSecureOCRField("AXTextArea") {
		t.Fatal("did not expect AXTextArea to be secure")
	}
}

func TestRecognizeTextFromImageDarwin(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 200, 80))
	for y := 0; y < 80; y++ {
		for x := 0; x < 200; x++ {
			img.SetRGBA(x, y, color.RGBA{255, 255, 255, 255})
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// Verifies Vision.framework loads and executes VNRecognizeTextRequest cleanly on an in-memory image.
	text, err := RecognizeTextFromImage(ctx, img, 500)
	if err != nil {
		t.Fatalf("RecognizeTextFromImage failed: %v", err)
	}
	_ = text

	// Secure field must short-circuit without touching screen capture.
	if s, err := RecognizeScreenContext(ctx, "AXSecureTextField", 500); err != nil || s != "" {
		t.Fatalf("expected secure field skip, got %q err=%v", s, err)
	}
}
