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

func TestDictationFollowsNewExternalWindowOnTargetChanged(t *testing.T) {
	ctx := context.Background()
	herdr := domain.ActiveAppContext{ProcessID: 101, BundleID: "dev.herdr.app", AppName: "Herdr", TargetToken: "t1"}
	wechat := domain.ActiveAppContext{ProcessID: 202, BundleID: "com.tencent.xinWeChat", AppName: "WeChat", TargetToken: "t2"}

	native := &focusTestNative{front: herdr}
	engine := &fakeSTTEngine{
		id: domain.STTAppleSpeech,
		fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			return domain.Transcription{Text: "把这段话发到新窗口"}, nil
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
	// User switches from Herdr to WeChat mid-speech.
	native.setFront(wechat)

	if err := ctrl.StopRecording(ctx); err != nil {
		t.Fatal(err)
	}

	got := awaitPhase(t, sub, domain.CapsuleSuccess)
	if got.NeedsManualCopy || got.FocusDrifted {
		t.Fatalf("expected clean auto-follow insertion, got %+v", got)
	}

	native.mu.Lock()
	injections := append([]domain.InjectionRequest(nil), native.injections...)
	native.mu.Unlock()
	if len(injections) != 2 {
		t.Fatalf("expected 2 injection attempts (original + followed), got %d: %+v", len(injections), injections)
	}
	if injections[0].Target.ProcessID != 101 || injections[1].Target.ProcessID != 202 {
		t.Fatalf("unexpected injection target PIDs: first=%d second=%d", injections[0].Target.ProcessID, injections[1].Target.ProcessID)
	}

	page, err := ctrl.SearchHistory(ctx, domain.HistoryQuery{})
	if err != nil || len(page.Entries) != 1 {
		t.Fatalf("history = %+v, err = %v", page, err)
	}
	if page.Entries[0].AppName != "WeChat" || page.Entries[0].OutputStatus != domain.OutputInserted {
		t.Fatalf("history entry = %+v, want WeChat/inserted", page.Entries[0])
	}
}

func TestDictationReplaceSelectionDoesNotFollowNewWindow(t *testing.T) {
	ctx := context.Background()
	cursor := domain.ActiveAppContext{ProcessID: 101, BundleID: "com.todesktop.cursor", AppName: "Cursor", TargetToken: "t1"}
	slack := domain.ActiveAppContext{ProcessID: 202, BundleID: "com.tinyspeck.slackmacgap", AppName: "Slack", TargetToken: "t2"}

	native := &focusTestNative{front: cursor, selected: "old selection"}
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

	got := awaitPhase(t, sub, domain.CapsuleError)
	if !got.NeedsManualCopy || !got.CopiedToClipboard || !got.FocusDrifted || got.ReturnAppName != "Cursor" {
		t.Fatalf("expected protected recovery bar for replace-selection, got %+v", got)
	}

	native.mu.Lock()
	injections := append([]domain.InjectionRequest(nil), native.injections...)
	clip := native.clipboard
	native.mu.Unlock()
	if len(injections) != 1 || injections[0].Mode != domain.InjectReplaceSelection {
		t.Fatalf("replace-selection must not retry into new window; got %+v", injections)
	}
	if clip != "更简洁的写法" {
		t.Fatalf("clipboard = %q, want %q", clip, "更简洁的写法")
	}
}

func TestDictationSelfWindowAndUnconfirmedPasteEnterRecoveryBar(t *testing.T) {
	const selfPID = 999
	herdr := domain.ActiveAppContext{ProcessID: 101, BundleID: "dev.herdr.app", AppName: "Herdr", TargetToken: "t1"}
	selfApp := domain.ActiveAppContext{ProcessID: selfPID, BundleID: "dev.ybbapp.mypeless", AppName: "Mypeless", TargetToken: "self"}
	finder := domain.ActiveAppContext{ProcessID: 303, BundleID: "com.apple.finder", AppName: "Finder", TargetToken: "t3"}

	t.Run("self window steals focus", func(t *testing.T) {
		ctx := context.Background()
		native := &focusTestNative{front: herdr}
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

		got := awaitPhase(t, sub, domain.CapsuleError)
		if !got.NeedsManualCopy || !got.CopiedToClipboard || !got.FocusDrifted || got.ReturnAppName != "Herdr" || got.ResultText != "不要插进自己窗口" {
			t.Fatalf("unexpected recovery state for self window: %+v", got)
		}
		native.mu.Lock()
		injections := append([]domain.InjectionRequest(nil), native.injections...)
		clip := native.clipboard
		native.mu.Unlock()
		if len(injections) != 1 {
			t.Fatalf("must not inject into self process; got %+v", injections)
		}
		if clip != "不要插进自己窗口" {
			t.Fatalf("clipboard = %q, want text copied", clip)
		}

		// Clicking "插回 Herdr" activates PID 101 and injects cleanly.
		native.activateFn = func(pid int) error {
			if pid == herdr.ProcessID {
				native.setFront(herdr)
			}
			return nil
		}
		if err := ctrl.InsertCapsuleResultIntoOriginal(ctx); err != nil {
			t.Fatalf("InsertCapsuleResultIntoOriginal failed: %v", err)
		}
		after := awaitPhase(t, sub, domain.CapsuleSuccess)
		if after.NeedsManualCopy || after.FocusDrifted || after.ResultText != "" {
			t.Fatalf("capsule after insert into original = %+v", after)
		}
		native.mu.Lock()
		pids := append([]int(nil), native.activatedPID...)
		lastReq := native.injections[len(native.injections)-1]
		native.mu.Unlock()
		if len(pids) != 1 || pids[0] != 101 {
			t.Fatalf("activated PIDs = %v, want [101]", pids)
		}
		if lastReq.Target.ProcessID != 101 || lastReq.Text != "不要插进自己窗口" {
			t.Fatalf("last injection = %+v", lastReq)
		}
	})

	t.Run("new external window has no editable input", func(t *testing.T) {
		ctx := context.Background()
		native := &focusTestNative{
			front: herdr,
			injectFn: func(req domain.InjectionRequest, front domain.ActiveAppContext) (domain.InjectionResult, error) {
				if req.Target.ProcessID != front.ProcessID {
					return domain.InjectionResult{Status: domain.OutputFailed, Message: domain.Message{Key: "errors.target_changed"}}, domain.ErrTargetChanged
				}
				return domain.InjectionResult{
					Status:  domain.OutputCopied,
					Message: domain.Message{Key: "errors.paste_unconfirmed"},
				}, domain.ErrPasteUnconfirmed
			},
		}
		engine := &fakeSTTEngine{
			id: domain.STTAppleSpeech,
			fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: "弹出窗口没有输入框"}, nil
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
		native.setFront(finder)
		if err := ctrl.StopRecording(ctx); err != nil {
			t.Fatal(err)
		}

		got := awaitPhase(t, sub, domain.CapsuleError)
		if !got.NeedsManualCopy || !got.CopiedToClipboard || !got.FocusDrifted || got.ReturnAppName != "Herdr" || got.Message.Key != "capsule.errors.paste_unconfirmed" {
			t.Fatalf("unexpected recovery state for unconfirmed paste: %+v", got)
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
