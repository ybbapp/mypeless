package native

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"reflect"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf16"

	"github.com/ybbapp/mypeless/internal/domain"
)

func testTinyPNG(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, c)
	img.Set(1, 1, c)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func testTinyJPEG(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, c)
	img.Set(1, 1, c)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type multimodalFakeDesktop struct {
	fakeDesktop
	ops         []string
	pngWrites   [][]byte
	secure      bool
	nonEditable bool
}

func (m *multimodalFakeDesktop) typeText(pid int, units []uint16) error {
	if pid != m.app.ProcessID {
		return domain.ErrTargetChanged
	}
	m.ops = append(m.ops, "type:"+string(utf16.Decode(units)))
	return nil
}

func (m *multimodalFakeDesktop) paste(pid int) error {
	if pid != m.app.ProcessID {
		return domain.ErrTargetChanged
	}
	m.pastes++
	m.ops = append(m.ops, "paste")
	return nil
}

func (m *multimodalFakeDesktop) clipboardWritePNG(pngData []byte, expected *int, transient bool) (*int, error) {
	if expected != nil && m.board.change != *expected {
		return nil, errClipboardChanged
	}
	m.board.change++
	m.pngWrites = append(m.pngWrites, append([]byte(nil), pngData...))
	m.board.items = [][]clipboardFlavor{{{kind: "public.png", data: append([]byte(nil), pngData...)}}}
	m.ops = append(m.ops, "clip_png")
	ch := m.board.change
	return &ch, nil
}

func (m *multimodalFakeDesktop) clipboardRestore(snapshot clipboardSnapshot, expected int) error {
	if m.board.change == expected {
		m.restoreCalls++
		m.board.items = snapshot.items
		m.board.change++
		m.ops = append(m.ops, "restore")
	}
	return nil
}

func (m *multimodalFakeDesktop) secureInputEnabled() bool { return false }
func (m *multimodalFakeDesktop) capturePasteTarget(pid int) pasteTarget {
	if m.nonEditable {
		return pasteTarget{pid: pid, bundleID: m.app.BundleID, role: "AXWindow", hasElement: true}
	}
	return pasteTarget{pid: pid, bundleID: m.app.BundleID, role: "AXTextArea", hasElement: true, secureField: m.secure}
}
func (m *multimodalFakeDesktop) readPasteField(pasteTarget) fieldReading   { return fieldReading{} }
func (m *multimodalFakeDesktop) pasteFocusMoved(pasteTarget) bool          { return false }
func (m *multimodalFakeDesktop) releasePasteTarget(pasteTarget)            {}
func (m *multimodalFakeDesktop) postKeyPress(int, domain.KeyPress) error   { return nil }

func TestSplitInterleavedSegmentsAndStrip(t *testing.T) {
	imgs := []domain.ImageAttachment{
		{Seq: 1, Marker: "[img_1]", Data: []byte{1}},
		{Seq: 2, Marker: "[img_2]", Data: []byte{2}},
		{Seq: 3, Marker: "[img_3]", Data: []byte{3}},
	}
	steps := SplitInterleavedSegments("帮我看看 [img_1] 和 [img_2] 的区别", imgs)
	if len(steps) != 4 {
		t.Fatalf("expected 4 steps (img_1, img_2, tail, fallback img_3), got %d: %+v", len(steps), steps)
	}
	if steps[0].Text != "帮我看看 [img_1]" || steps[0].Image == nil || steps[0].Image.Seq != 1 {
		t.Fatalf("unexpected step 0: %+v", steps[0])
	}
	if steps[1].Text != " 和 [img_2]" || steps[1].Image == nil || steps[1].Image.Seq != 2 {
		t.Fatalf("unexpected step 1: %+v", steps[1])
	}
	if steps[2].Text != " 的区别" || steps[2].Image != nil {
		t.Fatalf("unexpected step 2: %+v", steps[2])
	}
	if steps[3].Text != "" || steps[3].Image == nil || steps[3].Image.Seq != 3 {
		t.Fatalf("unexpected fallback step 3: %+v", steps[3])
	}

	if got := StripVisualMarkers("帮我看看 [img_1] 和 [img_2] 的区别"); got != "帮我看看 和 的区别" {
		t.Fatalf("unexpected stripped text: %q", got)
	}
}

func TestEnsurePNGBytesConvertsJPEG(t *testing.T) {
	jpg := testTinyJPEG(t, color.RGBA{R: 12, G: 120, B: 240, A: 255})
	out, err := EnsurePNGBytes(jpg, "image/jpeg")
	if err != nil {
		t.Fatalf("EnsurePNGBytes failed: %v", err)
	}
	if !bytes.HasPrefix(out, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatal("expected valid PNG signature after JPEG conversion")
	}
	if _, err := png.Decode(bytes.NewReader(out)); err != nil {
		t.Fatalf("converted bytes failed png.Decode: %v", err)
	}
}

func TestInjectMultimodalInterleavedOrderAndRestore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		desk := &multimodalFakeDesktop{
			fakeDesktop: fakeDesktop{
				app:    domain.ActiveAppContext{ProcessID: 42, BundleID: "com.example.chat"},
				access: domain.PermissionGranted,
				board: clipboardSnapshot{
					change: 1,
					items:  [][]clipboardFlavor{{{kind: plainTextType, data: []byte("ORIGINAL")}}},
				},
			},
		}
		b := &bridge{
			platform:               func() (desktop, error) { return desk, nil },
			pasteDelay:             250 * time.Millisecond,
			interleavedPasteWait:   180 * time.Millisecond,
			interleavedRestoreWait: 280 * time.Millisecond,
		}
		img1 := domain.ImageAttachment{Seq: 1, Marker: "[img_1]", MIME: "image/png", Data: testTinyPNG(t, color.RGBA{R: 255, A: 255})}
		img2 := domain.ImageAttachment{Seq: 2, Marker: "[img_2]", MIME: "image/jpeg", Data: testTinyJPEG(t, color.RGBA{B: 255, A: 255})}

		res, err := b.InjectMultimodal(context.Background(), domain.InjectionRequest{
			Target:           desk.app,
			Text:             "帮我看看 [img_1] 和 [img_2] 的区别",
			ProtectClipboard: true,
		}, []domain.ImageAttachment{img1, img2})
		if err != nil || res.Status != domain.OutputInserted {
			t.Fatalf("expected OutputInserted, got status=%v err=%v", res.Status, err)
		}

		// Wait for scheduled clipboard restore after final Cmd+V.
		time.Sleep(300 * time.Millisecond)
		synctest.Wait()

		want := []string{
			"type:帮我看看 [img_1]",
			"clip_png",
			"paste",
			"type: 和 [img_2]",
			"clip_png",
			"paste",
			"type: 的区别",
			"restore",
		}
		if !reflect.DeepEqual(desk.ops, want) {
			t.Fatalf("unexpected interleaved ops:\n got: %v\nwant: %v", desk.ops, want)
		}
		if len(desk.pngWrites) != 2 {
			t.Fatalf("expected 2 PNG writes, got %d", len(desk.pngWrites))
		}
		for i, pw := range desk.pngWrites {
			if !bytes.HasPrefix(pw, []byte("\x89PNG\r\n\x1a\n")) {
				t.Fatalf("clipboard write %d was not PNG", i)
			}
		}
		if string(desk.board.items[0][0].data) != "ORIGINAL" {
			t.Fatalf("expected clipboard restored to ORIGINAL, got %q", string(desk.board.items[0][0].data))
		}
	})
}

func TestInjectMultimodalSecureFieldBlocked(t *testing.T) {
	desk := &multimodalFakeDesktop{
		secure: true,
		fakeDesktop: fakeDesktop{
			app:    domain.ActiveAppContext{ProcessID: 42, BundleID: "com.apple.Safari"},
			access: domain.PermissionGranted,
		},
	}
	b := &bridge{platform: func() (desktop, error) { return desk, nil }}
	img := domain.ImageAttachment{Seq: 1, Marker: "[img_1]", MIME: "image/png", Data: testTinyPNG(t, color.RGBA{G: 255, A: 255})}
	_, err := b.InjectMultimodal(context.Background(), domain.InjectionRequest{
		Target: desk.app,
		Text:   "secret [img_1]",
	}, []domain.ImageAttachment{img})
	if !errors.Is(err, domain.ErrSecureField) {
		t.Fatalf("expected ErrSecureField, got %v", err)
	}
	if len(desk.ops) != 0 {
		t.Fatalf("expected zero paste/type ops on secure field, got %v", desk.ops)
	}
}
