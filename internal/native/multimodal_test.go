package native

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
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

type timedOp struct {
	op string
	at time.Time
}

type multimodalFakeDesktop struct {
	fakeDesktop
	ops         []string
	events      []timedOp
	pngWrites   [][]byte
	secure      bool
	nonEditable bool
}

func (m *multimodalFakeDesktop) recordOp(op string) {
	m.ops = append(m.ops, op)
	m.events = append(m.events, timedOp{op: op, at: time.Now()})
}

func (m *multimodalFakeDesktop) typeText(pid int, units []uint16) error {
	if pid != m.app.ProcessID {
		return domain.ErrTargetChanged
	}
	m.recordOp("type:" + string(utf16.Decode(units)))
	return nil
}

func (m *multimodalFakeDesktop) paste(pid int) error {
	if pid != m.app.ProcessID {
		return domain.ErrTargetChanged
	}
	m.pastes++
	m.recordOp("paste")
	return nil
}

func (m *multimodalFakeDesktop) clipboardWrite(text string, expected *int, transient bool) (*int, error) {
	ch, err := m.fakeDesktop.clipboardWrite(text, expected, transient)
	if err == nil {
		m.recordOp("clip_text:" + text)
	}
	return ch, err
}

func (m *multimodalFakeDesktop) clipboardWritePNG(pngData []byte, expected *int, transient bool) (*int, error) {
	if expected != nil && m.board.change != *expected {
		return nil, errClipboardChanged
	}
	m.board.change++
	m.pngWrites = append(m.pngWrites, append([]byte(nil), pngData...))
	m.board.items = [][]clipboardFlavor{{{kind: "public.png", data: append([]byte(nil), pngData...)}}}
	m.recordOp("clip_png")
	ch := m.board.change
	return &ch, nil
}

func (m *multimodalFakeDesktop) clipboardRestore(snapshot clipboardSnapshot, expected int) error {
	if m.board.change == expected {
		m.restoreCalls++
		m.board.items = snapshot.items
		m.board.change++
		m.recordOp("restore")
	}
	return nil
}

type fileImageFakeDesktop struct {
	*multimodalFakeDesktop
	fileWrites []string
	writeErr   error
}

func (f *fileImageFakeDesktop) clipboardWritePNGAndFile(pngData []byte, filePath string, expected *int, transient bool) (*int, error) {
	if f.writeErr != nil {
		return nil, f.writeErr
	}
	if expected != nil && f.board.change != *expected {
		return nil, errClipboardChanged
	}
	f.board.change++
	f.pngWrites = append(f.pngWrites, append([]byte(nil), pngData...))
	f.fileWrites = append(f.fileWrites, filePath)
	f.board.items = [][]clipboardFlavor{{
		{kind: fileURLType, data: []byte("file://" + filePath)},
		{kind: "public.png", data: append([]byte(nil), pngData...)},
	}}
	f.recordOp("clip_file_png")
	ch := f.board.change
	return &ch, nil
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

func TestInjectMultimodalTerminalImageHoldBeforeMultilineTextPaste(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		desk := &multimodalFakeDesktop{
			fakeDesktop: fakeDesktop{
				app:    domain.ActiveAppContext{ProcessID: 42, BundleID: "dev.herdr.app"},
				access: domain.PermissionGranted,
				board: clipboardSnapshot{
					change: 1,
					items:  [][]clipboardFlavor{{{kind: plainTextType, data: []byte("ORIGINAL")}}},
				},
			},
		}
		b := &bridge{platform: func() (desktop, error) { return desk, nil }}
		img1 := domain.ImageAttachment{Seq: 1, Marker: "[img_1]", MIME: "image/png", Data: testTinyPNG(t, color.RGBA{R: 255, A: 255})}
		img2 := domain.ImageAttachment{Seq: 2, Marker: "[img_2]", MIME: "image/png", Data: testTinyPNG(t, color.RGBA{B: 255, A: 255})}

		res, err := b.InjectMultimodal(context.Background(), domain.InjectionRequest{
			Target:           desk.app,
			Text:             "a [img_1] b\n\nc [img_2] d\n\ne",
			ProtectClipboard: true,
		}, []domain.ImageAttachment{img1, img2})
		if err != nil || res.Status != domain.OutputInserted {
			t.Fatalf("expected OutputInserted, got status=%v err=%v", res.Status, err)
		}

		// Drain scheduled clipboard restore before inspecting recorded events under lock.
		time.Sleep(defaultTerminalImageRestoreWait)
		synctest.Wait()

		b.inject.Lock()
		events := append([]timedOp(nil), desk.events...)
		b.inject.Unlock()

		// Locate img_1 paste -> step2 clipboardWrite, and img_2 paste -> step3 clipboardWrite.
		var img1PasteAt, step2WriteAt, img2PasteAt, step3WriteAt time.Time
		pasteCount := 0
		for _, ev := range events {
			switch ev.op {
			case "paste":
				pasteCount++
				switch pasteCount {
				case 1:
					img1PasteAt = ev.at
				case 3:
					img2PasteAt = ev.at
				}
			case "clip_text: b\n\nc [img_2]":
				step2WriteAt = ev.at
			case "clip_text: d\n\ne":
				step3WriteAt = ev.at
			}
		}
		if img1PasteAt.IsZero() || step2WriteAt.IsZero() || img2PasteAt.IsZero() || step3WriteAt.IsZero() {
			t.Fatalf("missing expected events: %+v", events)
		}
		if gap1 := step2WriteAt.Sub(img1PasteAt); gap1 < defaultTerminalImagePasteWait {
			t.Fatalf("gap between img_1 paste and step2 clipboardWrite = %v, want >= %v", gap1, defaultTerminalImagePasteWait)
		}
		if gap2 := step3WriteAt.Sub(img2PasteAt); gap2 < defaultTerminalImagePasteWait {
			t.Fatalf("gap between img_2 paste and step3 clipboardWrite = %v, want >= %v", gap2, defaultTerminalImagePasteWait)
		}
	})
}

func TestInjectMultimodalTerminalImageHoldBeforeNextImage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		desk := &multimodalFakeDesktop{
			fakeDesktop: fakeDesktop{
				app:    domain.ActiveAppContext{ProcessID: 42, BundleID: "dev.herdr.app"},
				access: domain.PermissionGranted,
				board: clipboardSnapshot{
					change: 1,
					items:  [][]clipboardFlavor{{{kind: plainTextType, data: []byte("ORIGINAL")}}},
				},
			},
		}
		b := &bridge{platform: func() (desktop, error) { return desk, nil }}
		img1 := domain.ImageAttachment{Seq: 1, Marker: "[img_1]", MIME: "image/png", Data: testTinyPNG(t, color.RGBA{R: 255, A: 255})}
		img2 := domain.ImageAttachment{Seq: 2, Marker: "[img_2]", MIME: "image/png", Data: testTinyPNG(t, color.RGBA{G: 255, A: 255})}

		res, err := b.InjectMultimodal(context.Background(), domain.InjectionRequest{
			Target:           desk.app,
			Text:             "[img_1] 和 [img_2]",
			ProtectClipboard: true,
		}, []domain.ImageAttachment{img1, img2})
		if err != nil || res.Status != domain.OutputInserted {
			t.Fatalf("expected OutputInserted, got status=%v err=%v", res.Status, err)
		}

		time.Sleep(defaultTerminalImageRestoreWait)
		synctest.Wait()

		b.inject.Lock()
		events := append([]timedOp(nil), desk.events...)
		b.inject.Unlock()

		var img1PasteAt, img2WriteAt time.Time
		pngCount := 0
		for _, ev := range events {
			if ev.op == "paste" && img1PasteAt.IsZero() {
				img1PasteAt = ev.at
			}
			if ev.op == "clip_png" {
				pngCount++
				if pngCount == 2 {
					img2WriteAt = ev.at
				}
			}
		}
		if img1PasteAt.IsZero() || img2WriteAt.IsZero() {
			t.Fatalf("missing expected events: %+v", events)
		}
		if gap := img2WriteAt.Sub(img1PasteAt); gap < defaultTerminalImagePasteWait {
			t.Fatalf("gap between img_1 paste and img_2 write = %v, want >= %v", gap, defaultTerminalImagePasteWait)
		}
	})
}

func TestInjectMultimodalTerminalFinalImageRestoreDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		desk := &multimodalFakeDesktop{
			fakeDesktop: fakeDesktop{
				app:    domain.ActiveAppContext{ProcessID: 42, BundleID: "dev.herdr.app"},
				access: domain.PermissionGranted,
				board: clipboardSnapshot{
					change: 1,
					items:  [][]clipboardFlavor{{{kind: plainTextType, data: []byte("ORIGINAL")}}},
				},
			},
		}
		b := &bridge{platform: func() (desktop, error) { return desk, nil }}
		img1 := domain.ImageAttachment{Seq: 1, Marker: "[img_1]", MIME: "image/png", Data: testTinyPNG(t, color.RGBA{R: 255, A: 255})}

		res, err := b.InjectMultimodal(context.Background(), domain.InjectionRequest{
			Target:           desk.app,
			Text:             "see [img_1]",
			ProtectClipboard: true,
		}, []domain.ImageAttachment{img1})
		if err != nil || res.Status != domain.OutputInserted {
			t.Fatalf("expected OutputInserted, got status=%v err=%v", res.Status, err)
		}

		// Must NOT restore at 280ms, 600ms, or 1199ms.
		time.Sleep(280 * time.Millisecond)
		synctest.Wait()
		b.inject.Lock()
		r280 := desk.restoreCalls
		b.inject.Unlock()
		if r280 != 0 {
			t.Fatalf("clipboard restored too early at 280ms (calls=%d)", r280)
		}

		time.Sleep(320 * time.Millisecond) // total 600ms
		synctest.Wait()
		b.inject.Lock()
		r600 := desk.restoreCalls
		b.inject.Unlock()
		if r600 != 0 {
			t.Fatalf("clipboard restored too early at 600ms (calls=%d)", r600)
		}

		time.Sleep(599 * time.Millisecond) // total 1199ms
		synctest.Wait()
		b.inject.Lock()
		r1199 := desk.restoreCalls
		b.inject.Unlock()
		if r1199 != 0 {
			t.Fatalf("clipboard restored too early at 1199ms (calls=%d)", r1199)
		}

		// Must restore at >= 1200ms.
		time.Sleep(1 * time.Millisecond) // total 1200ms
		synctest.Wait()
		b.inject.Lock()
		r1200 := desk.restoreCalls
		restoredText := string(desk.board.items[0][0].data)
		b.inject.Unlock()
		if r1200 != 1 || restoredText != "ORIGINAL" {
			t.Fatalf("expected restore at 1200ms, got calls=%d text=%q", r1200, restoredText)
		}
	})
}

func TestInjectMultimodalTerminalUsesFileAndPNGFastPath(t *testing.T) {
	pngBytes := testTinyPNG(t, color.RGBA{R: 10, G: 200, B: 100, A: 255})

	t.Run("terminal uses file+PNG fast path and prunes stale multimodal drops", func(t *testing.T) {
		dropDir := t.TempDir()
		staleMultimodal := filepath.Join(dropDir, "mypeless-img-1-1.png")
		if err := os.WriteFile(staleMultimodal, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		// Unrelated idle drop file must NOT be deleted by multimodal 30-min pruner.
		unrelatedDrop := filepath.Join(dropDir, "1700000000000-abcd-IMG_0001.jpg")
		if err := os.WriteFile(unrelatedDrop, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}

		synctest.Test(t, func(t *testing.T) {
			oldTime := time.Now().Add(-31 * time.Minute)
			if err := os.Chtimes(staleMultimodal, oldTime, oldTime); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(unrelatedDrop, oldTime, oldTime); err != nil {
				t.Fatal(err)
			}

			base := &multimodalFakeDesktop{
				fakeDesktop: fakeDesktop{
					app:    domain.ActiveAppContext{ProcessID: 42, BundleID: "dev.herdr.app"},
					access: domain.PermissionGranted,
					board: clipboardSnapshot{
						change: 1,
						items:  [][]clipboardFlavor{{{kind: plainTextType, data: []byte("ORIGINAL")}}},
					},
				},
			}
			desk := &fileImageFakeDesktop{multimodalFakeDesktop: base}
			b := &bridge{
				platform: func() (desktop, error) { return desk, nil },
				stageMultimodalPNG: func(data []byte) (string, error) {
					return stageMultimodalDropPNGInDir(dropDir, time.Now(), data)
				},
			}
			img := domain.ImageAttachment{Seq: 1, Marker: "[img_1]", MIME: "image/png", Data: pngBytes}
			res, err := b.InjectMultimodal(context.Background(), domain.InjectionRequest{
				Target:           desk.app,
				Text:             "check [img_1]",
				ProtectClipboard: true,
			}, []domain.ImageAttachment{img})
			if err != nil || res.Status != domain.OutputInserted {
				t.Fatalf("expected OutputInserted, got status=%v err=%v", res.Status, err)
			}

			time.Sleep(defaultTerminalImageRestoreWait)
			synctest.Wait()

			b.inject.Lock()
			ops := append([]string(nil), desk.ops...)
			fileWrites := append([]string(nil), desk.fileWrites...)
			b.inject.Unlock()

			if len(fileWrites) != 1 {
				t.Fatalf("expected 1 file+PNG write, got %d (ops=%v)", len(fileWrites), ops)
			}
			for _, op := range ops {
				if op == "clip_png" {
					t.Fatalf("expected file+PNG fast path only, but clipboardWritePNG was called: %v", ops)
				}
			}
			stagedPath := fileWrites[0]
			gotBytes, err := os.ReadFile(stagedPath)
			if err != nil {
				t.Fatalf("staged PNG unreadable: %v", err)
			}
			if !bytes.Equal(gotBytes, pngBytes) {
				t.Fatalf("staged PNG bytes mismatch")
			}
			info, err := os.Stat(stagedPath)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0o600 {
				t.Fatalf("staged PNG mode = %o, want 0600", info.Mode().Perm())
			}
			if _, err := os.Stat(staleMultimodal); !os.IsNotExist(err) {
				t.Fatalf("expected stale multimodal PNG to be pruned, stat err = %v", err)
			}
			if _, err := os.Stat(unrelatedDrop); err != nil {
				t.Fatalf("expected unrelated drop file to remain intact, stat err = %v", err)
			}
		})
	})

	t.Run("terminal falls back to clipboardWritePNG when staging fails", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			base := &multimodalFakeDesktop{
				fakeDesktop: fakeDesktop{
					app:    domain.ActiveAppContext{ProcessID: 42, BundleID: "dev.herdr.app"},
					access: domain.PermissionGranted,
					board: clipboardSnapshot{
						change: 1,
						items:  [][]clipboardFlavor{{{kind: plainTextType, data: []byte("ORIGINAL")}}},
					},
				},
			}
			desk := &fileImageFakeDesktop{multimodalFakeDesktop: base}
			b := &bridge{
				platform: func() (desktop, error) { return desk, nil },
				stageMultimodalPNG: func([]byte) (string, error) {
					return "", errors.New("disk full")
				},
			}
			img := domain.ImageAttachment{Seq: 1, Marker: "[img_1]", MIME: "image/png", Data: pngBytes}
			res, err := b.InjectMultimodal(context.Background(), domain.InjectionRequest{
				Target:           desk.app,
				Text:             "check [img_1]",
				ProtectClipboard: true,
			}, []domain.ImageAttachment{img})
			if err != nil || res.Status != domain.OutputInserted {
				t.Fatalf("expected OutputInserted fallback, got status=%v err=%v", res.Status, err)
			}

			time.Sleep(defaultTerminalImageRestoreWait)
			synctest.Wait()

			b.inject.Lock()
			fileWriteCount := len(desk.fileWrites)
			pngWriteCount := len(desk.pngWrites)
			b.inject.Unlock()

			if fileWriteCount != 0 {
				t.Fatalf("expected 0 file+PNG writes on staging failure, got %d", fileWriteCount)
			}
			if pngWriteCount != 1 {
				t.Fatalf("expected 1 fallback PNG write, got %d", pngWriteCount)
			}
		})
	})

	t.Run("non-terminal uses clipboardWritePNG only", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			base := &multimodalFakeDesktop{
				fakeDesktop: fakeDesktop{
					app:    domain.ActiveAppContext{ProcessID: 42, BundleID: "com.example.chat"},
					access: domain.PermissionGranted,
					board: clipboardSnapshot{
						change: 1,
						items:  [][]clipboardFlavor{{{kind: plainTextType, data: []byte("ORIGINAL")}}},
					},
				},
			}
			desk := &fileImageFakeDesktop{multimodalFakeDesktop: base}
			stageCalled := false
			b := &bridge{
				platform: func() (desktop, error) { return desk, nil },
				stageMultimodalPNG: func([]byte) (string, error) {
					stageCalled = true
					return "", errors.New("should not be called")
				},
			}
			img := domain.ImageAttachment{Seq: 1, Marker: "[img_1]", MIME: "image/png", Data: pngBytes}
			res, err := b.InjectMultimodal(context.Background(), domain.InjectionRequest{
				Target:           desk.app,
				Text:             "check [img_1]",
				ProtectClipboard: true,
			}, []domain.ImageAttachment{img})
			if err != nil || res.Status != domain.OutputInserted {
				t.Fatalf("expected OutputInserted, got status=%v err=%v", res.Status, err)
			}

			time.Sleep(defaultInterleavedRestoreWait)
			synctest.Wait()

			b.inject.Lock()
			fileWriteCount := len(desk.fileWrites)
			pngWriteCount := len(desk.pngWrites)
			b.inject.Unlock()

			if stageCalled || fileWriteCount != 0 {
				t.Fatalf("non-terminal should not stage or call clipboardWritePNGAndFile (stageCalled=%v fileWrites=%d)", stageCalled, fileWriteCount)
			}
			if pngWriteCount != 1 {
				t.Fatalf("expected 1 clipboardWritePNG call, got %d", pngWriteCount)
			}
		})
	})
}

func TestInjectMultimodalNonTerminalKeepsFastPasteWait(t *testing.T) {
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
		b := &bridge{platform: func() (desktop, error) { return desk, nil }}
		img1 := domain.ImageAttachment{Seq: 1, Marker: "[img_1]", MIME: "image/png", Data: testTinyPNG(t, color.RGBA{R: 255, A: 255})}
		img2 := domain.ImageAttachment{Seq: 2, Marker: "[img_2]", MIME: "image/png", Data: testTinyPNG(t, color.RGBA{B: 255, A: 255})}

		res, err := b.InjectMultimodal(context.Background(), domain.InjectionRequest{
			Target:           desk.app,
			Text:             "a [img_1] b\n\nc [img_2] d\n\ne",
			ProtectClipboard: true,
		}, []domain.ImageAttachment{img1, img2})
		if err != nil || res.Status != domain.OutputInserted {
			t.Fatalf("expected OutputInserted, got status=%v err=%v", res.Status, err)
		}

		time.Sleep(defaultInterleavedRestoreWait)
		synctest.Wait()

		b.inject.Lock()
		events := append([]timedOp(nil), desk.events...)
		b.inject.Unlock()

		var img1PasteAt, step2WriteAt, img2PasteAt, step3WriteAt time.Time
		pasteCount := 0
		for _, ev := range events {
			switch ev.op {
			case "paste":
				pasteCount++
				switch pasteCount {
				case 1:
					img1PasteAt = ev.at
				case 3:
					img2PasteAt = ev.at
				}
			case "clip_text: b\n\nc [img_2]":
				step2WriteAt = ev.at
			case "clip_text: d\n\ne":
				step3WriteAt = ev.at
			}
		}
		if gap1 := step2WriteAt.Sub(img1PasteAt); gap1 != defaultInterleavedPasteWait {
			t.Fatalf("non-terminal gap1 = %v, want %v", gap1, defaultInterleavedPasteWait)
		}
		if gap2 := step3WriteAt.Sub(img2PasteAt); gap2 != defaultInterleavedPasteWait {
			t.Fatalf("non-terminal gap2 = %v, want %v", gap2, defaultInterleavedPasteWait)
		}
	})
}
