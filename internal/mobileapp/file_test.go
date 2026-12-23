package mobileapp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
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
	v.click("相册")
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
