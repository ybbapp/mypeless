package phonemic

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
)

type stubRemoteDesktop struct{}

func (stubRemoteDesktop) MoveMouse(context.Context, float64, float64) error { return nil }
func (stubRemoteDesktop) ScrollWheel(context.Context, float64, float64) error {
	return nil
}
func (stubRemoteDesktop) MouseClick(context.Context, domain.RemoteMouseButton, int) error {
	return nil
}
func (stubRemoteDesktop) MouseDown(context.Context, domain.RemoteMouseButton) error { return nil }
func (stubRemoteDesktop) MouseUp(context.Context, domain.RemoteMouseButton) error   { return nil }
func (stubRemoteDesktop) ReleaseMouseButtons(context.Context) error                 { return nil }
func (stubRemoteDesktop) PressKey(context.Context, string, []domain.RemoteModifier) error {
	return nil
}
func (stubRemoteDesktop) TypeRemoteText(context.Context, string) error    { return nil }
func (stubRemoteDesktop) PasteFile(context.Context, string, string) error { return nil }
func (stubRemoteDesktop) SendMediaKey(context.Context, domain.RemoteMediaAction) error {
	return nil
}
func (stubRemoteDesktop) ListRunningApps(context.Context) ([]domain.RemoteAppInfo, error) {
	return nil, nil
}
func (stubRemoteDesktop) ActivateApp(context.Context, int, string) error { return nil }

type fakeMirrorDesktop struct {
	stubRemoteDesktop
	mu         sync.Mutex
	snap       domain.InputMirrorSnapshot
	readErr    error
	writeErr   error
	readCount  int
	writeCount int
	lastEdit   domain.InputMirrorEdit
	// optional hook to simulate laggy readback after write
	afterWrite func(edit domain.InputMirrorEdit) domain.InputMirrorSnapshot
}

func (f *fakeMirrorDesktop) ReadFocusedInput(context.Context) (domain.InputMirrorSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readCount++
	if f.readErr != nil {
		return domain.InputMirrorSnapshot{}, f.readErr
	}
	return f.snap, nil
}

func (f *fakeMirrorDesktop) WriteFocusedInput(_ context.Context, edit domain.InputMirrorEdit) (domain.InputMirrorSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writeCount++
	f.lastEdit = edit
	if f.writeErr != nil {
		return domain.InputMirrorSnapshot{}, f.writeErr
	}
	if f.snap.Secure {
		return domain.InputMirrorSnapshot{}, errors.Join(domain.ErrSecureField, domain.ErrInvalidConfig)
	}
	if !f.snap.Active {
		return domain.InputMirrorSnapshot{}, domain.ErrInvalidConfig
	}
	if !f.snap.Editable {
		return domain.InputMirrorSnapshot{}, domain.ErrInputMirrorReadOnly
	}
	if f.afterWrite != nil {
		return f.afterWrite(edit), nil
	}
	f.snap.Text = edit.Text
	f.snap.SelStart = edit.SelStart
	f.snap.SelEnd = edit.SelEnd
	return f.snap, nil
}

func (f *fakeMirrorDesktop) setSnap(s domain.InputMirrorSnapshot) {
	f.mu.Lock()
	f.snap = s
	f.mu.Unlock()
}

func (f *fakeMirrorDesktop) reads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.readCount
}

func decodeMirrorMessage(t *testing.T, raw string) (inputMirrorStateMessage, map[string]any) {
	t.Helper()
	var msg inputMirrorStateMessage
	if err := json.Unmarshal([]byte(raw), &msg); err != nil {
		t.Fatalf("unmarshal inputMirrorStateMessage %q: %v", raw, err)
	}
	var generic map[string]any
	if err := json.Unmarshal([]byte(raw), &generic); err != nil {
		t.Fatalf("unmarshal generic map %q: %v", raw, err)
	}
	return msg, generic
}

func waitForMsg(t *testing.T, ch <-chan string, timeout time.Duration) string {
	t.Helper()
	select {
	case msg := <-ch:
		return msg
	case <-time.After(timeout):
		t.Fatalf("timed out after %v waiting for input-mirror-state message", timeout)
		return ""
	}
}

func TestInputMirrorNoDuplicatePushAndRevisionIncrements(t *testing.T) {
	desk := &fakeMirrorDesktop{
		snap: domain.InputMirrorSnapshot{
			Active:   true,
			Editable: true,
			Text:     "hello",
			SelStart: 5,
			SelEnd:   5,
			AppName:  "Notes",
			BundleID: "com.apple.Notes",
			Role:     "AXTextArea",
		},
	}

	c := &inputMirrorCoordinator{pollInterval: 10 * time.Millisecond}
	c.SetBackend(stubRemoteDesktop{})
	if c.Available(true, true) {
		t.Fatal("Available should be false for desktop without RemoteInputMirrorController")
	}
	c.SetBackend(desk)
	if !c.Available(true, true) {
		t.Fatal("Available should be true for desktop implementing RemoteInputMirrorController")
	}

	sent := make(chan string, 16)
	c.Start(context.Background(), func(payload string) error {
		sent <- payload
		return nil
	})
	defer c.Stop()

	// Initial active snapshot pushed immediately with rev=1.
	raw1 := waitForMsg(t, sent, time.Second)
	msg1, wire1 := decodeMirrorMessage(t, raw1)
	if msg1.Type != "input-mirror-state" || wire1["type"] != "input-mirror-state" {
		t.Fatalf("unexpected message type: %+v", wire1)
	}
	if msg1.Revision != 1 || msg1.Text != "hello" || msg1.SelStart != 5 || msg1.SelEnd != 5 {
		t.Fatalf("msg1 = %+v, want rev=1 text=hello sel=(5,5)", msg1)
	}

	// Wait through several polls with no changes; must not push duplicates.
	time.Sleep(60 * time.Millisecond)
	if desk.reads() < 3 {
		t.Fatalf("expected at least 3 polls, got %d", desk.reads())
	}
	select {
	case extra := <-sent:
		t.Fatalf("unexpected duplicate push when unchanged: %s", extra)
	default:
	}

	// Change selection only -> rev=2.
	desk.setSnap(domain.InputMirrorSnapshot{
		Active:   true,
		Editable: true,
		Text:     "hello",
		SelStart: 0,
		SelEnd:   5,
		AppName:  "Notes",
		BundleID: "com.apple.Notes",
		Role:     "AXTextArea",
	})
	raw2 := waitForMsg(t, sent, time.Second)
	msg2, _ := decodeMirrorMessage(t, raw2)
	if msg2.Revision != 2 || msg2.SelStart != 0 || msg2.SelEnd != 5 {
		t.Fatalf("msg2 = %+v, want rev=2 sel=(0,5)", msg2)
	}

	// Change text -> rev=3.
	desk.setSnap(domain.InputMirrorSnapshot{
		Active:   true,
		Editable: true,
		Text:     "hello 世界",
		SelStart: 8,
		SelEnd:   8,
		AppName:  "Notes",
		BundleID: "com.apple.Notes",
		Role:     "AXTextArea",
	})
	raw3 := waitForMsg(t, sent, time.Second)
	msg3, _ := decodeMirrorMessage(t, raw3)
	if msg3.Revision != 3 || msg3.Text != "hello 世界" {
		t.Fatalf("msg3 = %+v, want rev=3 text='hello 世界'", msg3)
	}

	// ForceSync pushes immediately even with no change (preserving rev=3).
	if err := c.ForceSync(); err != nil {
		t.Fatalf("ForceSync error: %v", err)
	}
	raw4 := waitForMsg(t, sent, time.Second)
	msg4, _ := decodeMirrorMessage(t, raw4)
	if msg4.Revision != 3 || msg4.Text != "hello 世界" {
		t.Fatalf("ForceSync msg = %+v, want rev=3 text='hello 世界'", msg4)
	}

	// Blur focus -> active=false pushed with rev=4.
	desk.setSnap(domain.InputMirrorSnapshot{Active: false})
	raw5 := waitForMsg(t, sent, time.Second)
	msg5, _ := decodeMirrorMessage(t, raw5)
	if msg5.Revision != 4 || msg5.Active {
		t.Fatalf("blur msg = %+v, want rev=4 active=false", msg5)
	}
}

func TestInputMirrorApplyEditAndEchoSuppression(t *testing.T) {
	var clockMu sync.Mutex
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	desk := &fakeMirrorDesktop{
		snap: domain.InputMirrorSnapshot{
			Active:   true,
			Editable: true,
			Text:     "he",
			SelStart: 2,
			SelEnd:   2,
			BundleID: "com.apple.Notes",
			Role:     "AXTextArea",
		},
		// Simulate an app that returns the written state on WriteFocusedInput
		// while ReadFocusedInput briefly lags behind with old text "he".
		afterWrite: func(edit domain.InputMirrorEdit) domain.InputMirrorSnapshot {
			return domain.InputMirrorSnapshot{
				Active:   true,
				Editable: true,
				Text:     edit.Text,
				SelStart: edit.SelStart,
				SelEnd:   edit.SelEnd,
				BundleID: "com.apple.Notes",
				Role:     "AXTextArea",
			}
		},
	}

	c := &inputMirrorCoordinator{
		pollInterval: 10 * time.Millisecond,
		echoWindow:   260 * time.Millisecond,
		clockNow:     getNow,
	}
	c.SetBackend(desk)

	sent := make(chan string, 16)
	c.Start(context.Background(), func(payload string) error {
		sent <- payload
		return nil
	})
	defer c.Stop()

	// Consume initial rev=1 ("he").
	msg1, _ := decodeMirrorMessage(t, waitForMsg(t, sent, time.Second))
	if msg1.Revision != 1 || msg1.Text != "he" {
		t.Fatalf("initial msg = %+v", msg1)
	}

	// Client applies edit -> returns rev=2 and pushes immediately.
	snap, err := c.ApplyEdit(context.Background(), domain.InputMirrorEdit{
		Text:         "hello",
		SelStart:     5,
		SelEnd:       5,
		BaseRevision: 1,
	})
	if err != nil {
		t.Fatalf("ApplyEdit error: %v", err)
	}
	if snap.Revision != 2 || snap.Text != "hello" {
		t.Fatalf("ApplyEdit snap = %+v, want rev=2 text=hello", snap)
	}
	msg2, _ := decodeMirrorMessage(t, waitForMsg(t, sent, time.Second))
	if msg2.Revision != 2 || msg2.Text != "hello" {
		t.Fatalf("ApplyEdit pushed msg = %+v, want rev=2 text=hello", msg2)
	}

	// Inside the 260ms echo window (t+150ms), background poll reads stale "he"
	// from desk.snap — echo suppression must block any jitter push!
	advance(150 * time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	select {
	case jitter := <-sent:
		t.Fatalf("unexpected echo jitter pushed inside 260ms window: %s", jitter)
	default:
	}

	// After the 260ms echo window expires (t+300ms), desktop updates to "hello!"
	// and polling must push rev=3.
	desk.setSnap(domain.InputMirrorSnapshot{
		Active:   true,
		Editable: true,
		Text:     "hello!",
		SelStart: 6,
		SelEnd:   6,
		BundleID: "com.apple.Notes",
		Role:     "AXTextArea",
	})
	advance(150 * time.Millisecond)
	msg3, _ := decodeMirrorMessage(t, waitForMsg(t, sent, time.Second))
	if msg3.Revision != 3 || msg3.Text != "hello!" {
		t.Fatalf("post-window msg = %+v, want rev=3 text=hello!", msg3)
	}

	// Stale BaseRevision (< desktopRevision 3) must be rejected and reconcile client.
	_, err = c.ApplyEdit(context.Background(), domain.InputMirrorEdit{
		Text:         "stale-edit",
		SelStart:     10,
		SelEnd:       10,
		BaseRevision: 1,
	})
	if !errors.Is(err, errInputMirrorStaleRevision) {
		t.Fatalf("stale BaseRevision err = %v, want errInputMirrorStaleRevision", err)
	}
	reconcile, _ := decodeMirrorMessage(t, waitForMsg(t, sent, time.Second))
	if reconcile.Revision != 3 || reconcile.Text != "hello!" {
		t.Fatalf("stale reconciliation msg = %+v, want rev=3 text=hello!", reconcile)
	}
}

func TestInputMirrorRejectsSecureAndInvalidEditsAndGates(t *testing.T) {
	desk := &fakeMirrorDesktop{
		snap: domain.InputMirrorSnapshot{
			Active:   true,
			Editable: true,
			Secure:   true,
			Text:     "",
			BundleID: "com.apple.Safari",
			Role:     "AXTextField",
		},
	}

	c := &inputMirrorCoordinator{pollInterval: 10 * time.Millisecond}
	c.SetBackend(desk)
	c.SetEnabled(true, true)

	// Reject password field write-back.
	if _, err := c.ApplyEdit(context.Background(), domain.InputMirrorEdit{
		Text:     "secret",
		SelStart: 6,
		SelEnd:   6,
	}); !errors.Is(err, domain.ErrSecureField) {
		t.Fatalf("secure edit err = %v, want ErrSecureField", err)
	}

	// Reject oversized (> MaxInputMirrorRunes) text.
	if _, err := c.ApplyEdit(context.Background(), domain.InputMirrorEdit{
		Text: strings.Repeat("字", domain.MaxInputMirrorRunes+1),
	}); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("oversized edit err = %v, want ErrInvalidConfig", err)
	}
	if utf8.RuneCountInString(strings.Repeat("字", domain.MaxInputMirrorRunes)) != domain.MaxInputMirrorRunes {
		t.Fatal("sanity check failed")
	}

	// Reject NUL character.
	if _, err := c.ApplyEdit(context.Background(), domain.InputMirrorEdit{
		Text: "bad\x00text",
	}); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("nul edit err = %v, want ErrInvalidConfig", err)
	}

	// Read-only field returns ErrInputMirrorReadOnly.
	desk.setSnap(domain.InputMirrorSnapshot{
		Active:   true,
		Editable: false,
		Text:     "readonly",
		Role:     "AXTextArea",
	})
	if _, err := c.ApplyEdit(context.Background(), domain.InputMirrorEdit{
		Text: "try",
	}); !errors.Is(err, domain.ErrInputMirrorReadOnly) {
		t.Fatalf("readonly edit err = %v, want ErrInputMirrorReadOnly", err)
	}

	// Disabling accessibility or remote blocks ApplyEdit and ForceSync.
	c.SetEnabled(true, false)
	if _, err := c.ApplyEdit(context.Background(), domain.InputMirrorEdit{Text: "x"}); !errors.Is(err, domain.ErrPermissionRequired) {
		t.Fatalf("no accessibility edit err = %v, want ErrPermissionRequired", err)
	}
	c.SetEnabled(false, true)
	if _, err := c.ApplyEdit(context.Background(), domain.InputMirrorEdit{Text: "x"}); !errors.Is(err, domain.ErrRemoteDisabled) {
		t.Fatalf("disabled remote edit err = %v, want ErrRemoteDisabled", err)
	}
}

func TestInputMirrorStopHasNoGoroutineLeak(t *testing.T) {
	desk := &fakeMirrorDesktop{
		snap: domain.InputMirrorSnapshot{
			Active:   true,
			Editable: true,
			Text:     "hello",
		},
	}

	c := &inputMirrorCoordinator{pollInterval: 5 * time.Millisecond}
	c.SetBackend(desk)

	// Warm up runtime and record baseline goroutine count.
	runtime.GC()
	time.Sleep(15 * time.Millisecond)
	before := runtime.NumGoroutine()

	for range 20 {
		c.Start(context.Background(), func(string) error { return nil })
		time.Sleep(8 * time.Millisecond)
		c.Stop()
	}
	// Repeated Stop must remain idempotent.
	c.Stop()

	// Ensure no polling happens after Stop().
	readsAfterStop := desk.reads()
	time.Sleep(30 * time.Millisecond)
	if got := desk.reads(); got != readsAfterStop {
		t.Fatalf("polling continued after Stop(): reads went from %d to %d", readsAfterStop, got)
	}

	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	after := runtime.NumGoroutine()
	if after > before+2 {
		t.Fatalf("goroutine leak detected: before=%d after=%d", before, after)
	}
}

func TestInputMirrorScreenLockedTransitionPushedWhenInactive(t *testing.T) {
	desk := &fakeMirrorDesktop{
		snap: domain.InputMirrorSnapshot{Active: false, ScreenLocked: false},
	}
	c := &inputMirrorCoordinator{pollInterval: 10 * time.Millisecond}
	c.SetBackend(desk)

	sent := make(chan string, 8)
	c.Start(context.Background(), func(payload string) error {
		sent <- payload
		return nil
	})
	defer c.Stop()

	// Lock screen while no input field is focused: must emit screenLocked=true.
	desk.setSnap(domain.InputMirrorSnapshot{Active: false, ScreenLocked: true})
	msg1, wire1 := decodeMirrorMessage(t, waitForMsg(t, sent, time.Second))
	if !msg1.ScreenLocked || wire1["screenLocked"] != true {
		t.Fatalf("expected screenLocked=true on wire, got msg=%+v wire=%+v", msg1, wire1)
	}

	// Unlock screen: must emit update with screenLocked omitted (omitempty).
	desk.setSnap(domain.InputMirrorSnapshot{Active: false, ScreenLocked: false})
	msg2, wire2 := decodeMirrorMessage(t, waitForMsg(t, sent, time.Second))
	if msg2.ScreenLocked {
		t.Fatalf("expected ScreenLocked=false after unlock, got %+v", msg2)
	}
	if _, present := wire2["screenLocked"]; present {
		t.Fatalf("expected screenLocked omitted when false, got wire=%+v", wire2)
	}
}
