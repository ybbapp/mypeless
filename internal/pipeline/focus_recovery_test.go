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

func strictTokenInjectFn(req domain.InjectionRequest, front domain.ActiveAppContext) (domain.InjectionResult, error) {
	if req.Target.ProcessID != front.ProcessID ||
		req.Target.BundleID != front.BundleID ||
		req.Target.TargetToken != front.TargetToken {
		return domain.InjectionResult{
			Status:  domain.OutputFailed,
			Message: domain.Message{Key: "errors.target_changed"},
		}, domain.ErrTargetChanged
	}
	return domain.InjectionResult{Status: domain.OutputInserted}, nil
}

func TestDictationReturnBeforeFinishRebindsTokenWithoutRecoveryDock(t *testing.T) {
	ctx := context.Background()
	herdrT1 := domain.ActiveAppContext{ProcessID: 101, BundleID: "dev.herdr.app", AppName: "Herdr", WindowTitle: "main.go", TargetToken: "t1"}
	notif := domain.ActiveAppContext{ProcessID: 404, BundleID: "com.apple.notificationcenterui", AppName: "NotificationCenter", WindowTitle: "", TargetToken: "n1"}
	herdrT2 := domain.ActiveAppContext{ProcessID: 101, BundleID: "dev.herdr.app", AppName: "Herdr", WindowTitle: "main.go", TargetToken: "t2"}

	native := &focusTestNative{
		front:    herdrT1,
		injectFn: strictTokenInjectFn,
	}
	engine := &fakeSTTEngine{
		id: domain.STTAppleSpeech,
		fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			return domain.Transcription{Text: "切回后直接上屏"}, nil
		},
	}

	ctrl, sub := dictationFixture(t, Deps{
		Audio:                   &fakeAudio{},
		Native:                  native,
		BufferSelfPID:           999,
		SuccessResetDelay:       50 * time.Millisecond,
		ErrorResetDelay:         50 * time.Millisecond,
		FocusRebindWaitTimeout:  200 * time.Millisecond,
		FocusRebindPollInterval: 20 * time.Millisecond,
	}, engine, func(s *domain.Settings) {
		s.AutoPolish = false
	})

	if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	native.setFront(notif)
	native.setFront(herdrT2)
	if err := ctrl.StopRecording(ctx); err != nil {
		t.Fatal(err)
	}

	snap := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleSuccess
	})
	if snap.Recovery.Visible {
		t.Fatalf("expected zero recovery dock, got %+v", snap.Recovery)
	}

	native.mu.Lock()
	injections := append([]domain.InjectionRequest(nil), native.injections...)
	native.mu.Unlock()
	if len(injections) != 2 || injections[0].Target.TargetToken != "t1" || injections[1].Target.TargetToken != "t2" {
		t.Fatalf("expected strict token t1->t2 rebind injections, got %+v", injections)
	}
}

func TestDictationTransientPopupFadeOutCaughtByShortPoll(t *testing.T) {
	ctx := context.Background()
	herdrT1 := domain.ActiveAppContext{ProcessID: 101, BundleID: "dev.herdr.app", AppName: "Herdr", WindowTitle: "main.go", TargetToken: "t1"}
	notif := domain.ActiveAppContext{ProcessID: 404, BundleID: "com.apple.notificationcenterui", AppName: "NotificationCenter", TargetToken: "n1"}
	herdrT2 := domain.ActiveAppContext{ProcessID: 101, BundleID: "dev.herdr.app", AppName: "Herdr", WindowTitle: "main.go", TargetToken: "t2"}

	native := &focusTestNative{
		front: herdrT1,
		injectFn: func(req domain.InjectionRequest, front domain.ActiveAppContext) (domain.InjectionResult, error) {
			return strictTokenInjectFn(req, front)
		},
	}
	returned := make(chan struct{})
	engine := &fakeSTTEngine{
		id: domain.STTAppleSpeech,
		fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			// Simulate popup still visible at inject start, then fading out 150ms later.
			go func() {
				time.Sleep(150 * time.Millisecond)
				native.setFront(herdrT2)
				close(returned)
			}()
			return domain.Transcription{Text: "弹窗淡出后直接上屏"}, nil
		},
	}

	ctrl, sub := dictationFixture(t, Deps{
		Audio:                   &fakeAudio{},
		Native:                  native,
		BufferSelfPID:           999,
		SuccessResetDelay:       50 * time.Millisecond,
		ErrorResetDelay:         50 * time.Millisecond,
		FocusRebindWaitTimeout:  350 * time.Millisecond,
		FocusRebindPollInterval: 30 * time.Millisecond,
	}, engine, func(s *domain.Settings) {
		s.AutoPolish = false
	})

	if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	native.setFront(notif)
	if err := ctrl.StopRecording(ctx); err != nil {
		t.Fatal(err)
	}

	snap := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleSuccess
	})
	<-returned
	if snap.Recovery.Visible {
		t.Fatalf("expected zero recovery dock after popup fade-out, got %+v", snap.Recovery)
	}
	native.mu.Lock()
	injections := append([]domain.InjectionRequest(nil), native.injections...)
	native.mu.Unlock()
	if len(injections) != 2 || injections[1].Target.TargetToken != "t2" {
		t.Fatalf("expected retry with rebound token t2, got %+v", injections)
	}
}

func TestDictationSmartRebindGuards(t *testing.T) {
	t.Run("window title changed keeps recovery dock", func(t *testing.T) {
		ctx := context.Background()
		groupA := domain.ActiveAppContext{ProcessID: 101, BundleID: "com.tencent.xinWeChat", AppName: "WeChat", WindowTitle: "群 A", TargetToken: "t1"}
		groupB := domain.ActiveAppContext{ProcessID: 101, BundleID: "com.tencent.xinWeChat", AppName: "WeChat", WindowTitle: "群 B", TargetToken: "t2"}

		native := &focusTestNative{front: groupA, injectFn: strictTokenInjectFn}
		engine := &fakeSTTEngine{
			id: domain.STTAppleSpeech,
			fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: "不要发错群"}, nil
			},
		}
		ctrl, sub := dictationFixture(t, Deps{
			Audio:                   &fakeAudio{},
			Native:                  native,
			BufferSelfPID:           999,
			FocusRebindWaitTimeout:  80 * time.Millisecond,
			FocusRebindPollInterval: 20 * time.Millisecond,
		}, engine, func(s *domain.Settings) {
			s.AutoPolish = false
		})

		if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		native.setFront(groupB)
		if err := ctrl.StopRecording(ctx); err != nil {
			t.Fatal(err)
		}

		snap := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
			return s.Recovery.Visible && s.Capsule.Phase == domain.CapsuleIdle
		})
		if snap.Recovery.Reason != domain.RecoveryReasonFocusChanged {
			t.Fatalf("reason = %q, want focus_changed", snap.Recovery.Reason)
		}
		native.mu.Lock()
		n := len(native.injections)
		native.mu.Unlock()
		if n != 1 {
			t.Fatalf("must not retry when window title changed; inject calls = %d", n)
		}
	})

	t.Run("replace selection never rebinds token", func(t *testing.T) {
		ctx := context.Background()
		cursorT1 := domain.ActiveAppContext{ProcessID: 101, BundleID: "com.todesktop.cursor", AppName: "Cursor", WindowTitle: "main.go", TargetToken: "t1"}
		cursorT2 := domain.ActiveAppContext{ProcessID: 101, BundleID: "com.todesktop.cursor", AppName: "Cursor", WindowTitle: "main.go", TargetToken: "t2"}

		native := &focusTestNative{front: cursorT1, selected: "old", injectFn: strictTokenInjectFn}
		engine := &fakeSTTEngine{
			id: domain.STTAppleSpeech,
			fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: "把这段改成更简洁"}, nil
			},
		}
		client := &fakePolishClient{polish: func(context.Context, domain.PolishRequest) (string, error) {
			return "更简洁", nil
		}}
		ctrl, sub := dictationFixture(t, Deps{
			Audio:                   &fakeAudio{},
			Native:                  native,
			LLM:                     client,
			BufferSelfPID:           999,
			FocusRebindWaitTimeout:  80 * time.Millisecond,
			FocusRebindPollInterval: 20 * time.Millisecond,
		}, engine, func(s *domain.Settings) {
			s.AutoPolish = true
			s.PolishMinChars = -1
			s.UseSelectedText = true
			s.LLM = domain.LLMConfig{Provider: "test", BaseURL: "http://localhost/v1", Model: "test-model"}
		})

		if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		native.setFront(cursorT2)
		if err := ctrl.StopRecording(ctx); err != nil {
			t.Fatal(err)
		}

		snap := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
			return s.Recovery.Visible && s.Capsule.Phase == domain.CapsuleIdle
		})
		if snap.Recovery.Reason != domain.RecoveryReasonFocusChanged {
			t.Fatalf("reason = %q, want focus_changed", snap.Recovery.Reason)
		}
		native.mu.Lock()
		n := len(native.injections)
		native.mu.Unlock()
		if n != 1 {
			t.Fatalf("replace-selection must not rebind; inject calls = %d", n)
		}
	})

	t.Run("uneditable after rebind reports no_editable", func(t *testing.T) {
		ctx := context.Background()
		herdrT1 := domain.ActiveAppContext{ProcessID: 101, BundleID: "dev.herdr.app", AppName: "Herdr", WindowTitle: "main.go", TargetToken: "t1"}
		herdrT2 := domain.ActiveAppContext{ProcessID: 101, BundleID: "dev.herdr.app", AppName: "Herdr", WindowTitle: "main.go", TargetToken: "t2"}

		native := &focusTestNative{
			front: herdrT1,
			injectFn: func(req domain.InjectionRequest, front domain.ActiveAppContext) (domain.InjectionResult, error) {
				if req.Target.TargetToken == "t1" {
					return domain.InjectionResult{Status: domain.OutputFailed}, domain.ErrTargetChanged
				}
				return domain.InjectionResult{Status: domain.OutputFailed}, domain.ErrNoEditableField
			},
		}
		engine := &fakeSTTEngine{
			id: domain.STTAppleSpeech,
			fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: "焦点变成按钮"}, nil
			},
		}
		ctrl, sub := dictationFixture(t, Deps{
			Audio:                   &fakeAudio{},
			Native:                  native,
			BufferSelfPID:           999,
			FocusRebindWaitTimeout:  80 * time.Millisecond,
			FocusRebindPollInterval: 20 * time.Millisecond,
		}, engine, func(s *domain.Settings) {
			s.AutoPolish = false
		})

		if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		native.setFront(herdrT2)
		if err := ctrl.StopRecording(ctx); err != nil {
			t.Fatal(err)
		}

		snap := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
			return s.Recovery.Visible && s.Capsule.Phase == domain.CapsuleIdle
		})
		if snap.Recovery.Reason != domain.RecoveryReasonNoEditable {
			t.Fatalf("reason = %q, want no_editable", snap.Recovery.Reason)
		}
	})

	t.Run("partial output never retries", func(t *testing.T) {
		ctx := context.Background()
		herdrT1 := domain.ActiveAppContext{ProcessID: 101, BundleID: "dev.herdr.app", AppName: "Herdr", WindowTitle: "main.go", TargetToken: "t1"}
		herdrT2 := domain.ActiveAppContext{ProcessID: 101, BundleID: "dev.herdr.app", AppName: "Herdr", WindowTitle: "main.go", TargetToken: "t2"}

		native := &focusTestNative{
			front: herdrT1,
			injectFn: func(req domain.InjectionRequest, front domain.ActiveAppContext) (domain.InjectionResult, error) {
				return domain.InjectionResult{Status: domain.OutputPartial}, domain.ErrTargetChanged
			},
		}
		engine := &fakeSTTEngine{
			id: domain.STTAppleSpeech,
			fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: "部分已上屏"}, nil
			},
		}
		ctrl, sub := dictationFixture(t, Deps{
			Audio:                   &fakeAudio{},
			Native:                  native,
			BufferSelfPID:           999,
			FocusRebindWaitTimeout:  80 * time.Millisecond,
			FocusRebindPollInterval: 20 * time.Millisecond,
		}, engine, func(s *domain.Settings) {
			s.AutoPolish = false
		})

		if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		native.setFront(herdrT2)
		if err := ctrl.StopRecording(ctx); err != nil {
			t.Fatal(err)
		}

		waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
			return s.Recovery.Visible && s.Capsule.Phase == domain.CapsuleIdle
		})
		native.mu.Lock()
		n := len(native.injections)
		native.mu.Unlock()
		if n != 1 {
			t.Fatalf("partial output must not retry; inject calls = %d", n)
		}
	})
}

func TestRecoveryInsertIntoOriginLifecycle(t *testing.T) {
	ctx := context.Background()
	herdrT1 := domain.ActiveAppContext{ProcessID: 101, BundleID: "dev.herdr.app", AppName: "Herdr", WindowTitle: "main.go", TargetToken: "t1"}
	wechat := domain.ActiveAppContext{ProcessID: 202, BundleID: "com.tencent.xinWeChat", AppName: "WeChat", WindowTitle: "Chat", TargetToken: "w1"}
	herdrT2 := domain.ActiveAppContext{ProcessID: 101, BundleID: "dev.herdr.app", AppName: "Herdr", WindowTitle: "main.go", TargetToken: "t2"}

	native := &focusTestNative{
		front:    herdrT1,
		injectFn: strictTokenInjectFn,
	}
	engine := &fakeSTTEngine{
		id: domain.STTAppleSpeech,
		fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			return domain.Transcription{Text: "稍后插回原窗口"}, nil
		},
	}

	ctrl, sub := dictationFixture(t, Deps{
		Audio:                   &fakeAudio{},
		Native:                  native,
		BufferSelfPID:           999,
		FocusDriftPollInterval:  15 * time.Millisecond,
		FocusRebindWaitTimeout:  60 * time.Millisecond,
		FocusRebindPollInterval: 20 * time.Millisecond,
	}, engine, func(s *domain.Settings) {
		s.AutoPolish = false
	})

	if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	native.setFront(wechat)
	if err := ctrl.StopRecording(ctx); err != nil {
		t.Fatal(err)
	}

	snap := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Recovery.Visible && s.Capsule.Phase == domain.CapsuleIdle
	})
	if !snap.Recovery.CanInsertBack || snap.Recovery.OriginFocused || snap.Recovery.OriginBundleID != "dev.herdr.app" || snap.Recovery.OriginApp != "Herdr" {
		t.Fatalf("unexpected recovery target fields: %+v", snap.Recovery)
	}

	// Still in WeChat -> refuses insert, preserves recovery card with clear message.
	if err := ctrl.InsertRecoveryIntoOrigin(ctx); !errors.Is(err, domain.ErrTargetChanged) {
		t.Fatalf("expected ErrTargetChanged when not in origin app, got %v", err)
	}
	warnSnap := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Recovery.Visible && s.Recovery.Message.Key == "recovery.insertNotOrigin"
	})
	if !warnSnap.Recovery.CanInsertBack || warnSnap.Recovery.Text != "稍后插回原窗口" {
		t.Fatalf("recovery lost on mismatch: %+v", warnSnap.Recovery)
	}

	// User switches back to Herdr -> watcher flips OriginFocused=true and clears warning.
	native.setFront(herdrT2)
	readySnap := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Recovery.Visible && s.Recovery.OriginFocused && s.Recovery.Message.Key == ""
	})
	if !readySnap.Recovery.CanInsertBack {
		t.Fatalf("expected CanInsertBack=true when back in origin app: %+v", readySnap.Recovery)
	}

	// If injection fails in origin (e.g., non-editable), keep card with accurate error key.
	native.mu.Lock()
	native.injectFn = func(domain.InjectionRequest, domain.ActiveAppContext) (domain.InjectionResult, error) {
		return domain.InjectionResult{Status: domain.OutputFailed}, domain.ErrNoEditableField
	}
	native.mu.Unlock()
	if err := ctrl.InsertRecoveryIntoOrigin(ctx); !errors.Is(err, domain.ErrNoEditableField) {
		t.Fatalf("expected ErrNoEditableField, got %v", err)
	}
	failSnap := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Recovery.Visible && s.Recovery.Message.Key == "capsule.errors.no_editable_field"
	})
	if failSnap.Recovery.Text != "稍后插回原窗口" {
		t.Fatalf("recovery lost on inject error: %+v", failSnap.Recovery)
	}

	// Restore strict token check -> insert succeeds with fresh token t2 and clears dock.
	native.mu.Lock()
	native.injectFn = strictTokenInjectFn
	native.mu.Unlock()
	if err := ctrl.InsertRecoveryIntoOrigin(ctx); err != nil {
		t.Fatalf("InsertRecoveryIntoOrigin failed: %v", err)
	}
	waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return !s.Recovery.Visible && s.Recovery.Text == "" && !s.Recovery.CanInsertBack
	})

	native.mu.Lock()
	last := native.injections[len(native.injections)-1]
	native.mu.Unlock()
	if last.Target.TargetToken != "t2" || last.Mode != domain.InjectAtCursor || last.Text != "稍后插回原窗口" {
		t.Fatalf("unexpected recovery inject request: %+v", last)
	}
}

func TestRecoveryTargetClearedOnNewRecordingWithoutDroppingText(t *testing.T) {
	ctx := context.Background()
	herdr := domain.ActiveAppContext{ProcessID: 101, BundleID: "dev.herdr.app", AppName: "Herdr", WindowTitle: "main.go", TargetToken: "t1"}
	wechat := domain.ActiveAppContext{ProcessID: 202, BundleID: "com.tencent.xinWeChat", AppName: "WeChat", WindowTitle: "Chat", TargetToken: "w1"}

	native := &focusTestNative{front: herdr, injectFn: strictTokenInjectFn}
	engine := &fakeSTTEngine{
		id: domain.STTAppleSpeech,
		fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			return domain.Transcription{Text: "未处理的恢复文本"}, nil
		},
	}

	ctrl, sub := dictationFixture(t, Deps{
		Audio:                   &fakeAudio{},
		Native:                  native,
		BufferSelfPID:           999,
		FocusDriftPollInterval:  15 * time.Millisecond,
		FocusRebindWaitTimeout:  60 * time.Millisecond,
		FocusRebindPollInterval: 20 * time.Millisecond,
	}, engine, func(s *domain.Settings) {
		s.AutoPolish = false
	})

	if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	native.setFront(wechat)
	if err := ctrl.StopRecording(ctx); err != nil {
		t.Fatal(err)
	}
	waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Recovery.Visible && s.Recovery.CanInsertBack
	})

	if err := ctrl.StartRecording(ctx, domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	listening := waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool {
		return s.Capsule.Phase == domain.CapsuleListening
	})
	if !listening.Recovery.Visible || listening.Recovery.Text != "未处理的恢复文本" {
		t.Fatalf("new recording dropped pending recovery text: %+v", listening.Recovery)
	}
	if listening.Recovery.CanInsertBack || listening.Recovery.OriginFocused {
		t.Fatalf("new recording should clear stale recovery target: %+v", listening.Recovery)
	}
	if err := ctrl.CancelRecording(ctx); err != nil {
		t.Fatal(err)
	}
}
