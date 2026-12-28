package pipeline

import (
	"context"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

type pasteDiagnosticNative struct {
	fakeNative
	result domain.InjectionResult
	err    error
	clips  int
}

func (f *pasteDiagnosticNative) InjectText(_ context.Context, _ domain.InjectionRequest) (domain.InjectionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.result, f.err
}

func (f *pasteDiagnosticNative) ClipboardWrite(ctx context.Context, text string) error {
	f.mu.Lock()
	f.clips++
	f.mu.Unlock()
	return f.fakeNative.ClipboardWrite(ctx, text)
}

func TestDictationPasteDiagnosticsPreserveReasonAndSkipClipboardPollution(t *testing.T) {
	for _, tc := range []struct {
		name           string
		result         domain.InjectionResult
		err            error
		wantStatus     domain.OutputStatus
		wantHistoryKey string
		wantReason     domain.RecoveryReason
		wantClips      int
	}{
		{
			name: "secure input enters recovery dock without polluting clipboard",
			result: domain.InjectionResult{
				Status:      domain.OutputFailed,
				Message:     domain.Message{Key: "errors.secure_input"},
				SecureInput: true,
			},
			err:            domain.ErrSecureInput,
			wantStatus:     domain.OutputFailed,
			wantHistoryKey: "errors.secure_input",
			wantReason:     domain.RecoveryReasonSecureInput,
			wantClips:      0,
		},
		{
			name: "paste unconfirmed enters recovery dock without polluting clipboard",
			result: domain.InjectionResult{
				Status:  domain.OutputFailed,
				Message: domain.Message{Key: "errors.paste_unconfirmed"},
			},
			err:            domain.ErrPasteUnconfirmed,
			wantStatus:     domain.OutputFailed,
			wantHistoryKey: "errors.paste_unconfirmed",
			wantReason:     domain.RecoveryReasonUnconfirmed,
			wantClips:      0,
		},
		{
			name: "secure field skips clipboard and enters recovery dock",
			result: domain.InjectionResult{
				Status:  domain.OutputFailed,
				Message: domain.Message{Key: "errors.secure_field"},
			},
			err:            domain.ErrSecureField,
			wantStatus:     domain.OutputFailed,
			wantHistoryKey: "errors.secure_field",
			wantReason:     domain.RecoveryReasonSecureField,
			wantClips:      0,
		},
		{
			name: "no editable field enters recovery dock without clipboard write",
			result: domain.InjectionResult{
				Status:  domain.OutputFailed,
				Message: domain.Message{Key: "errors.no_editable_field"},
			},
			err:            domain.ErrNoEditableField,
			wantStatus:     domain.OutputFailed,
			wantHistoryKey: "errors.no_editable_field",
			wantReason:     domain.RecoveryReasonNoEditable,
			wantClips:      0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			native := &pasteDiagnosticNative{
				fakeNative: fakeNative{activeApp: domain.ActiveAppContext{BundleID: "test.term", TargetToken: "w1"}},
				result:     tc.result,
				err:        tc.err,
			}
			engine := &fakeSTTEngine{
				id: domain.STTAppleSpeech,
				fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
					return domain.Transcription{Text: "hello world"}, nil
				},
			}
			ctrl, sub := dictationFixture(t, Deps{
				Audio:             &fakeAudio{},
				Native:            native,
				ErrorResetDelay:   50 * time.Millisecond,
				SuccessResetDelay: 50 * time.Millisecond,
			}, engine, func(settings *domain.Settings) {
				settings.AutoPolish = false
				settings.OutputMethod = domain.OutputClipboardPaste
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
			if snap.Recovery.Reason != tc.wantReason || snap.Recovery.Text != "hello world" {
				t.Fatalf("recovery = %+v, want reason %q with text %q", snap.Recovery, tc.wantReason, "hello world")
			}
			if native.clips != tc.wantClips {
				t.Fatalf("unexpected ClipboardWrite count = %d, want %d", native.clips, tc.wantClips)
			}
			page, err := ctrl.SearchHistory(ctx, domain.HistoryQuery{})
			if err != nil || len(page.Entries) != 1 {
				t.Fatalf("history = %+v, err = %v", page, err)
			}
			entry := page.Entries[0]
			if entry.OutputStatus != tc.wantStatus || entry.OutputMessage.Key != tc.wantHistoryKey {
				t.Fatalf("entry = %+v, want status=%q key=%q", entry, tc.wantStatus, tc.wantHistoryKey)
			}
		})
	}
}
