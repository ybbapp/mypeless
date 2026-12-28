package mobileapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

type batchFileSink struct {
	mu      sync.Mutex
	started chan string
	ended   chan string
	cancels chan string
	names   []string
	ids     []string
}

func newBatchFileSink() *batchFileSink {
	return &batchFileSink{
		started: make(chan string, 32),
		ended:   make(chan string, 32),
		cancels: make(chan string, 32),
	}
}

func (s *batchFileSink) BufferedAmount() uint64 { return 0 }
func (s *batchFileSink) Send([]byte) error      { return nil }
func (s *batchFileSink) SendText(raw string) error {
	var msg struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if json.Unmarshal([]byte(raw), &msg) != nil {
		return nil
	}
	s.mu.Lock()
	switch msg.Type {
	case "file-start":
		s.names = append(s.names, msg.Name)
		s.ids = append(s.ids, msg.ID)
		s.mu.Unlock()
		s.started <- msg.ID
	case "file-end":
		s.mu.Unlock()
		s.ended <- msg.ID
	case "file-cancel":
		s.mu.Unlock()
		s.cancels <- msg.ID
	default:
		s.mu.Unlock()
	}
	return nil
}

func writeSizedFile(t *testing.T, dir, name string, size int64) string {
	t.Helper()
	p := filepath.Join(dir, name)
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if size > 0 {
		if err := f.Truncate(size); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		if _, err := f.WriteAt([]byte{'x'}, 0); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func waitID(t *testing.T, ch <-chan string, label string) string {
	t.Helper()
	select {
	case id := <-ch:
		return id
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %s", label)
		return ""
	}
}

func newTestTransferHarness(t *testing.T) (*harness, *batchFileSink, chan func()) {
	t.Helper()
	v := render(t, nil)
	sink := newBatchFileSink()
	uiCh := make(chan func(), 64)
	st := v.remote.transferState()
	st.mu.Lock()
	st.channelFn = func() fileChannel { return sink }
	st.cleanupPicked = func() bool { return true }
	st.dispatchUI = func(fn func()) { uiCh <- fn }
	st.mu.Unlock()
	return v, sink, uiCh
}

func drainUI(t *testing.T, v *harness, uiCh chan func(), want int) {
	t.Helper()
	for range want {
		select {
		case fn := <-uiCh:
			fn()
			v.Frame()
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for UI update")
		}
	}
}

func TestMultiSelectBatchUploadSequentialAndProgress(t *testing.T) {
	v, sink, uiCh := newTestTransferHarness(t)
	a := v.remote
	dir := t.TempDir()
	files := []string{
		writeSizedFile(t, dir, "a.jpg", 1024),
		writeSizedFile(t, dir, "b.jpg", 2048),
		writeSizedFile(t, dir, "c.jpg", 4096),
	}

	st := a.transferState()
	st.mu.Lock()
	st.pickFn = func(context.Context, bool) ([]string, error) { return files, nil }
	st.mu.Unlock()

	// Initiate from voice mode via the single left attach button.
	v.click("传图或文件")
	v.click("照片")
	// Picker callback runs on UI thread and starts file 1/3.
	drainUI(t, v, uiCh, 1)

	for i, name := range []string{"a.jpg", "b.jpg", "c.jpg"} {
		wantPrefix := fmt.Sprintf("正在发送 (%d/3) %s…", i+1, name)
		if a.status != wantPrefix {
			t.Fatalf("step %d: expected status %q, got %q", i+1, wantPrefix, a.status)
		}
		v.bounds("取消发送文件")
		if !v.HasText(fmt.Sprintf("%d/3", i+1)) {
			t.Fatalf("step %d: expected progress badge %d/3, texts=%v", i+1, i+1, v.Texts())
		}
		id := waitID(t, sink.ended, fmt.Sprintf("file-end %d", i+1))
		a.receive(event{Type: "file-result", ID: id, OK: true})
		v.Frame()
	}

	if a.stopTransfer != nil {
		t.Fatal("expected transfer idle after all 3 files completed")
	}
	if a.status != "已发送 3 个文件到电脑" {
		t.Fatalf("unexpected completion status: %q", a.status)
	}
	// Verify all temp files cleaned up.
	deadline := time.Now().Add(2 * time.Second)
	for _, p := range files {
		for {
			if _, err := os.Stat(p); os.IsNotExist(err) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("temp file %s was not removed after batch completion", p)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func TestMultiSelectBatchTruncationOver9FilesAndTempCleanup(t *testing.T) {
	v, sink, uiCh := newTestTransferHarness(t)
	a := v.remote
	dir := t.TempDir()
	files := make([]string, 12)
	for i := range files {
		files[i] = writeSizedFile(t, dir, fmt.Sprintf("img_%02d.png", i+1), 512)
	}

	st := a.transferState()
	st.mu.Lock()
	st.pickFn = func(context.Context, bool) ([]string, error) { return files, nil }
	st.mu.Unlock()

	a.transfer(true)
	drainUI(t, v, uiCh, 1)

	// Files 10..12 must be truncated and their temp files immediately removed.
	for _, extra := range files[9:] {
		if _, err := os.Stat(extra); !os.IsNotExist(err) {
			t.Fatalf("expected truncated extra temp file %s removed immediately, err=%v", extra, err)
		}
	}
	if !strings.Contains(a.status, "单次最多 9 个，仅发送前 9 个") {
		t.Fatalf("expected truncation notice in status, got %q", a.status)
	}
	_, idx, total := a.transferProgress()
	if idx != 1 || total != 9 {
		t.Fatalf("expected progress 1/9, got %d/%d", idx, total)
	}

	// Complete all 9 files cleanly.
	for i := range 9 {
		id := waitID(t, sink.ended, fmt.Sprintf("file-end %d", i+1))
		a.receive(event{Type: "file-result", ID: id, OK: true})
		v.Frame()
	}
	if !strings.Contains(a.status, "已发送 9 个文件到电脑") || !strings.Contains(a.status, "单次最多 9 个，仅发送前 9 个") {
		t.Fatalf("unexpected truncated completion status: %q", a.status)
	}
}

func TestBatchPerFile25MiBAndCumulative100MiBCap(t *testing.T) {
	v, sink, uiCh := newTestTransferHarness(t)
	a := v.remote
	dir := t.TempDir()

	// 1. Single oversized (>25 MiB) file rejected cleanly & temp file removed.
	tooBig := writeSizedFile(t, dir, "huge.bin", maxDropFileBytes+1)
	st := a.transferState()
	st.mu.Lock()
	st.pickFn = func(context.Context, bool) ([]string, error) { return []string{tooBig}, nil }
	st.mu.Unlock()

	a.transfer(false)
	drainUI(t, v, uiCh, 1)
	if a.stopTransfer != nil {
		t.Fatal("oversized single file must not start transfer")
	}
	if a.status != errFileSize.Error() {
		t.Fatalf("expected errFileSize status, got %q", a.status)
	}
	if _, err := os.Stat(tooBig); !os.IsNotExist(err) {
		t.Fatalf("expected oversized temp file removed, err=%v", err)
	}

	// 2. Cumulative >100 MiB cap: five 22 MiB files (110 MiB total) -> first 4 accepted (88 MiB), 5th skipped & removed.
	var five []string
	for i := range 5 {
		five = append(five, writeSizedFile(t, dir, fmt.Sprintf("chunk_%d.bin", i+1), 22<<20))
	}
	st.mu.Lock()
	st.pickFn = func(context.Context, bool) ([]string, error) { return five, nil }
	st.mu.Unlock()

	a.transfer(false)
	drainUI(t, v, uiCh, 1)

	if _, err := os.Stat(five[4]); !os.IsNotExist(err) {
		t.Fatalf("expected 5th file exceeding 100 MiB cumulative cap to be removed, err=%v", err)
	}
	_, idx, total := a.transferProgress()
	if idx != 1 || total != 4 {
		t.Fatalf("expected 4 accepted files (88 MiB <= 100 MiB), got %d/%d", idx, total)
	}
	if !strings.Contains(a.status, "100 MiB") {
		t.Fatalf("expected 100 MiB cap notice in status, got %q", a.status)
	}

	// Cancel to clean up remaining 4 files cleanly.
	a.cancelAllTransfers()
	v.Frame()
	for _, p := range five[:4] {
		deadline := time.Now().Add(2 * time.Second)
		for {
			if _, err := os.Stat(p); os.IsNotExist(err) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("expected temp file %s removed on cancel", p)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	_ = sink
}

func TestMidBatchCancelAbortsActiveAndPurgesQueueAndTempFiles(t *testing.T) {
	v, sink, uiCh := newTestTransferHarness(t)
	a := v.remote
	dir := t.TempDir()
	files := []string{
		writeSizedFile(t, dir, "f1.jpg", 1024),
		writeSizedFile(t, dir, "f2.jpg", 1024),
		writeSizedFile(t, dir, "f3.jpg", 1024),
		writeSizedFile(t, dir, "f4.jpg", 1024),
	}

	st := a.transferState()
	st.mu.Lock()
	st.pickFn = func(context.Context, bool) ([]string, error) { return files, nil }
	st.mu.Unlock()

	a.transfer(true)
	drainUI(t, v, uiCh, 1)

	// Finish file 1 -> advances to file 2/4.
	id1 := waitID(t, sink.ended, "file 1 end")
	a.receive(event{Type: "file-result", ID: id1, OK: true})
	v.Frame()

	_ = waitID(t, sink.started, "file 2 start")
	if !strings.Contains(a.status, "(2/4)") {
		t.Fatalf("expected progress (2/4), got %q", a.status)
	}

	// Click 取消发送文件 mid-batch.
	v.click("取消发送文件")
	if a.stopTransfer != nil || len(a.dropQueue) != 0 {
		t.Fatalf("expected active transfer stopped and queue purged: stop=%v queue=%d", a.stopTransfer != nil, len(a.dropQueue))
	}

	// Queued files f3 and f4 must be removed immediately; f2 removed once goroutine exits.
	for _, p := range files {
		deadline := time.Now().Add(2 * time.Second)
		for {
			if _, err := os.Stat(p); os.IsNotExist(err) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("temp file %s leaked after mid-batch cancel", p)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func TestTransferFromKeyboardModePreservesComposerMode(t *testing.T) {
	v, sink, uiCh := newTestTransferHarness(t)
	a := v.remote
	dir := t.TempDir()
	p := writeSizedFile(t, dir, "note.txt", 128)

	st := a.transferState()
	st.mu.Lock()
	st.pickFn = func(context.Context, bool) ([]string, error) { return []string{p}, nil }
	st.mu.Unlock()

	v.click("展开键盘")
	if a.composerModeValue() != "keyboard" {
		t.Fatalf("expected keyboard mode, got %s", a.composerModeValue())
	}
	v.click("传图或文件")
	v.click("文件")
	if a.composerModeValue() != "keyboard" {
		t.Fatalf("transfer(false) from keyboard mode must NOT force-exit keyboard mode: got %s", a.composerModeValue())
	}
	drainUI(t, v, uiCh, 1)
	if a.composerModeValue() != "keyboard" {
		t.Fatalf("expected keyboard mode preserved during batch upload: got %s", a.composerModeValue())
	}
	id := waitID(t, sink.ended, "note.txt end")
	a.receive(event{Type: "file-result", ID: id, OK: true})
	v.Frame()
	if a.composerModeValue() != "keyboard" {
		t.Fatalf("expected keyboard mode preserved after transfer completion: got %s", a.composerModeValue())
	}
}

func TestValidateBatchEntriesDistinguishesMissingDirAndOversized(t *testing.T) {
	dir := t.TempDir()

	// 1. Missing/unreadable path must not report the misleading 25 MiB error.
	_, _, _, errMsg := validateBatchEntries([]droppedEntry{{Path: filepath.Join(dir, "missing.jpg")}})
	if errMsg != errFileUnreadable.Error() {
		t.Fatalf("expected %q for missing file, got %q", errFileUnreadable.Error(), errMsg)
	}

	// 2. Plain directory must report directory error (and be cleaned up when temp-owned).
	plainDir := filepath.Join(dir, "folder")
	if err := os.MkdirAll(plainDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeSizedFile(t, plainDir, "nested.txt", 32)
	_, _, _, errMsg = validateBatchEntries([]droppedEntry{{Path: plainDir, TempOwned: true}})
	if errMsg != errFileIsDir.Error() {
		t.Fatalf("expected %q for plain directory, got %q", errFileIsDir.Error(), errMsg)
	}
	if _, err := os.Stat(plainDir); !os.IsNotExist(err) {
		t.Fatalf("expected temp-owned directory to be cleaned up, err=%v", err)
	}

	// 3. Empty file still reports errFileSize.
	empty := writeSizedFile(t, dir, "empty.jpg", 0)
	_, _, _, errMsg = validateBatchEntries([]droppedEntry{{Path: empty, TempOwned: true}})
	if errMsg != errFileSize.Error() {
		t.Fatalf("expected %q for empty file, got %q", errFileSize.Error(), errMsg)
	}
}

func TestValidateBatchEntriesExtractsLivePhotoBundleImage(t *testing.T) {
	dir := t.TempDir()
	pvt := filepath.Join(dir, "0-IMG_1234.pvt")
	if err := os.MkdirAll(pvt, 0o755); err != nil {
		t.Fatal(err)
	}
	writeSizedFile(t, pvt, "IMG_1234.mov", 4096)
	still := writeSizedFile(t, pvt, "IMG_1234.heic", 2048)

	accepted, totalBytes, notice, emptyErr := validateBatchEntries([]droppedEntry{{
		Path:      pvt,
		Name:      "0-IMG_1234.pvt",
		TempOwned: true,
	}})
	if emptyErr != "" || notice != "" {
		t.Fatalf("unexpected error=%q notice=%q", emptyErr, notice)
	}
	if len(accepted) != 1 || accepted[0].Path != still || accepted[0].Name != "IMG_1234.heic" || totalBytes != 2048 {
		t.Fatalf("expected extracted still image %s (2048 bytes), got %+v total=%d", still, accepted, totalBytes)
	}
	removeIfTemp(accepted[0])
	if _, err := os.Stat(pvt); !os.IsNotExist(err) {
		t.Fatalf("expected entire temp-owned .pvt bundle cleaned up, err=%v", err)
	}
}

func TestPickPhotosPayloadErrorsAndFallback(t *testing.T) {
	if !pickPhotosSupported("ios") || !pickPhotosSupported("android") {
		t.Fatal("expected pickPhotos supported on both ios and android")
	}
	if pickPhotosSupported("darwin") || pickPhotosSupported("windows") {
		t.Fatal("expected pickPhotos unsupported on desktop platforms")
	}

	zhPayload := buildPickPhotosPayload(domain.LanguageChinese)
	if zhPayload["limit"] != maxBatchFiles || zhPayload["allowCamera"] != true ||
		zhPayload["cameraTitle"] != "拍照" || zhPayload["libraryTitle"] != "从相册选取" || zhPayload["cancelTitle"] != "取消" {
		t.Fatalf("unexpected zh pickPhotos payload: %+v", zhPayload)
	}
	enPayload := buildPickPhotosPayload(domain.LanguageEnglish)
	if enPayload["limit"] != maxBatchFiles || enPayload["allowCamera"] != true ||
		enPayload["cameraTitle"] != "Take Photo" || enPayload["libraryTitle"] != "Choose from Library" || enPayload["cancelTitle"] != "Cancel" {
		t.Fatalf("unexpected en pickPhotos payload: %+v", enPayload)
	}

	if got := pickPhotosErrorMessage(domain.LanguageChinese, errors.New("plugin: NoCamera")); got != i18n.T(domain.LanguageChinese, "mobile.file.noCamera") {
		t.Fatalf("unexpected zh NoCamera message: %q", got)
	}
	if got := pickPhotosErrorMessage(domain.LanguageEnglish, errors.New("plugin: NoCamera")); got != i18n.T(domain.LanguageEnglish, "mobile.file.noCamera") {
		t.Fatalf("unexpected en NoCamera message: %q", got)
	}
	if got := pickPhotosErrorMessage(domain.LanguageChinese, errors.New("plugin: CameraDenied")); got != i18n.T(domain.LanguageChinese, "mobile.file.cameraDenied") {
		t.Fatalf("unexpected zh CameraDenied message: %q", got)
	}
	if got := pickPhotosErrorMessage(domain.LanguageEnglish, errors.New("plugin: CameraDenied")); got != i18n.T(domain.LanguageEnglish, "mobile.file.cameraDenied") {
		t.Fatalf("unexpected en CameraDenied message: %q", got)
	}

	// Verify NoMethod fallback triggers imagepicker path cleanly on both iOS and Android.
	origCall, origFallback := callPickPhotosFn, fallbackPickImagesFn
	defer func() {
		callPickPhotosFn = origCall
		fallbackPickImagesFn = origFallback
	}()
	for _, goos := range []string{"ios", "android"} {
		callCount := 0
		fallbackCalled := false
		callPickPhotosFn = func(_ context.Context, payload map[string]any, _ any) error {
			callCount++
			if payload["allowCamera"] != true || payload["limit"] != maxBatchFiles {
				t.Fatalf("%s: unexpected pickPhotos payload: %+v", goos, payload)
			}
			return errors.New("NoMethod: pickPhotos")
		}
		fallbackPickImagesFn = func(_ context.Context, limit int) ([]string, error) {
			fallbackCalled = true
			if limit != maxBatchFiles {
				t.Fatalf("%s: expected fallback limit %d, got %d", goos, maxBatchFiles, limit)
			}
			return []string{"/tmp/fallback.jpg"}, nil
		}
		paths, err := pickFilesForPlatform(context.Background(), true, domain.LanguageChinese, goos)
		if err != nil || len(paths) != 1 || paths[0] != "/tmp/fallback.jpg" {
			t.Fatalf("%s: unexpected fallback result: paths=%v err=%v", goos, paths, err)
		}
		if callCount != 1 || !fallbackCalled {
			t.Fatalf("%s: expected pickPhotos called once and fallback invoked, callCount=%d fallback=%v", goos, callCount, fallbackCalled)
		}
	}

	// Verify real error (e.g. CameraDenied) is returned without silently falling back.
	fallbackCalled := false
	callPickPhotosFn = func(context.Context, map[string]any, any) error {
		return errors.New("CameraDenied")
	}
	fallbackPickImagesFn = func(context.Context, int) ([]string, error) {
		fallbackCalled = true
		return nil, nil
	}
	if _, err := pickFilesForPlatform(context.Background(), true, domain.LanguageEnglish, "android"); err == nil || !strings.Contains(err.Error(), "CameraDenied") {
		t.Fatalf("expected CameraDenied propagated, got %v", err)
	}
	if fallbackCalled {
		t.Fatal("CameraDenied must not fall back to imagepicker")
	}
}

func TestFileResultAttachedVisualFeedback(t *testing.T) {
	wantSingle := i18n.T(domain.LanguageChinese, "mobile.file.attachedToDictation")

	t.Run("single_attached", func(t *testing.T) {
		v, sink, uiCh := newTestTransferHarness(t)
		a := v.remote
		a.uiLang = domain.LanguageChinese
		one := writeSizedFile(t, t.TempDir(), "snap.jpg", 1024)
		st := a.transferState()
		st.mu.Lock()
		st.pickFn = func(context.Context, bool) ([]string, error) { return []string{one}, nil }
		st.mu.Unlock()

		a.transfer(true)
		drainUI(t, v, uiCh, 1)
		id := waitID(t, sink.ended, "single visual end")
		v.message(fmt.Sprintf(`{"type":"file-result","id":%q,"ok":true,"attachedVisual":true}`, id))
		if a.status != wantSingle {
			t.Fatalf("expected single visual status %q, got %q", wantSingle, a.status)
		}
	})

	t.Run("batch_partial_attached", func(t *testing.T) {
		v, sink, uiCh := newTestTransferHarness(t)
		a := v.remote
		a.uiLang = domain.LanguageChinese
		dir := t.TempDir()
		two := []string{
			writeSizedFile(t, dir, "p1.jpg", 1024),
			writeSizedFile(t, dir, "p2.jpg", 1024),
		}
		st := a.transferState()
		st.mu.Lock()
		st.pickFn = func(context.Context, bool) ([]string, error) { return two, nil }
		st.mu.Unlock()

		a.transfer(true)
		drainUI(t, v, uiCh, 1)
		id1 := waitID(t, sink.ended, "batch 1 end")
		v.message(fmt.Sprintf(`{"type":"file-result","id":%q,"ok":true,"attachedVisual":true}`, id1))
		id2 := waitID(t, sink.ended, "batch 2 end")
		v.message(fmt.Sprintf(`{"type":"file-result","id":%q,"ok":true,"attachedVisual":false}`, id2))
		if !strings.Contains(a.status, "已发送 2 个文件到电脑") || !strings.Contains(a.status, "1 个"+wantSingle) {
			t.Fatalf("unexpected partial visual batch status: %q", a.status)
		}
	})

	t.Run("batch_all_attached", func(t *testing.T) {
		v, sink, uiCh := newTestTransferHarness(t)
		a := v.remote
		a.uiLang = domain.LanguageChinese
		dir := t.TempDir()
		all := []string{
			writeSizedFile(t, dir, "q1.jpg", 1024),
			writeSizedFile(t, dir, "q2.jpg", 1024),
		}
		st := a.transferState()
		st.mu.Lock()
		st.pickFn = func(context.Context, bool) ([]string, error) { return all, nil }
		st.mu.Unlock()

		a.transfer(true)
		drainUI(t, v, uiCh, 1)
		id1 := waitID(t, sink.ended, "full batch 1 end")
		v.message(fmt.Sprintf(`{"type":"file-result","id":%q,"ok":true,"attachedVisual":true}`, id1))
		id2 := waitID(t, sink.ended, "full batch 2 end")
		v.message(fmt.Sprintf(`{"type":"file-result","id":%q,"ok":true,"attachedVisual":true}`, id2))
		if !strings.Contains(a.status, "已发送 2 个文件到电脑") || !strings.Contains(a.status, wantSingle) {
			t.Fatalf("unexpected full visual batch status: %q", a.status)
		}
	})
}

func TestPickingAttachmentProtectsHideFromClosingScreen(t *testing.T) {
	v := render(t, nil)
	a := v.remote
	a.desktop.open = true
	a.desktop.state.Active = true
	a.desktop.state.Available = true
	a.desktop.state.Permission = true

	// While camera/picker is active, handleHide must NOT collapse the desktop screen.
	a.setPickingAttachment(true)
	a.handleHide()
	if !a.desktop.open {
		t.Fatal("handleHide closed remote desktop screen while pickingAttachment=true")
	}

	// Once picking completes, handleHide behaves normally and hides the screen.
	a.setPickingAttachment(false)
	a.handleHide()
	if a.desktop.open {
		t.Fatal("handleHide should close remote desktop screen when pickingAttachment=false")
	}
}
