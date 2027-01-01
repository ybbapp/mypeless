package phonemic

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
)

func TestSanitizeDropFilename(t *testing.T) {
	cases := []struct {
		name, mime, want string
	}{
		{"../../etc/passwd", "text/plain", "passwd.txt"},
		{"", "image/png", "screenshot.png"},
		{"IMG_001", "image/heic", "IMG_001.heic"},
		{"report.pdf", "application/pdf", "report.pdf"},
		{"..hidden.png", "image/png", "hidden.png"},
		{"a\x00b/c:d.png", "image/png", "cd.png"},
		{"", "", "dropped-file"},
	}
	for _, tc := range cases {
		if got := sanitizeDropFilename(tc.name, tc.mime); got != tc.want {
			t.Errorf("sanitizeDropFilename(%q, %q) = %q, want %q", tc.name, tc.mime, got, tc.want)
		}
	}
}

func TestFileDropTransferAndPaste(t *testing.T) {
	dropDir := t.TempDir()
	loop := newLoopbackWithKeepalive(t, 25*time.Second, WithDropDir(dropDir))
	desk := &fakeRemote{calls: make(chan string, 16), resume: make(chan struct{})}
	loop.svc.SetRemote(desk, nil)
	loop.svc.SetRemoteState(true, true)

	sender := newSender(t)
	fileCh, err := sender.pc.CreateDataChannel("file", nil)
	if err != nil {
		t.Fatal(err)
	}
	fileOpen := make(chan struct{})
	results := make(chan fileResultMessage, 8)
	fileCh.OnOpen(func() { close(fileOpen) })
	fileCh.OnMessage(func(msg webrtc.DataChannelMessage) {
		if !msg.IsString {
			return
		}
		var res fileResultMessage
		if json.Unmarshal(msg.Data, &res) == nil && res.Type == "file-result" {
			results <- res
		}
	})

	loop.send(t, signalMessage{Type: "ready"})
	loop.negotiate(t, sender)
	waitState(t, loop.ctx, loop.svc, func(s domain.PhoneMicState) bool { return s.Connected && s.Control })
	select {
	case <-fileOpen:
	case <-loop.ctx.Done():
		t.Fatal("file channel did not open")
	}

	payload := bytes.Repeat([]byte("PNGDATA-12345678"), 2500) // 40 KB (> 16 KB chunk)
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	startJSON, _ := json.Marshal(fileControlMessage{
		Type:   "file-start",
		ID:     "tx-1",
		Name:   "../shot.png",
		MIME:   "image/png",
		Size:   int64(len(payload)),
		SHA256: hexSum,
	})
	if err := fileCh.SendText(string(startJSON)); err != nil {
		t.Fatal(err)
	}
	for off := 0; off < len(payload); off += 16384 {
		end := min(off+16384, len(payload))
		if err := fileCh.Send(payload[off:end]); err != nil {
			t.Fatal(err)
		}
	}
	endJSON, _ := json.Marshal(fileControlMessage{Type: "file-end", ID: "tx-1"})
	if err := fileCh.SendText(string(endJSON)); err != nil {
		t.Fatal(err)
	}

	res := receive(t, loop.ctx, results)
	if !res.OK || res.ID != "tx-1" || res.Name != "shot.png" {
		t.Fatalf("unexpected file result: %+v", res)
	}
	call := receive(t, loop.ctx, desk.calls)
	if !strings.HasPrefix(call, "paste-file ") || !strings.HasSuffix(call, " image/png") {
		t.Fatalf("unexpected PasteFile call: %q", call)
	}
	stagedPath := strings.TrimSuffix(strings.TrimPrefix(call, "paste-file "), " image/png")
	if !strings.HasPrefix(stagedPath, dropDir+string(filepath.Separator)) || !strings.HasSuffix(stagedPath, "-shot.png") {
		t.Fatalf("unexpected staged path: %q", stagedPath)
	}
	gotBytes, err := os.ReadFile(stagedPath)
	if err != nil || !bytes.Equal(gotBytes, payload) {
		t.Fatalf("staged file mismatch: err=%v len=%d", err, len(gotBytes))
	}

	// Bad checksum must fail and leave no file behind.
	badStart, _ := json.Marshal(fileControlMessage{
		Type:   "file-start",
		ID:     "tx-bad",
		Name:   "bad.bin",
		MIME:   "application/octet-stream",
		Size:   4,
		SHA256: strings.Repeat("0", 64),
	})
	_ = fileCh.SendText(string(badStart))
	_ = fileCh.Send([]byte("abcd"))
	badEnd, _ := json.Marshal(fileControlMessage{Type: "file-end", ID: "tx-bad"})
	_ = fileCh.SendText(string(badEnd))
	badRes := receive(t, loop.ctx, results)
	if badRes.OK || badRes.Error != "checksum_mismatch" {
		t.Fatalf("expected checksum_mismatch, got %+v", badRes)
	}

	// Disabled remote must reject transfers immediately.
	loop.svc.SetRemoteState(false, true)
	disStart, _ := json.Marshal(fileControlMessage{
		Type: "file-start",
		ID:   "tx-dis",
		Name: "doc.pdf",
		MIME: "application/pdf",
		Size: 10,
	})
	_ = fileCh.SendText(string(disStart))
	disRes := receive(t, loop.ctx, results)
	if disRes.OK || disRes.Error != "remote_disabled" {
		t.Fatalf("expected remote_disabled, got %+v", disRes)
	}
}

func TestFileDropIncomingImageHandler(t *testing.T) {
	dropDir := t.TempDir()
	loop := newLoopbackWithKeepalive(t, 25*time.Second, WithDropDir(dropDir))
	desk := &fakeRemote{calls: make(chan string, 16), resume: make(chan struct{})}
	focus := &focusRecorder{fakeRemote: desk, inputs: make(chan string, 4)}
	loop.svc.SetRemote(focus, nil)
	loop.svc.SetRemoteState(true, true)

	sender := newSender(t)
	fileCh, err := sender.pc.CreateDataChannel("file", nil)
	if err != nil {
		t.Fatal(err)
	}
	fileOpen := make(chan struct{})
	results := make(chan fileResultMessage, 8)
	fileCh.OnOpen(func() { close(fileOpen) })
	fileCh.OnMessage(func(msg webrtc.DataChannelMessage) {
		if !msg.IsString {
			return
		}
		var res fileResultMessage
		if json.Unmarshal(msg.Data, &res) == nil && res.Type == "file-result" {
			results <- res
		}
	})

	loop.send(t, signalMessage{Type: "ready"})
	loop.negotiate(t, sender)
	waitState(t, loop.ctx, loop.svc, func(s domain.PhoneMicState) bool { return s.Connected && s.Control })
	select {
	case <-fileOpen:
	case <-loop.ctx.Done():
		t.Fatal("file channel did not open")
	}

	sendFile := func(id, name, mime string, data []byte) fileResultMessage {
		start := fileControlMessage{
			Type: "file-start", ID: id, Name: name, MIME: mime, Size: int64(len(data)),
		}
		if id == "focus" {
			start.Purpose = "focus"
			start.BatchID = testShareBatch
			start.Count = 1
			sum := sha256.Sum256(data)
			start.SHA256 = hex.EncodeToString(sum[:])
		}
		startJSON, _ := json.Marshal(start)
		if err := fileCh.SendText(string(startJSON)); err != nil {
			t.Fatal(err)
		}
		if err := fileCh.Send(data); err != nil {
			t.Fatal(err)
		}
		endJSON, _ := json.Marshal(fileControlMessage{Type: "file-end", ID: id})
		if err := fileCh.SendText(string(endJSON)); err != nil {
			t.Fatal(err)
		}
		return receive(t, loop.ctx, results)
	}

	var handlerCalls atomic.Int32
	var gotAttached atomic.Bool
	var handlerErr atomic.Bool
	var capturedPath atomic.Value
	loop.svc.SetIncomingImageHandler(func(_ context.Context, path, _ string) (bool, error) {
		handlerCalls.Add(1)
		capturedPath.Store(path)
		if handlerErr.Load() {
			return false, errors.New("boom")
		}
		return gotAttached.Load(), nil
	})

	// 1. Recording active: handler consumes image -> attachedVisual: true, PasteFile skipped, staged file removed.
	gotAttached.Store(true)
	strict := sendFile("focus", "camera.jpg", "image/jpeg", []byte("FAKEJPEG"))
	if !strict.OK || strict.AttachedVisual || handlerCalls.Load() != 0 || !strings.HasSuffix(receive(t, loop.ctx, focus.inputs), "camera.jpg") {
		t.Fatal(strict, handlerCalls.Load())
	}
	res := sendFile("img-1", "camera.jpg", "image/jpeg", []byte("FAKEJPEG"))
	if !res.OK || !res.AttachedVisual {
		t.Fatalf("expected attachedVisual=true result, got %+v", res)
	}
	if handlerCalls.Load() != 1 {
		t.Fatalf("expected 1 handler call, got %d", handlerCalls.Load())
	}
	select {
	case c := <-desk.calls:
		t.Fatalf("PasteFile must be skipped when handler attaches image, got %q", c)
	default:
	}
	if p, _ := capturedPath.Load().(string); p != "" {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("expected consumed staged image removed, path=%q err=%v", p, err)
		}
	}

	// 2. Idle / not recording: handler returns (false, nil) -> falls back to PasteFile.
	gotAttached.Store(false)
	res = sendFile("img-2", "photo.jpg", "application/octet-stream", []byte("FAKEJPEG2"))
	if !res.OK || res.AttachedVisual {
		t.Fatalf("expected fallback result with attachedVisual=false, got %+v", res)
	}
	if handlerCalls.Load() != 2 {
		t.Fatalf("expected handler called for .jpg extension even with generic mime, got %d", handlerCalls.Load())
	}
	call := receive(t, loop.ctx, desk.calls)
	if !strings.HasPrefix(call, "paste-file ") {
		t.Fatalf("expected PasteFile fallback, got %q", call)
	}

	// 3. Handler error -> safely falls back to PasteFile.
	handlerErr.Store(true)
	res = sendFile("img-3", "err.png", "image/png", []byte("FAKEPNG"))
	if !res.OK || res.AttachedVisual {
		t.Fatalf("expected error fallback result with attachedVisual=false, got %+v", res)
	}
	call = receive(t, loop.ctx, desk.calls)
	if !strings.HasPrefix(call, "paste-file ") {
		t.Fatalf("expected PasteFile fallback on handler error, got %q", call)
	}

	// 4. Non-image file must NOT call incomingImageHandler.
	handlerErr.Store(false)
	gotAttached.Store(true)
	before := handlerCalls.Load()
	res = sendFile("doc-1", "report.pdf", "application/pdf", []byte("%PDF-1.4"))
	if !res.OK || res.AttachedVisual {
		t.Fatalf("expected normal pdf paste result, got %+v", res)
	}
	if handlerCalls.Load() != before {
		t.Fatalf("non-image file must not invoke incomingImageHandler: before=%d after=%d", before, handlerCalls.Load())
	}
	call = receive(t, loop.ctx, desk.calls)
	if !strings.HasPrefix(call, "paste-file ") || !strings.HasSuffix(call, " application/pdf") {
		t.Fatalf("expected pdf PasteFile call, got %q", call)
	}
}
