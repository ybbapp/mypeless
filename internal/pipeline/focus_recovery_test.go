package pipeline

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

type focusTestNative struct {
	mu           sync.Mutex
	front        domain.ActiveAppContext
	selected     string
	clipboard    string
	injections   []domain.InjectionRequest
	injectFn     func(req domain.InjectionRequest, front domain.ActiveAppContext) (domain.InjectionResult, error)
	activatedPID []int
	activateFn   func(pid int) error
}

var (
	_ domain.NativeBridge     = (*focusTestNative)(nil)
	_ domain.ActiveAppPeeker  = (*focusTestNative)(nil)
	_ domain.ProcessActivator = (*focusTestNative)(nil)
)

func (n *focusTestNative) setFront(app domain.ActiveAppContext) {
	n.mu.Lock()
	n.front = app
	n.mu.Unlock()
}

func (n *focusTestNative) ActiveApp(context.Context) (domain.ActiveAppContext, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.front, nil
}

func (n *focusTestNative) PeekActiveApp(context.Context) (domain.ActiveAppContext, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.front, nil
}

func (n *focusTestNative) SelectedText(context.Context, domain.ActiveAppContext) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.selected, nil
}

func (n *focusTestNative) InjectText(_ context.Context, req domain.InjectionRequest) (domain.InjectionResult, error) {
	n.mu.Lock()
	n.injections = append(n.injections, req)
	front := n.front
	fn := n.injectFn
	n.mu.Unlock()
	if fn != nil {
		return fn(req, front)
	}
	if req.Target.ProcessID > 0 && req.Target.ProcessID != front.ProcessID {
		return domain.InjectionResult{
			Status:  domain.OutputFailed,
			Message: domain.Message{Key: "errors.target_changed"},
		}, domain.ErrTargetChanged
	}
	return domain.InjectionResult{Status: domain.OutputInserted}, nil
}

func (n *focusTestNative) ActivateProcess(_ context.Context, pid int) error {
	n.mu.Lock()
	n.activatedPID = append(n.activatedPID, pid)
	fn := n.activateFn
	n.mu.Unlock()
	if fn != nil {
		return fn(pid)
	}
	return nil
}

func (n *focusTestNative) Permissions(context.Context) (domain.PermissionStatus, error) {
	return domain.PermissionStatus{
		Microphone:    domain.PermissionGranted,
		Accessibility: domain.PermissionGranted,
	}, nil
}

func (n *focusTestNative) RequestPermission(context.Context, domain.Permission) (domain.PermissionState, error) {
	return domain.PermissionGranted, nil
}

func (n *focusTestNative) OpenPermissionSettings(context.Context, domain.Permission) error {
	return nil
}

func (n *focusTestNative) ClipboardRead(context.Context) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.clipboard, nil
}

func (n *focusTestNative) ClipboardWrite(_ context.Context, text string) error {
	n.mu.Lock()
	n.clipboard = text
	n.mu.Unlock()
	return nil
}

func TestDictationFocusDriftEntersBottomLeftRecoveryDock(t *testing.T) {
	ctx := context.Background()
	herdr := domain.ActiveAppContext{ProcessID: 101, BundleID: "dev.herdr.app", AppName: "Herdr", TargetToken: "t1"}
	wechat := domain.ActiveAppContext{ProcessID: 202, BundleID: "com.tencent.xinWeChat", AppName: "WeChat", TargetToken: "t2"}

	native := &focusTestNative{front: herdr, clipboard: "existing-clip"}
	engine := &fakeSTTEngine{
		id: domain.STTAppleSpeech,
		fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			return domain.Transcription{Text: "不要误发到新切换的微信窗口"}, nil
		},
	}

	ctrl, sub := dictationFixture(t, Deps{
		Audio:                  &fakeAudio{},
		Native:                 native,
		BufferSelfPID:          999,
		SuccessResetDelay:      50 * time.Millisecond,
		ErrorResetDelay:        50 * time.Millisecond,
		FocusDriftPollInterval: 20 * time.Millisecond,
	}, engine, func(s *domain.Settings) {
		s.AutoPolish = false
	})

	if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	// User switches from Herdr to WeChat mid-speech (even though WeChat has an input box).
	native.setFront(wechat)

	if err := ctrl.StopRecording(ctx); err != nil {
		t.Fatal(err)
	}

	snap := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Recovery.Visible && s.Capsule.Phase == domain.CapsuleIdle
	})
	if snap.Recovery.Reason != domain.RecoveryReasonFocusChanged ||
		snap.Recovery.Text != "不要误发到新切换的微信窗口" ||
		snap.Recovery.OriginApp != "Herdr" {
		t.Fatalf("unexpected recovery state: %+v", snap.Recovery)
	}

	native.mu.Lock()
	injections := append([]domain.InjectionRequest(nil), native.injections...)
	clip := native.clipboard
	native.mu.Unlock()
	// 1A: MUST NOT retry into the newly switched app (PID 202).
	if len(injections) != 1 || injections[0].Target.ProcessID != 101 {
		t.Fatalf("1A must not inject into switched app; injections = %+v", injections)
	}
	// Strict invariant: NEVER pollute user's clipboard until they explicitly click Copy.
	if clip != "existing-clip" {
		t.Fatalf("clipboard polluted = %q, want %q", clip, "existing-clip")
	}

	// Strict invariant: SQLite history persisted before recovery dock appears.
	page, err := ctrl.SearchHistory(ctx, domain.HistoryQuery{})
	if err != nil || len(page.Entries) != 1 {
		t.Fatalf("history = %+v, err = %v", page, err)
	}
	if page.Entries[0].AppName != "Herdr" || page.Entries[0].ProcessedText != "不要误发到新切换的微信窗口" || page.Entries[0].OutputStatus != domain.OutputFailed {
		t.Fatalf("history entry = %+v", page.Entries[0])
	}
}

func TestDictationReplaceSelectionDoesNotFollowNewWindow(t *testing.T) {
	ctx := context.Background()
	cursor := domain.ActiveAppContext{ProcessID: 101, BundleID: "com.todesktop.cursor", AppName: "Cursor", TargetToken: "t1"}
	slack := domain.ActiveAppContext{ProcessID: 202, BundleID: "com.tinyspeck.slackmacgap", AppName: "Slack", TargetToken: "t2"}

	native := &focusTestNative{front: cursor, selected: "old selection", clipboard: "keep-clip"}
	engine := &fakeSTTEngine{
		id: domain.STTAppleSpeech,
		fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			return domain.Transcription{Text: "把这段改成更简洁的写法"}, nil
		},
	}
	client := &fakePolishClient{polish: func(context.Context, domain.PolishRequest) (string, error) {
		return "更简洁的写法", nil
	}}

	ctrl, sub := dictationFixture(t, Deps{
		Audio:             &fakeAudio{},
		Native:            native,
		LLM:               client,
		BufferSelfPID:     999,
		SuccessResetDelay: 50 * time.Millisecond,
		ErrorResetDelay:   50 * time.Millisecond,
	}, engine, func(s *domain.Settings) {
		s.AutoPolish = true
		s.PolishMinChars = -1
		s.UseSelectedText = true
		s.LLM = domain.LLMConfig{Provider: "test", BaseURL: "http://localhost/v1", Model: "test-model"}
	})

	if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	native.setFront(slack)
	if err := ctrl.StopRecording(ctx); err != nil {
		t.Fatal(err)
	}

	snap := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Recovery.Visible && s.Capsule.Phase == domain.CapsuleIdle
	})
	if snap.Recovery.Reason != domain.RecoveryReasonFocusChanged || snap.Recovery.OriginApp != "Cursor" || snap.Recovery.Text != "更简洁的写法" {
		t.Fatalf("expected recovery dock for replace-selection focus switch, got %+v", snap.Recovery)
	}

	native.mu.Lock()
	injections := append([]domain.InjectionRequest(nil), native.injections...)
	clip := native.clipboard
	native.mu.Unlock()
	if len(injections) != 1 || injections[0].Mode != domain.InjectReplaceSelection {
		t.Fatalf("replace-selection must not retry into new window; got %+v", injections)
	}
	if clip != "keep-clip" {
		t.Fatalf("clipboard = %q, want untouched %q", clip, "keep-clip")
	}
}

func TestDictationSelfWindowAndUneditableFieldEnterRecoveryDock(t *testing.T) {
	const selfPID = 999
	herdr := domain.ActiveAppContext{ProcessID: 101, BundleID: "dev.herdr.app", AppName: "Herdr", TargetToken: "t1"}
	selfApp := domain.ActiveAppContext{ProcessID: selfPID, BundleID: "dev.ybbapp.mypeless", AppName: "Mypeless", TargetToken: "self"}
	finder := domain.ActiveAppContext{ProcessID: 303, BundleID: "com.apple.finder", AppName: "Finder", TargetToken: "t3"}

	t.Run("self window steals focus", func(t *testing.T) {
		ctx := context.Background()
		native := &focusTestNative{front: herdr, clipboard: "user-clip"}
		engine := &fakeSTTEngine{
			id: domain.STTAppleSpeech,
			fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: "不要插进自己窗口"}, nil
			},
		}
		ctrl, sub := dictationFixture(t, Deps{
			Audio:         &fakeAudio{},
			Native:        native,
			BufferSelfPID: selfPID,
		}, engine, func(s *domain.Settings) {
			s.AutoPolish = false
		})

		if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		native.setFront(selfApp)
		if err := ctrl.StopRecording(ctx); err != nil {
			t.Fatal(err)
		}

		snap := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
			return s.Recovery.Visible && s.Capsule.Phase == domain.CapsuleIdle
		})
		if snap.Recovery.Reason != domain.RecoveryReasonFocusChanged || snap.Recovery.OriginApp != "Herdr" || snap.Recovery.Text != "不要插进自己窗口" {
			t.Fatalf("unexpected recovery state for self window: %+v", snap.Recovery)
		}
		native.mu.Lock()
		injections := append([]domain.InjectionRequest(nil), native.injections...)
		clip := native.clipboard
		native.mu.Unlock()
		if len(injections) != 1 {
			t.Fatalf("must not inject into self process; got %+v", injections)
		}
		if clip != "user-clip" {
			t.Fatalf("clipboard polluted = %q, want untouched %q", clip, "user-clip")
		}

		// User explicitly clicks Copy -> writes clipboard, then Dismiss hides dock.
		if err := ctrl.CopyRecoveryResult(ctx); err != nil {
			t.Fatalf("CopyRecoveryResult failed: %v", err)
		}
		native.mu.Lock()
		clip = native.clipboard
		native.mu.Unlock()
		if clip != "不要插进自己窗口" {
			t.Fatalf("clipboard after CopyRecoveryResult = %q", clip)
		}
		if err := ctrl.DismissRecovery(ctx); err != nil {
			t.Fatalf("DismissRecovery failed: %v", err)
		}
		waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool { return !s.Recovery.Visible })
	})

	t.Run("same window has no editable input", func(t *testing.T) {
		ctx := context.Background()
		native := &focusTestNative{
			front:     finder,
			clipboard: "keep-finder-clip",
			injectFn: func(req domain.InjectionRequest, front domain.ActiveAppContext) (domain.InjectionResult, error) {
				return domain.InjectionResult{
					Status:  domain.OutputFailed,
					Message: domain.Message{Key: "errors.no_editable_field"},
				}, domain.ErrNoEditableField
			},
		}
		engine := &fakeSTTEngine{
			id: domain.STTAppleSpeech,
			fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: "桌面窗口没有输入框"}, nil
			},
		}
		ctrl, sub := dictationFixture(t, Deps{
			Audio:         &fakeAudio{},
			Native:        native,
			BufferSelfPID: selfPID,
		}, engine, func(s *domain.Settings) {
			s.AutoPolish = false
		})

		if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		if err := ctrl.StopRecording(ctx); err != nil {
			t.Fatal(err)
		}

		snap := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
			return s.Recovery.Visible && s.Capsule.Phase == domain.CapsuleIdle
		})
		if snap.Recovery.Reason != domain.RecoveryReasonNoEditable || snap.Recovery.Text != "桌面窗口没有输入框" {
			t.Fatalf("unexpected recovery state for non-editable window: %+v", snap.Recovery)
		}
		native.mu.Lock()
		clip := native.clipboard
		native.mu.Unlock()
		if clip != "keep-finder-clip" {
			t.Fatalf("clipboard polluted = %q", clip)
		}
	})
}

func TestFocusDriftTrackingAndReturnDuringRecording(t *testing.T) {
	ctx := context.Background()
	herdr := domain.ActiveAppContext{ProcessID: 101, BundleID: "dev.herdr.app", AppName: "Herdr", TargetToken: "t1"}
	notif := domain.ActiveAppContext{ProcessID: 404, BundleID: "com.apple.notificationcenterui", AppName: "NotificationCenter", TargetToken: "n1"}

	native := &focusTestNative{front: herdr}
	native.activateFn = func(pid int) error {
		if pid == herdr.ProcessID {
			native.setFront(herdr)
			return nil
		}
		return errors.New("unexpected pid")
	}

	audio := &fakeAudio{}
	ctrl, sub := dictationFixture(t, Deps{
		Audio:                  audio,
		Native:                 native,
		BufferSelfPID:          999,
		FocusDriftPollInterval: 15 * time.Millisecond,
	}, &fakeSTTEngine{id: domain.STTAppleSpeech}, func(s *domain.Settings) {
		s.AutoPolish = false
	})

	if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	initial := awaitPhase(t, sub, domain.CapsuleListening)
	if initial.FocusDrifted {
		t.Fatalf("expected FocusDrifted=false initially, got %+v", initial)
	}

	// Another window steals focus mid-speech -> FocusDrifted flips true.
	native.setFront(notif)
	drifted := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleListening && s.Capsule.FocusDrifted
	}).Capsule
	if drifted.ReturnAppName != "Herdr" {
		t.Fatalf("ReturnAppName = %q, want Herdr", drifted.ReturnAppName)
	}

	// Clicking ReturnToTargetApp activates Herdr WITHOUT stopping recording.
	if err := ctrl.ReturnToTargetApp(ctx); err != nil {
		t.Fatalf("ReturnToTargetApp failed: %v", err)
	}
	returned := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleListening && !s.Capsule.FocusDrifted
	}).Capsule
	if returned.Phase != domain.CapsuleListening || !audio.IsRecording() {
		t.Fatalf("ReturnToTargetApp interrupted recording: phase=%s recording=%v", returned.Phase, audio.IsRecording())
	}

	native.mu.Lock()
	pids := append([]int(nil), native.activatedPID...)
	native.mu.Unlock()
	if len(pids) != 1 || pids[0] != 101 {
		t.Fatalf("activated PIDs = %v, want [101]", pids)
	}

	if err := ctrl.CancelRecording(ctx); err != nil {
		t.Fatal(err)
	}
}
