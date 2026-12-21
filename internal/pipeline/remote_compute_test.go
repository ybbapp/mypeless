package pipeline

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/phonemic"
	"github.com/ybbapp/mypeless/internal/profile"
	"github.com/ybbapp/mypeless/internal/stt"
)

var (
	_ phonemic.ComputeBackend        = (*Controller)(nil)
	_ phonemic.RemoteCapsuleNotifier = (*Controller)(nil)
	_ phonemic.RemoteInjectBackend   = (*Controller)(nil)
)

func TestRemoteComputeDuringDesktopRecording(t *testing.T) {
	dir := t.TempDir()
	words, err := stt.OpenVocabulary(filepath.Join(dir, "vocab.json"))
	if err != nil {
		t.Fatal(err)
	}
	files := profile.NewStore(dir)
	if err := files.EnsureInitialized("global style", words, nil); err != nil {
		t.Fatal(err)
	}
	const raw, corrected = "打开剪切吧", "打开剪贴板"
	engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(_ context.Context, audio domain.AudioBuffer, opts domain.TranscribeOptions) (domain.Transcription, error) {
		if audio.Duration != time.Second || !slices.Contains(opts.ContextualStrings, "Mypeless") {
			t.Fatal(audio.Duration, opts.ContextualStrings)
		}
		return domain.Transcription{Text: raw, Language: "zh"}, nil
	}}
	polishes := 0
	client := &fakePolishClient{polish: func(_ context.Context, req domain.PolishRequest) (string, error) {
		polishes++
		if req.Text != raw || req.App.AppName != "WeChat" || req.Scene.Kind != domain.SceneSocialReply || !strings.Contains(req.Instructions, "global style") || !strings.Contains(req.Instructions, "phone style") {
			t.Fatal(req)
		}
		return corrected, nil
	}}
	native := &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Desktop"}, clipboard: "original"}
	ctrl, _ := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: native, Profile: files, Vocabulary: words, LLM: client}, engine, func(settings *domain.Settings) {
		settings.AutoPolish = true
		settings.DisablePolishFastPath = true
		settings.LLM = domain.LLMConfig{Provider: "omlx", Model: "model"}
	})
	if provider, enabled, configured := ctrl.ComputeInfo(); provider != engine.ID() || !enabled || !configured {
		t.Fatal(provider, enabled)
	}
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	before := ctrl.Snapshot()
	for path, text := range map[string]string{"vocabulary.md": "## 固定词表\n- Mypeless", "scenes/wechat.md": "---\napps: [WeChat]\n---\nphone style"} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		result, err := ctrl.RemoteCompute(t.Context(), domain.ComputeRequest{AppName: "WeChat", Scene: "chat", Audio: &domain.AudioBuffer{Duration: time.Second}})
		if err != nil || result.RawText != raw || result.PolishedText != corrected || result.FinalText != corrected || result.AIModel != "model" || result.STTModel != "Apple Speech" {
			t.Fatal(result, err)
		}
	}
	direct, err := ctrl.RemoteCompute(t.Context(), domain.ComputeRequest{Text: raw, Scene: "code", SkipPolish: true})
	if err != nil || direct.Scene != string(domain.SceneCodeComment) || direct.FinalText != corrected || direct.PolishedText != "" || polishes != 3 {
		t.Fatal(direct, err, polishes)
	}
	page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{Limit: 10})
	if err != nil || len(page.Entries) != 4 {
		t.Fatal(page, err)
	}
	for _, entry := range page.Entries {
		if entry.BundleID != "mobile-ime" || entry.RawText != raw || entry.ProcessedText != corrected || entry.OutputStatus != domain.OutputSkipped {
			t.Fatal(entry)
		}
		if entry.Duration != 0 && (entry.AppName != "WeChat" || entry.Provider != engine.ID() || entry.Language != "zh") {
			t.Fatal(entry)
		}
	}
	after := ctrl.Snapshot()
	if after.LibraryRevision < before.LibraryRevision+4 || after.Capsule.Phase != before.Capsule.Phase || after.Capsule.PartialText != before.Capsule.PartialText {
		t.Fatal(after.Capsule)
	}
	if err := ctrl.CancelRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	native.mu.Lock()
	defer native.mu.Unlock()
	if len(native.injections) != 0 || native.clipboard != "original" {
		t.Fatal("unexpected desktop output")
	}
}

func TestKeyboardExplicitPolishStreamsWithAutoPolishDisabled(t *testing.T) {
	stub := &streamingAIStub{stream: func(_ context.Context, _ domain.LLMConfig, text, target string, delta func(string)) (string, error) {
		delta("你")
		delta("好。")
		return "你好。", nil
	}}
	ctrl, _ := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: &fakeNative{}, LLM: stub}, &fakeSTTEngine{id: domain.STTAppleSpeech}, func(settings *domain.Settings) {
		settings.AutoPolish = false
		settings.LLM = domain.LLMConfig{Provider: "omlx", Model: "model"}
	})
	var chunks []string
	result, err := ctrl.RemoteCompute(t.Context(), domain.ComputeRequest{Text: "你好", ExplicitPolish: true, OnDelta: func(d string) { chunks = append(chunks, d) }})
	if err != nil || result.FinalText != "你好。" || !slices.Equal(chunks, []string{"你", "好。"}) {
		t.Fatal(result, chunks, err)
	}
}

func TestRemoteWatchCapsuleListeningCancelTTLAndLocalGuard(t *testing.T) {
	defaultCtrl := NewController(Deps{})
	if defaultCtrl.remoteCapsuleTTL != 65*time.Second {
		t.Fatalf("default remoteCapsuleTTL = %s, want 65s", defaultCtrl.remoteCapsuleTTL)
	}

	ctrl, sub := dictationFixture(t, Deps{
		Audio:            &fakeAudio{},
		Native:           &fakeNative{},
		RemoteCapsuleTTL: 50 * time.Millisecond,
	}, &fakeSTTEngine{id: domain.STTAppleSpeech}, func(*domain.Settings) {})

	// Begin remote listening -> desktop capsule enters CapsuleListening.
	ctrl.BeginRemoteDictationCapsule("Apple Watch", "sess-1")
	cs := awaitPhase(t, sub, domain.CapsuleListening)
	if cs.Mode != domain.HotkeyPTT || cs.AudioSource != "watch" || cs.Message.Key != "capsule.watchListening" {
		t.Fatalf("unexpected listening capsule: %+v", cs)
	}
	if len(cs.Message.Args) != 1 || cs.Message.Args[0] != "Apple Watch" {
		t.Fatalf("unexpected watchListening args: %+v", cs.Message.Args)
	}

	// Cancel with mismatched sessionId is a no-op.
	ctrl.CancelRemoteDictationCapsule("other-sess")
	if got := ctrl.Snapshot().Capsule.Phase; got != domain.CapsuleListening {
		t.Fatalf("mismatched cancel changed phase to %s", got)
	}

	// Cancel with matching sessionId silently resets to CapsuleIdle.
	ctrl.CancelRemoteDictationCapsule("sess-1")
	awaitPhase(t, sub, domain.CapsuleIdle)

	// TTL auto-reclaim resets stuck remote listening capsule back to CapsuleIdle.
	ctrl.BeginRemoteDictationCapsule("", "sess-ttl")
	cs = awaitPhase(t, sub, domain.CapsuleListening)
	if len(cs.Message.Args) != 1 || cs.Message.Args[0] != "Apple Watch" {
		t.Fatalf("expected default Apple Watch label, got %+v", cs.Message)
	}
	awaitPhase(t, sub, domain.CapsuleIdle)

	// Local recording can preempt a passive remote listening capsule.
	ctrl.BeginRemoteDictationCapsule("Apple Watch", "sess-preempt")
	awaitPhase(t, sub, domain.CapsuleListening)
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatalf("local StartRecording blocked by remote listening: %v", err)
	}
	localSnap := ctrl.Snapshot().Capsule
	if localSnap.Phase != domain.CapsuleListening || localSnap.Message.Key != "capsule.listening" || localSnap.AudioSource != "local" {
		t.Fatalf("local StartRecording did not take over capsule: %+v", localSnap)
	}

	// While local recording is active, watch listening/cancelled are safe no-ops.
	ctrl.BeginRemoteDictationCapsule("Apple Watch", "sess-ignored")
	ctrl.CancelRemoteDictationCapsule("sess-ignored")
	afterLocal := ctrl.Snapshot().Capsule
	if afterLocal.Phase != domain.CapsuleListening || afterLocal.Message.Key != "capsule.listening" {
		t.Fatalf("remote watch-state disturbed local recording: %+v", afterLocal)
	}
	if err := ctrl.CancelRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteComputeWithInjectSuccessLifecycle(t *testing.T) {
	sttStarted := make(chan struct{})
	sttRelease := make(chan struct{})
	polishStarted := make(chan struct{})
	polishRelease := make(chan struct{})
	streamEmitted := make(chan struct{})
	streamRelease := make(chan struct{})
	injectStarted := make(chan struct{})
	injectRelease := make(chan struct{})

	engine := &fakeSTTEngine{
		id: domain.STTAppleSpeech,
		fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			close(sttStarted)
			<-sttRelease
			return domain.Transcription{Text: "今天天气不错", Language: "zh"}, nil
		},
	}
	llmStub := &streamingAIStub{
		stream: func(_ context.Context, _ domain.LLMConfig, _, _ string, delta func(string)) (string, error) {
			close(polishStarted)
			<-polishRelease
			delta("今天天气")
			close(streamEmitted)
			<-streamRelease
			delta("不错。")
			return "今天天气不错。", nil
		},
	}
	native := &fakeNative{
		activeApp: domain.ActiveAppContext{AppName: "Notes", BundleID: "com.apple.Notes", ProcessID: 777},
	}
	ctrl, sub := dictationFixture(t, Deps{
		Audio:             &fakeAudio{},
		Native:            native,
		LLM:               llmStub,
		SuccessResetDelay: 80 * time.Millisecond,
	}, engine, func(settings *domain.Settings) {
		settings.AutoPolish = true
		settings.DisablePolishFastPath = true
		settings.LLM = domain.LLMConfig{Provider: "omlx", Model: "qwen3-8b"}
	})

	ctrl.BeginRemoteDictationCapsule("Apple Watch", "sess-ok")
	awaitPhase(t, sub, domain.CapsuleListening)

	type computeOut struct {
		res     domain.ComputeResult
		outcome domain.RemoteInjectOutcome
		err     error
	}
	done := make(chan computeOut, 1)
	go func() {
		res, outcome, err := ctrl.RemoteComputeWithInject(t.Context(), domain.ComputeRequest{
			DeviceName: "Apple Watch",
			AppName:    "Mypeless Watch",
			SessionID:  "sess-ok",
			Audio:      &domain.AudioBuffer{Duration: 2 * time.Second},
		}, func(_ context.Context, text string) (domain.InjectionResult, error) {
			close(injectStarted)
			<-injectRelease
			if text != "今天天气不错。" {
				t.Errorf("inject text = %q", text)
			}
			return domain.InjectionResult{Status: domain.OutputInserted}, nil
		})
		done <- computeOut{res, outcome, err}
	}()

	<-sttStarted
	snap := ctrl.Snapshot()
	if snap.Capsule.Phase != domain.CapsuleTranscribing || snap.Capsule.Stage != domain.StageSTTFinalizing || snap.Capsule.StageDetail != "Apple Speech" {
		t.Fatalf("transcribing capsule = %+v", snap.Capsule)
	}
	close(sttRelease)

	<-polishStarted
	snap = ctrl.Snapshot()
	if snap.Capsule.Phase != domain.CapsulePolishing || snap.Capsule.Stage != domain.StageAIWaiting {
		t.Fatalf("polishing waiting capsule = %+v", snap.Capsule)
	}
	close(polishRelease)

	<-streamEmitted
	snap = ctrl.Snapshot()
	if snap.Capsule.Phase != domain.CapsulePolishing || snap.Capsule.Stage != domain.StageAIStreaming || snap.Capsule.PartialText != "今天天气" || snap.Capsule.PolishedText != "今天天气" {
		t.Fatalf("polishing streaming capsule = %+v", snap.Capsule)
	}
	close(streamRelease)

	<-injectStarted
	snap = ctrl.Snapshot()
	if snap.Capsule.Phase != domain.CapsuleInjecting || snap.Capsule.Stage != domain.StageInjecting || snap.Capsule.PartialText != "今天天气不错。" {
		t.Fatalf("injecting capsule = %+v", snap.Capsule)
	}
	close(injectRelease)

	out := <-done
	if out.err != nil || !out.outcome.Injected || out.outcome.Copied || out.res.FinalText != "今天天气不错。" {
		t.Fatalf("unexpected compute outcome: %+v", out)
	}
	if cs := ctrl.Snapshot().Capsule; cs.Phase != domain.CapsuleSuccess || cs.PartialText != "今天天气不错。" {
		t.Fatalf("expected CapsuleSuccess with FinalText immediately after completion, got %+v", cs)
	}

	// Capsule auto-resets to Idle after successResetDelay.
	awaitPhase(t, sub, domain.CapsuleIdle)

	page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{Limit: 10})
	if err != nil || len(page.Entries) != 1 {
		t.Fatalf("history = %+v err=%v", page, err)
	}
	entry := page.Entries[0]
	if entry.OutputStatus != domain.OutputInserted || entry.OutputMessage.Key != "" || entry.ProcessedText != "今天天气不错。" || entry.RawText != "今天天气不错" {
		t.Fatalf("unexpected history entry: %+v", entry)
	}
}

func TestRemoteComputeWithInjectFallbackRecoveryAndSelfApp(t *testing.T) {
	t.Run("paste_unconfirmed_copies_and_shows_recovery_bar", func(t *testing.T) {
		native := &fakeNative{
			activeApp: domain.ActiveAppContext{AppName: "Safari", BundleID: "com.apple.Safari", ProcessID: 321},
			clipboard: "old",
		}
		engine := &fakeSTTEngine{
			id: domain.STTAppleSpeech,
			fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: "帮我记一下这件事", Language: "zh"}, nil
			},
		}
		ctrl, sub := dictationFixture(t, Deps{
			Audio:             &fakeAudio{},
			Native:            native,
			SuccessResetDelay: 30 * time.Millisecond,
			ErrorResetDelay:   30 * time.Millisecond,
		}, engine, func(*domain.Settings) {})

		res, outcome, err := ctrl.RemoteComputeWithInject(t.Context(), domain.ComputeRequest{
			DeviceName: "Apple Watch",
			Audio:      &domain.AudioBuffer{Duration: time.Second},
		}, func(context.Context, string) (domain.InjectionResult, error) {
			return domain.InjectionResult{Status: domain.OutputFailed}, domain.ErrPasteUnconfirmed
		})
		if err != nil || outcome.Injected || !outcome.Copied || res.FinalText != "帮我记一下这件事" {
			t.Fatalf("unexpected outcome: res=%+v outcome=%+v err=%v", res, outcome, err)
		}

		native.mu.Lock()
		clip := native.clipboard
		native.mu.Unlock()
		if clip != "帮我记一下这件事" {
			t.Fatalf("clipboard = %q, want fallback text", clip)
		}

		snap := ctrl.Snapshot()
		if snap.Capsule.Phase != domain.CapsuleError || !snap.Capsule.NeedsManualCopy || !snap.Capsule.CopiedToClipboard || snap.Capsule.ResultText != "帮我记一下这件事" {
			t.Fatalf("recovery bar capsule = %+v", snap.Capsule)
		}

		// Recovery bar stays visible (does not auto-reset after ErrorResetDelay).
		time.Sleep(60 * time.Millisecond)
		if !ctrl.Snapshot().Capsule.NeedsManualCopy {
			t.Fatal("recovery bar unexpectedly auto-dismissed")
		}

		page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{Limit: 10})
		if err != nil || len(page.Entries) != 1 || page.Entries[0].OutputStatus != domain.OutputCopied || page.Entries[0].OutputMessage.Key != "history.outputStatus.copied" {
			t.Fatalf("unexpected history: %+v err=%v", page, err)
		}

		// User clicks "Insert here" on the recovery bar -> inserts and resets to Idle.
		if err := ctrl.InsertCapsuleResultHere(t.Context()); err != nil {
			t.Fatalf("InsertCapsuleResultHere: %v", err)
		}
		awaitPhase(t, sub, domain.CapsuleIdle)
	})

	t.Run("self_app_frontmost_skips_paste_and_recovers", func(t *testing.T) {
		native := &fakeNative{
			activeApp: domain.ActiveAppContext{AppName: "Mypeless", BundleID: "dev.ybbapp.mypeless", ProcessID: 999},
		}
		engine := &fakeSTTEngine{
			id: domain.STTAppleSpeech,
			fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: "Mypeless 前台测试", Language: "zh"}, nil
			},
		}
		ctrl, _ := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: native}, engine, func(*domain.Settings) {})

		injectCalled := false
		_, outcome, err := ctrl.RemoteComputeWithInject(t.Context(), domain.ComputeRequest{
			DeviceName: "Apple Watch",
			Audio:      &domain.AudioBuffer{Duration: time.Second},
		}, func(context.Context, string) (domain.InjectionResult, error) {
			injectCalled = true
			return domain.InjectionResult{Status: domain.OutputInserted}, nil
		})
		if err != nil || injectCalled || outcome.Injected || !outcome.Copied {
			t.Fatalf("self app should copy+recover without pasting: injectCalled=%v outcome=%+v err=%v", injectCalled, outcome, err)
		}
		snap := ctrl.Snapshot().Capsule
		if snap.Phase != domain.CapsuleError || !snap.NeedsManualCopy || !snap.CopiedToClipboard || snap.ResultText != "Mypeless 前台测试" {
			t.Fatalf("recovery capsule = %+v", snap)
		}
		page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{Limit: 10})
		if err != nil || len(page.Entries) != 1 || page.Entries[0].OutputStatus != domain.OutputCopied {
			t.Fatalf("unexpected history: %+v err=%v", page, err)
		}
	})

	t.Run("secure_field_never_writes_clipboard_and_marks_failed", func(t *testing.T) {
		native := &fakeNative{
			activeApp: domain.ActiveAppContext{AppName: "Safari", BundleID: "com.apple.Safari", ProcessID: 321},
			clipboard: "untouched",
		}
		engine := &fakeSTTEngine{
			id: domain.STTAppleSpeech,
			fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: "secret note", Language: "en"}, nil
			},
		}
		ctrl, _ := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: native}, engine, func(*domain.Settings) {})

		_, outcome, err := ctrl.RemoteComputeWithInject(t.Context(), domain.ComputeRequest{
			DeviceName: "Apple Watch",
			Audio:      &domain.AudioBuffer{Duration: time.Second},
		}, func(context.Context, string) (domain.InjectionResult, error) {
			return domain.InjectionResult{Status: domain.OutputFailed}, domain.ErrSecureField
		})
		if err != nil || outcome.Injected || outcome.Copied || !errors.Is(outcome.Err, domain.ErrSecureField) {
			t.Fatalf("secure field outcome = %+v err=%v", outcome, err)
		}
		native.mu.Lock()
		clip := native.clipboard
		native.mu.Unlock()
		if clip != "untouched" {
			t.Fatalf("secure field leaked into clipboard: %q", clip)
		}
		snap := ctrl.Snapshot().Capsule
		if snap.Phase != domain.CapsuleError || !snap.NeedsManualCopy || snap.CopiedToClipboard || snap.Message.Key != "capsule.errors.secure_field" {
			t.Fatalf("secure field recovery capsule = %+v", snap)
		}
		page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{Limit: 10})
		if err != nil || len(page.Entries) != 1 || page.Entries[0].OutputStatus != domain.OutputFailed {
			t.Fatalf("unexpected history: %+v err=%v", page, err)
		}
	})

	t.Run("clipboard_write_error_marks_failed_without_copied", func(t *testing.T) {
		native := &fakeNative{
			activeApp:    domain.ActiveAppContext{AppName: "Notes", BundleID: "com.apple.Notes", ProcessID: 12},
			clipboardErr: errors.New("pasteboard busy"),
		}
		engine := &fakeSTTEngine{
			id: domain.STTAppleSpeech,
			fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: "clipboard error", Language: "en"}, nil
			},
		}
		ctrl, _ := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: native}, engine, func(*domain.Settings) {})

		_, outcome, err := ctrl.RemoteComputeWithInject(t.Context(), domain.ComputeRequest{
			DeviceName: "Apple Watch",
			Audio:      &domain.AudioBuffer{Duration: time.Second},
		}, func(context.Context, string) (domain.InjectionResult, error) {
			return domain.InjectionResult{Status: domain.OutputFailed}, domain.ErrPasteUnconfirmed
		})
		if err != nil || outcome.Injected || outcome.Copied {
			t.Fatalf("clipboard failure outcome = %+v err=%v", outcome, err)
		}
		snap := ctrl.Snapshot().Capsule
		if snap.Phase != domain.CapsuleError || !snap.NeedsManualCopy || snap.CopiedToClipboard || snap.ResultText != "clipboard error" {
			t.Fatalf("clipboard failure capsule = %+v", snap)
		}
		page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{Limit: 10})
		if err != nil || len(page.Entries) != 1 || page.Entries[0].OutputStatus != domain.OutputFailed {
			t.Fatalf("unexpected history: %+v err=%v", page, err)
		}
	})
}

func TestRemoteComputeWithInjectDuringLocalRecordingDoesNotInterfere(t *testing.T) {
	native := &fakeNative{
		activeApp: domain.ActiveAppContext{AppName: "Notes", BundleID: "com.apple.Notes", ProcessID: 44},
	}
	engine := &fakeSTTEngine{
		id: domain.STTAppleSpeech,
		fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			return domain.Transcription{Text: "并发手表输入", Language: "zh"}, nil
		},
	}
	ctrl, _ := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: native}, engine, func(*domain.Settings) {})

	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	before := ctrl.Snapshot().Capsule

	res, outcome, err := ctrl.RemoteComputeWithInject(t.Context(), domain.ComputeRequest{
		DeviceName: "Apple Watch",
		Audio:      &domain.AudioBuffer{Duration: time.Second},
	}, func(context.Context, string) (domain.InjectionResult, error) {
		return domain.InjectionResult{Status: domain.OutputInserted}, nil
	})
	if err != nil || !outcome.Injected || res.FinalText != "并发手表输入" {
		t.Fatalf("concurrent remote inject failed: res=%+v outcome=%+v err=%v", res, outcome, err)
	}

	after := ctrl.Snapshot().Capsule
	if after.Phase != before.Phase || after.Message.Key != before.Message.Key || after.AudioSource != before.AudioSource {
		t.Fatalf("concurrent remote inject mutated local capsule: before=%+v after=%+v", before, after)
	}
	page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{Limit: 10})
	if err != nil || len(page.Entries) != 1 || page.Entries[0].OutputStatus != domain.OutputInserted {
		t.Fatalf("unexpected history: %+v err=%v", page, err)
	}
	if err := ctrl.CancelRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
}
