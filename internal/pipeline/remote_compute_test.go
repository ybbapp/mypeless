package pipeline

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/canvas"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/phonemic"
	"github.com/ybbapp/mypeless/internal/profile"
	"github.com/ybbapp/mypeless/internal/stt"
)

var (
	_ phonemic.RemoteSharedStreamBackend = (*Controller)(nil)
	_ phonemic.ComputeBackend            = (*Controller)(nil)
	_ phonemic.RemoteCapsuleNotifier     = (*Controller)(nil)
	_ phonemic.RemoteInjectBackend       = (*Controller)(nil)
	_ phonemic.RemotePreviewBackend      = (*Controller)(nil)
	_ phonemic.RemoteStreamBackend       = (*Controller)(nil)
)

func TestComputeTelemetry(t *testing.T) {
	c := &Controller{deps: Deps{LLM: &fakePolishClient{}}}
	c.snapshot.Settings = domain.Settings{AutoPolish: true, STT: domain.STTConfig{Provider: domain.STTSGLangOmni}, LLM: domain.LLMConfig{Provider: "codex", Model: "gpt-6-luna"}}
	got := c.ComputeTelemetry()
	if got.STTProvider != domain.STTSGLangOmni || got.STTModel != "Qwen3-ASR-1.7B-4bit" || got.STTLabel != "sglang-omni · Qwen3-ASR 1.7B" || got.AISessionCachePct != -1 {
		t.Fatal(got)
	}
	if !got.AIEnabled || !got.AIConfigured || got.AIProvider != "Codex" || got.AIModel != "GPT-6 Luna" || got.AIModelFull != "GPT-6 Luna · Codex" {
		t.Fatal(got)
	}
	c.snapshot.Settings.STT.Provider = domain.STTOpenAI
	c.snapshot.Capsule = domain.CapsuleState{Phase: domain.CapsuleTranscribing, Stage: domain.StageSTTWaiting, StageDetail: "OpenAI",
		Canvas: &domain.SubtitleCanvas{AgentStatus: domain.AgentCanvasStatus{TurnCount: 3, ContextTokens: 345, CacheHitPct: 0}}}
	got = c.ComputeTelemetry()
	if got.STTLabel != "OpenAI · Whisper" || got.STTModel != "whisper-1" || got.CapsulePhase != "transcribing" || got.CapsuleStage != "stt_waiting" || got.CapsuleStageDetail != "OpenAI" {
		t.Fatal(got)
	}
	if got.AISessionTurns != 3 || got.AISessionInputTokens != 345 || got.AISessionCachePct != 0 {
		t.Fatal(got)
	}
}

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
		if err != nil || result.RawText != raw || result.PolishedText != corrected || result.FinalText != corrected || result.AIModel != "model · oMLX" || result.STTModel != "Apple Speech" {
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

		native.mu.Lock()
		native.clipboard = "untouched-clip"
		native.mu.Unlock()
		res, outcome, err := ctrl.RemoteComputeWithInject(t.Context(), domain.ComputeRequest{
			DeviceName: "Apple Watch",
			Audio:      &domain.AudioBuffer{Duration: time.Second},
		}, func(context.Context, string) (domain.InjectionResult, error) {
			return domain.InjectionResult{Status: domain.OutputFailed}, domain.ErrPasteUnconfirmed
		})
		if err != nil || outcome.Injected || outcome.Copied || res.FinalText != "帮我记一下这件事" {
			t.Fatalf("unexpected outcome: res=%+v outcome=%+v err=%v", res, outcome, err)
		}

		native.mu.Lock()
		clip := native.clipboard
		native.mu.Unlock()
		if clip != "untouched-clip" {
			t.Fatalf("clipboard was polluted = %q, want untouched", clip)
		}

		snap := ctrl.Snapshot()
		if snap.Capsule.Phase != domain.CapsuleIdle || !snap.Recovery.Visible || snap.Recovery.Text != "帮我记一下这件事" || snap.Recovery.Reason != domain.RecoveryReasonUnconfirmed {
			t.Fatalf("recovery dock = %+v capsule = %+v", snap.Recovery, snap.Capsule)
		}

		// Recovery dock stays visible (does not auto-reset after ErrorResetDelay).
		time.Sleep(60 * time.Millisecond)
		if !ctrl.Snapshot().Recovery.Visible {
			t.Fatal("recovery dock unexpectedly auto-dismissed")
		}

		page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{Limit: 10})
		if err != nil || len(page.Entries) != 1 || page.Entries[0].OutputStatus != domain.OutputFailed {
			t.Fatalf("unexpected history: %+v err=%v", page, err)
		}

		// User clicks Copy on the recovery dock -> writes clipboard, then Dismiss closes it.
		if err := ctrl.CopyRecoveryResult(t.Context()); err != nil {
			t.Fatalf("CopyRecoveryResult: %v", err)
		}
		native.mu.Lock()
		clip = native.clipboard
		native.mu.Unlock()
		if clip != "帮我记一下这件事" {
			t.Fatalf("clipboard after CopyRecoveryResult = %q", clip)
		}
		if err := ctrl.DismissRecovery(t.Context()); err != nil {
			t.Fatalf("DismissRecovery: %v", err)
		}
		waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool { return !s.Recovery.Visible })
	})

	t.Run("self_app_frontmost_skips_paste_and_recovers", func(t *testing.T) {
		native := &fakeNative{
			activeApp: domain.ActiveAppContext{AppName: "Mypeless", BundleID: "dev.ybbapp.mypeless", ProcessID: 999},
			clipboard: "keep-self",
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
		if err != nil || injectCalled || outcome.Injected || outcome.Copied || !errors.Is(outcome.Err, domain.ErrNoEditableField) {
			t.Fatalf("self app should enter recovery dock without pasting/copying: injectCalled=%v outcome=%+v err=%v", injectCalled, outcome, err)
		}
		snap := ctrl.Snapshot()
		if snap.Capsule.Phase != domain.CapsuleIdle || !snap.Recovery.Visible || snap.Recovery.Text != "Mypeless 前台测试" || snap.Recovery.Reason != domain.RecoveryReasonNoEditable {
			t.Fatalf("recovery = %+v capsule = %+v", snap.Recovery, snap.Capsule)
		}
		page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{Limit: 10})
		if err != nil || len(page.Entries) != 1 || page.Entries[0].OutputStatus != domain.OutputFailed {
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
		snap := ctrl.Snapshot()
		if snap.Capsule.Phase != domain.CapsuleIdle || !snap.Recovery.Visible || snap.Recovery.Reason != domain.RecoveryReasonSecureField || snap.Recovery.Text != "secret note" {
			t.Fatalf("secure field recovery = %+v capsule = %+v", snap.Recovery, snap.Capsule)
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
		snap := ctrl.Snapshot()
		if snap.Capsule.Phase != domain.CapsuleIdle || !snap.Recovery.Visible || snap.Recovery.Text != "clipboard error" {
			t.Fatalf("recovery = %+v capsule = %+v", snap.Recovery, snap.Capsule)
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

type watchStreamingSTTEngine struct {
	id                 domain.STTProvider
	partials           []string
	finalText          string
	language           string
	batchCalls         atomic.Int32
	incrementalCalls   atomic.Int32
	pushedChunks       atomic.Int32
	onFirstPush        chan struct{}
	firstPushOnce      sync.Once
}

func (e *watchStreamingSTTEngine) ID() domain.STTProvider       { return e.id }
func (e *watchStreamingSTTEngine) Name() string                 { return "Watch Stream STT" }
func (e *watchStreamingSTTEngine) RequiresAPIKey() bool         { return false }
func (e *watchStreamingSTTEngine) SupportedLanguages() []string { return []string{"zh", "en"} }
func (e *watchStreamingSTTEngine) TestConnection(context.Context, domain.STTConfig) error {
	return nil
}
func (e *watchStreamingSTTEngine) Transcribe(_ context.Context, _ domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
	e.batchCalls.Add(1)
	return domain.Transcription{Text: e.finalText, Language: e.language}, nil
}

func (e *watchStreamingSTTEngine) StartStream(_ context.Context, _ domain.TranscribeOptions, publish func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
	return &watchStreamingSTTSession{engine: e, publish: publish}, nil
}

type watchStreamingSTTSession struct {
	engine  *watchStreamingSTTEngine
	publish func(domain.PartialTranscript)
	idx     int
}

func (s *watchStreamingSTTSession) PushAudio(_ domain.AudioChunk) error {
	s.engine.pushedChunks.Add(1)
	if s.idx < len(s.engine.partials) {
		text := s.engine.partials[s.idx]
		s.idx++
		s.publish(domain.PartialTranscript{Text: text, Language: s.engine.language})
	}
	if s.engine.onFirstPush != nil {
		s.engine.firstPushOnce.Do(func() { close(s.engine.onFirstPush) })
	}
	return nil
}

func (s *watchStreamingSTTSession) Finish(_ context.Context) (domain.Transcription, error) {
	return domain.Transcription{Text: s.engine.finalText, Language: s.engine.language}, nil
}

func (s *watchStreamingSTTSession) FinishIncremental(_ context.Context) (domain.Transcription, bool, error) {
	s.engine.incrementalCalls.Add(1)
	return domain.Transcription{Text: s.engine.finalText, Language: s.engine.language}, true, nil
}

func (s *watchStreamingSTTSession) Cancel() error { return nil }

func makeSinePCM16(sampleRate, count int, amplitude float64) []byte {
	out := make([]byte, count*2)
	for i := range count {
		v := int16(amplitude * 32767 * math.Sin(2*math.Pi*440*float64(i)/float64(sampleRate)))
		binary.LittleEndian.PutUint16(out[i*2:], uint16(v))
	}
	return out
}

func TestRemoteStreamLiveWaveformPartialsPolishAndInject(t *testing.T) {
	firstPush := make(chan struct{})
	engine := &watchStreamingSTTEngine{
		id:          domain.STTSGLangOmni,
		partials:    []string{"今天", "今天天气不错"},
		finalText:   "今天天气不错",
		language:    "zh",
		onFirstPush: firstPush,
	}
	llmStub := &streamingAIStub{
		stream: func(_ context.Context, _ domain.LLMConfig, _, _ string, delta func(string)) (string, error) {
			delta("今天天气")
			delta("真不错。")
			return "今天天气真不错。", nil
		},
	}
	native := &fakeNative{
		activeApp: domain.ActiveAppContext{AppName: "Notes", BundleID: "com.apple.Notes", ProcessID: 888},
	}
	ctrl, sub := dictationFixture(t, Deps{
		Audio:             &fakeAudio{},
		Native:            native,
		LLM:               llmStub,
		SuccessResetDelay: 60 * time.Millisecond,
	}, engine, func(settings *domain.Settings) {
		settings.STT = domain.STTConfig{Provider: domain.STTSGLangOmni, Model: "Qwen3-ASR"}
		settings.AutoPolish = true
		settings.LiveStreaming = true
		settings.DisablePolishFastPath = true
		settings.LLM = domain.LLMConfig{Provider: "omlx", Model: "qwen3-8b"}
	})

	chunks := make(chan []byte, 8)
	var watchPartialsMu sync.Mutex
	var watchPartials []string
	var injectedText string

	type streamOut struct {
		res     domain.ComputeResult
		outcome domain.RemoteInjectOutcome
		err     error
	}
	done := make(chan streamOut, 1)
	go func() {
		res, outcome, err := ctrl.RunRemoteStream(
			t.Context(),
			domain.ComputeRequest{
				DeviceName: "Apple Watch",
				AppName:    "Mypeless Watch",
				SessionID:  "watch-stream-1",
			},
			domain.AudioFormat{SampleRate: 16000, Channels: 1},
			chunks,
			func(text string) {
				watchPartialsMu.Lock()
				watchPartials = append(watchPartials, text)
				watchPartialsMu.Unlock()
			},
			func(_ context.Context, text string) (domain.InjectionResult, error) {
				injectedText = text
				return domain.InjectionResult{Status: domain.OutputInserted}, nil
			},
		)
		done <- streamOut{res, outcome, err}
	}()

	// Desktop capsule enters normal listening mode (not passive watchListening) with watchMic route.
	cs := awaitPhase(t, sub, domain.CapsuleListening)
	if cs.Message.Key != "capsule.listening" || cs.AudioSource != "watch" || cs.Mode != domain.HotkeyPTT {
		t.Fatalf("listening capsule = %+v", cs)
	}

	// Push audible 120ms PCM frames -> live waveform levels + live streaming partials.
	pcm1 := makeSinePCM16(16000, 1920, 0.35)
	pcm2 := makeSinePCM16(16000, 1920, 0.45)
	chunks <- pcm1
	<-firstPush
	chunks <- pcm2

	deadline := time.Now().Add(2 * time.Second)
	sawLevels := false
	sawPartial := false
	for time.Now().Before(deadline) {
		snap := ctrl.Snapshot().Capsule
		if len(snap.Levels) > 0 && slices.Max(snap.Levels) > 0.1 {
			sawLevels = true
		}
		if snap.PartialText == "今天天气不错" {
			sawPartial = true
		}
		if sawLevels && sawPartial {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !sawLevels || !sawPartial {
		t.Fatalf("expected live levels and partial text, got capsule=%+v", ctrl.Snapshot().Capsule)
	}

	// Watch sends stop -> close chunks.
	close(chunks)
	out := <-done
	if out.err != nil || !out.outcome.Injected || out.outcome.Copied || out.res.RawText != "今天天气不错" || out.res.FinalText != "今天天气真不错。" || injectedText != "今天天气真不错。" {
		t.Fatalf("unexpected stream outcome: %+v injected=%q", out, injectedText)
	}
	if engine.incrementalCalls.Load() != 1 || engine.batchCalls.Load() != 0 {
		t.Fatalf("expected FinishIncremental without batch fallback: inc=%d batch=%d", engine.incrementalCalls.Load(), engine.batchCalls.Load())
	}

	watchPartialsMu.Lock()
	gotPartials := slices.Clone(watchPartials)
	watchPartialsMu.Unlock()
	if !slices.Contains(gotPartials, "今天") || !slices.Contains(gotPartials, "今天天气不错") {
		t.Fatalf("expected watch partial callbacks, got %v", gotPartials)
	}

	// Capsule resets cleanly to Idle and preserves single history write.
	awaitPhase(t, sub, domain.CapsuleIdle)
	page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{Limit: 10})
	if err != nil || len(page.Entries) != 1 {
		t.Fatalf("history = %+v err=%v", page, err)
	}
	entry := page.Entries[0]
	if entry.OutputStatus != domain.OutputInserted || entry.RawText != "今天天气不错" || entry.ProcessedText != "今天天气真不错。" || entry.PolishStatus != domain.PolishDone || entry.AppName != "Notes" {
		t.Fatalf("unexpected history entry: %+v", entry)
	}
}

func TestRemoteStreamWithLiveCanvasAndPaperEdit(t *testing.T) {
	firstPush := make(chan struct{})
	engine := &watchStreamingSTTEngine{
		id:          domain.STTSGLangOmni,
		partials:    []string{"我想测试实时画布"},
		finalText:   "我想测试实时画布",
		language:    "zh",
		onFirstPush: firstPush,
	}
	driver := &fakeCanvasDriverSession{
		name: "api",
		runTurn: func(ctx context.Context, turn canvas.DeltaTurn, onTool canvas.ToolCallHandler) (canvas.TurnMeta, error) {
			if len(turn.Segments) > 0 {
				seg := turn.Segments[0]
				args, _ := json.Marshal(map[string]any{
					"ops": []map[string]any{{
						"seg_id":       seg.ID,
						"op":           "replace",
						"display_text": "我想测试实时画布。",
					}},
				})
				_, _ = onTool(ctx, "edit_subtitle_canvas", args)
			}
			return canvas.TurnMeta{Driver: "api"}, nil
		},
	}
	native := &fakeNative{
		activeApp: domain.ActiveAppContext{AppName: "Notes", BundleID: "com.apple.Notes", ProcessID: 512},
	}
	ctrl, sub := dictationFixture(t, Deps{
		Audio:  &fakeAudio{},
		Native: native,
		LLM:    &fakePolishClient{},
		CanvasDriverFactory: func(_ context.Context, _ canvas.SessionInit) (canvas.DriverSession, error) {
			return driver, nil
		},
		CanvasTickInterval: 20 * time.Millisecond,
		SuccessResetDelay:  50 * time.Millisecond,
	}, engine, func(settings *domain.Settings) {
		settings.STT = domain.STTConfig{Provider: domain.STTSGLangOmni, Model: "Qwen3-ASR"}
		settings.AutoPolish = true
		settings.LiveStreaming = true
		settings.LLM = domain.LLMConfig{Provider: "omlx", Model: "qwen3-8b"}
	})

	chunks := make(chan []byte, 4)
	type streamOut struct {
		res     domain.ComputeResult
		outcome domain.RemoteInjectOutcome
		err     error
	}
	done := make(chan streamOut, 1)
	go func() {
		res, outcome, err := ctrl.RunRemoteStream(
			t.Context(),
			domain.ComputeRequest{DeviceName: "Apple Watch", SessionID: "watch-canvas-1"},
			domain.AudioFormat{SampleRate: 16000, Channels: 1},
			chunks,
			nil,
			func(_ context.Context, text string) (domain.InjectionResult, error) {
				return domain.InjectionResult{Status: domain.OutputInserted}, nil
			},
		)
		done <- streamOut{res, outcome, err}
	}()

	awaitPhase(t, sub, domain.CapsuleListening)
	chunks <- makeSinePCM16(16000, 1920, 0.3)
	<-firstPush

	deadline := time.Now().Add(2 * time.Second)
	sawCanvas := false
	for time.Now().Before(deadline) {
		if cSnap := ctrl.Snapshot().Capsule.Canvas; cSnap != nil && len(cSnap.Segments) > 0 {
			sawCanvas = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !sawCanvas {
		t.Fatalf("expected Live Canvas to activate during Watch stream, capsule=%+v", ctrl.Snapshot().Capsule)
	}

	// User edits typewriter paper live on desktop during Watch stream.
	if err := ctrl.ApplyLivePaperEdit(t.Context(), "手动修改后的实时画布"); err != nil {
		t.Fatalf("ApplyLivePaperEdit: %v", err)
	}

	close(chunks)
	out := <-done
	if out.err != nil || !out.outcome.Injected || !strings.Contains(out.res.FinalText, "手动修改后的实时画布") {
		t.Fatalf("unexpected canvas paper edit outcome: %+v", out)
	}
	awaitPhase(t, sub, domain.CapsuleIdle)
}

func TestRemoteStreamSilentCancelDesktopCancelAndRecoveryBar(t *testing.T) {
	t.Run("watch_silent_cancel_reclaims_capsule_to_idle", func(t *testing.T) {
		engine := &watchStreamingSTTEngine{id: domain.STTSGLangOmni, finalText: "不应注入", language: "zh"}
		ctrl, sub := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: &fakeNative{}}, engine, func(settings *domain.Settings) {
			settings.STT = domain.STTConfig{Provider: domain.STTSGLangOmni}
		})

		ctx, cancel := context.WithCancel(t.Context())
		chunks := make(chan []byte, 4)
		injected := false
		done := make(chan error, 1)
		go func() {
			_, _, err := ctrl.RunRemoteStream(ctx, domain.ComputeRequest{DeviceName: "Apple Watch", SessionID: "s-cancel"}, domain.AudioFormat{SampleRate: 16000, Channels: 1}, chunks, nil, func(context.Context, string) (domain.InjectionResult, error) {
				injected = true
				return domain.InjectionResult{Status: domain.OutputInserted}, nil
			})
			done <- err
		}()

		awaitPhase(t, sub, domain.CapsuleListening)
		cancel()
		err := <-done
		if !errors.Is(err, context.Canceled) || injected {
			t.Fatalf("expected canceled without inject: err=%v injected=%v", err, injected)
		}
		awaitPhase(t, sub, domain.CapsuleIdle)
		page, _ := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{Limit: 5})
		if len(page.Entries) != 0 {
			t.Fatalf("cancelled stream must not write history: %+v", page.Entries)
		}
	})

	t.Run("desktop_cancel_stops_watch_stream", func(t *testing.T) {
		engine := &watchStreamingSTTEngine{id: domain.STTSGLangOmni, finalText: "桌面取消", language: "zh"}
		ctrl, sub := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: &fakeNative{}, CancelResetDelay: 40 * time.Millisecond}, engine, func(settings *domain.Settings) {
			settings.STT = domain.STTConfig{Provider: domain.STTSGLangOmni}
		})

		chunks := make(chan []byte, 4)
		done := make(chan error, 1)
		go func() {
			_, _, err := ctrl.RunRemoteStream(t.Context(), domain.ComputeRequest{DeviceName: "Apple Watch", SessionID: "s-desk-cancel"}, domain.AudioFormat{SampleRate: 16000, Channels: 1}, chunks, nil, nil)
			done <- err
		}()

		awaitPhase(t, sub, domain.CapsuleListening)
		if err := ctrl.CancelRecording(t.Context()); err != nil {
			t.Fatalf("CancelRecording: %v", err)
		}
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled on desktop cancel, got %v", err)
		}
		awaitPhase(t, sub, domain.CapsuleIdle)
	})

	t.Run("inject_failure_copies_and_shows_recovery_bar", func(t *testing.T) {
		native := &fakeNative{
			activeApp: domain.ActiveAppContext{AppName: "Safari", BundleID: "com.apple.Safari", ProcessID: 321},
			clipboard: "old",
		}
		engine := &watchStreamingSTTEngine{id: domain.STTSGLangOmni, finalText: "流式恢复条测试", language: "zh"}
		ctrl, sub := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: native, SuccessResetDelay: 30 * time.Millisecond}, engine, func(settings *domain.Settings) {
			settings.STT = domain.STTConfig{Provider: domain.STTSGLangOmni}
		})

		chunks := make(chan []byte, 2)
		chunks <- makeSinePCM16(16000, 1920, 0.2)
		close(chunks)

		res, outcome, err := ctrl.RunRemoteStream(
			t.Context(),
			domain.ComputeRequest{DeviceName: "Apple Watch", SessionID: "s-recover"},
			domain.AudioFormat{SampleRate: 16000, Channels: 1},
			chunks,
			nil,
			func(context.Context, string) (domain.InjectionResult, error) {
				return domain.InjectionResult{Status: domain.OutputFailed}, domain.ErrPasteUnconfirmed
			},
		)
		if err != nil || outcome.Injected || outcome.Copied || res.FinalText != "流式恢复条测试" {
			t.Fatalf("unexpected recovery outcome: res=%+v outcome=%+v err=%v", res, outcome, err)
		}
		snap := ctrl.Snapshot()
		if snap.Capsule.Phase != domain.CapsuleIdle || !snap.Recovery.Visible || snap.Recovery.Text != "流式恢复条测试" || snap.Recovery.Reason != domain.RecoveryReasonUnconfirmed {
			t.Fatalf("expected bottom-left recovery dock, got recovery=%+v capsule=%+v", snap.Recovery, snap.Capsule)
		}
		if err := ctrl.DismissRecovery(t.Context()); err != nil {
			t.Fatalf("DismissRecovery: %v", err)
		}
		waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool { return !s.Recovery.Visible })
	})
}

func TestRemoteStreamDuringLocalRecordingDoesNotInterfere(t *testing.T) {
	native := &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Notes", BundleID: "com.apple.Notes", ProcessID: 44}}
	engine := &watchStreamingSTTEngine{id: domain.STTSGLangOmni, finalText: "并发流式手表", language: "zh"}
	ctrl, _ := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: native}, engine, func(settings *domain.Settings) {
		settings.STT = domain.STTConfig{Provider: domain.STTSGLangOmni}
	})

	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	before := ctrl.Snapshot().Capsule

	chunks := make(chan []byte, 2)
	chunks <- makeSinePCM16(16000, 1920, 0.25)
	close(chunks)
	res, outcome, err := ctrl.RunRemoteStream(
		t.Context(),
		domain.ComputeRequest{DeviceName: "Apple Watch", SessionID: "s-concurrent"},
		domain.AudioFormat{SampleRate: 16000, Channels: 1},
		chunks,
		nil,
		func(context.Context, string) (domain.InjectionResult, error) {
			return domain.InjectionResult{Status: domain.OutputInserted}, nil
		},
	)
	if err != nil || !outcome.Injected || res.FinalText != "并发流式手表" {
		t.Fatalf("concurrent stream failed: res=%+v outcome=%+v err=%v", res, outcome, err)
	}
	after := ctrl.Snapshot().Capsule
	if after.Phase != before.Phase || after.Message.Key != before.Message.Key || after.AudioSource != before.AudioSource {
		t.Fatalf("concurrent watch stream mutated local capsule: before=%+v after=%+v", before, after)
	}
	if err := ctrl.CancelRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestRemotePreviewTranscribeUsesControllerSTTAndSkipsHistory(t *testing.T) {
	t.Run("sglang_omni_during_local_recording", func(t *testing.T) {
		dir := t.TempDir()
		words, err := stt.OpenVocabulary(filepath.Join(dir, "vocab.json"))
		if err != nil {
			t.Fatal(err)
		}
		if err := words.SetWord("Mypeless", true); err != nil {
			t.Fatal(err)
		}
		var gotOpts domain.TranscribeOptions
		var gotDuration time.Duration
		engine := &fakeSTTEngine{
			id: domain.STTSGLangOmni,
			fn: func(_ context.Context, audio domain.AudioBuffer, opts domain.TranscribeOptions) (domain.Transcription, error) {
				gotDuration = audio.Duration
				gotOpts = opts
				return domain.Transcription{Text: "本地实时预览字幕", Language: "zh"}, nil
			},
		}
		llmCalls := 0
		client := &fakePolishClient{polish: func(context.Context, domain.PolishRequest) (string, error) {
			llmCalls++
			return "should-not-run", nil
		}}
		native := &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Notes"}, clipboard: "original"}
		ctrl, _ := dictationFixture(t, Deps{
			Audio:      &fakeAudio{},
			Native:     native,
			Vocabulary: words,
			LLM:        client,
		}, engine, func(settings *domain.Settings) {
			settings.STT = domain.STTConfig{
				Provider: domain.STTSGLangOmni,
				Model:    "Qwen3-ASR-0.6B-8bit",
				Language: "zh",
			}
			settings.AutoPolish = true
			settings.DisablePolishFastPath = true
			settings.LLM = domain.LLMConfig{Provider: "omlx", Model: "qwen3-8b"}
		})

		if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		before := ctrl.Snapshot()

		text, err := ctrl.RemotePreviewTranscribe(t.Context(), domain.AudioBuffer{
			Format:   domain.AudioFormat{SampleRate: 16000, Channels: 1},
			Samples:  []float32{0.1, -0.1, 0.2, -0.2},
			Duration: 1500 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("RemotePreviewTranscribe(sglang_omni): %v", err)
		}
		if text != "本地实时预览字幕" {
			t.Fatalf("preview text = %q, want 本地实时预览字幕", text)
		}
		if gotDuration != 1500*time.Millisecond || gotOpts.Config.Provider != domain.STTSGLangOmni || gotOpts.Config.Model != "Qwen3-ASR-0.6B-8bit" || gotOpts.Config.Language != "zh" {
			t.Fatalf("unexpected transcribe args: duration=%s opts=%+v", gotDuration, gotOpts)
		}
		if !slices.Contains(gotOpts.ContextualStrings, "Mypeless") {
			t.Fatalf("missing vocabulary hints: %v", gotOpts.ContextualStrings)
		}
		if llmCalls != 0 {
			t.Fatalf("preview must not invoke LLM polish, got %d calls", llmCalls)
		}

		page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{Limit: 10})
		if err != nil || len(page.Entries) != 0 {
			t.Fatalf("preview must not write history: page=%+v err=%v", page, err)
		}
		after := ctrl.Snapshot()
		if after.LibraryRevision != before.LibraryRevision || after.Capsule.Phase != before.Capsule.Phase || after.Capsule.PartialText != before.Capsule.PartialText {
			t.Fatalf("preview disturbed desktop state: before=%+v after=%+v", before.Capsule, after.Capsule)
		}
		if err := ctrl.CancelRecording(t.Context()); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("provider_plugin_resolution_and_endpoint_approval", func(t *testing.T) {
		var gotOpts domain.TranscribeOptions
		sttCalls := 0
		engine := &fakeSTTEngine{
			id: domain.STTOpenAI,
			fn: func(_ context.Context, _ domain.AudioBuffer, opts domain.TranscribeOptions) (domain.Transcription, error) {
				sttCalls++
				gotOpts = opts
				return domain.Transcription{Text: "插件供应商实时预览", Language: "en"}, nil
			},
		}
		llmCalls := 0
		client := &fakePolishClient{polish: func(context.Context, domain.PolishRequest) (string, error) {
			llmCalls++
			return "should-not-run", nil
		}}
		ctrl, _ := dictationFixture(t, Deps{
			Audio:  &fakeAudio{},
			Native: &fakeNative{},
			LLM:    client,
		}, engine, func(settings *domain.Settings) {
			settings.AutoPolish = true
			settings.DisablePolishFastPath = true
			settings.LLM = domain.LLMConfig{Provider: "omlx", Model: "qwen3-8b"}
		})

		pluginProfile := domain.ProviderProfile{
			ID:              "groq-plugin",
			PluginID:        "groq",
			Name:            "Groq STT",
			Protocol:        domain.ProtocolOpenAICompatible,
			BaseURL:         "https://api.example.invalid/v1",
			CredentialKey:   "provider.groq-plugin.api_key",
			Capabilities:    []string{"stt"},
			Enabled:         true,
			RequiresAPIKey:  true,
			DefaultSTTModel: "whisper-large-v3-turbo",
			CustomHeaders:   map[string]string{"X-Trace": "preview"},
		}
		// Simulate an unapproved synced plugin provider (unresolved STT fields).
		ctrl.mu.Lock()
		ctrl.snapshot.Settings.Providers = []domain.ProviderProfile{pluginProfile}
		ctrl.snapshot.Settings.STT = domain.STTConfig{
			ProviderID: "groq-plugin",
			Language:   "en",
		}
		ctrl.mu.Unlock()

		audio := domain.AudioBuffer{
			Format:   domain.AudioFormat{SampleRate: 16000, Channels: 1},
			Samples:  []float32{0.2, -0.2},
			Duration: time.Second,
		}
		before := ctrl.Snapshot()

		// Unapproved non-loopback custom endpoint must be blocked before calling STT.
		if _, err := ctrl.RemotePreviewTranscribe(t.Context(), audio); !errors.Is(err, domain.ErrEndpointApprovalRequired) {
			t.Fatalf("expected ErrEndpointApprovalRequired before approval, got %v", err)
		}
		if sttCalls != 0 {
			t.Fatalf("engine called despite unapproved endpoint: %d", sttCalls)
		}

		// Save/approve via UpdateSettings, then verify resolved plugin config & zero side effects.
		approved := ctrl.Snapshot().Settings
		if err := ctrl.UpdateSettings(t.Context(), approved); err != nil {
			t.Fatalf("UpdateSettings: %v", err)
		}
		before = ctrl.Snapshot()
		text, err := ctrl.RemotePreviewTranscribe(t.Context(), audio)
		if err != nil {
			t.Fatalf("RemotePreviewTranscribe(plugin): %v", err)
		}
		if text != "插件供应商实时预览" || sttCalls != 1 || llmCalls != 0 {
			t.Fatalf("unexpected result: text=%q sttCalls=%d llmCalls=%d", text, sttCalls, llmCalls)
		}
		if gotOpts.Config.Provider != domain.STTOpenAI ||
			gotOpts.Config.ProviderID != "groq-plugin" ||
			gotOpts.Config.BaseURL != "https://api.example.invalid/v1" ||
			gotOpts.Config.CredentialKey != "provider.groq-plugin.api_key" ||
			gotOpts.Config.Model != "whisper-large-v3-turbo" ||
			gotOpts.Config.Language != "en" ||
			gotOpts.Config.ProviderOptions.CustomHeaders["X-Trace"] != "preview" {
			t.Fatalf("plugin STT config not resolved properly: %+v", gotOpts.Config)
		}

		page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{Limit: 10})
		if err != nil || len(page.Entries) != 0 {
			t.Fatalf("plugin preview wrote history: page=%+v err=%v", page, err)
		}
		after := ctrl.Snapshot()
		if after.LibraryRevision != before.LibraryRevision || after.Capsule.Phase != domain.CapsuleIdle {
			t.Fatalf("plugin preview disturbed desktop state: beforeRev=%d afterRev=%d capsule=%+v", before.LibraryRevision, after.LibraryRevision, after.Capsule)
		}
	})
}

func TestRemoteComputePhases(t *testing.T) {
	const model = "GPT-6 Luna · Codex"
	engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
		return domain.Transcription{Text: " 原稿 "}, nil
	}}
	var events []string
	stub := &streamingAIStub{stream: func(ctx context.Context, _ domain.LLMConfig, text, target string, delta func(string)) (string, error) {
		events = append(events, "request")
		delta("成稿")
		return "成稿", nil
	}}
	ctrl, _ := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: &fakeNative{}, LLM: stub}, engine, func(settings *domain.Settings) {
		settings.AutoPolish = true
		settings.DisablePolishFastPath = true
		settings.LLM = domain.LLMConfig{Provider: "codex", Model: "gpt-6-luna"}
	})
	req := domain.ComputeRequest{
		Audio:         &domain.AudioBuffer{Duration: time.Second},
		OnTranscribed: func(raw string) { events = append(events, "raw:"+raw) },
		OnPolishing:   func(name string) { events = append(events, "model:"+name) },
		OnDelta:       func(chunk string) { events = append(events, "delta:"+chunk) },
	}
	result, err := ctrl.RemoteCompute(t.Context(), req)
	if err != nil || !slices.Equal(events, []string{"raw:原稿", "model:" + model, "request", "delta:成稿"}) {
		t.Fatal(events, err)
	}
	if !result.Polished || result.RawText != "原稿" || result.FinalText != "成稿" || result.AIModel != model {
		t.Fatal(events, result, err)
	}
	events = nil
	req.SkipPolish = true
	result, err = ctrl.RemoteCompute(t.Context(), req)
	if err != nil || !slices.Equal(events, []string{"raw:原稿"}) || result.Polished || result.AIModel != "" || result.FinalText != "原稿" {
		t.Fatal(events, result, err)
	}
}

func TestRemoteComputeCancelPolishing(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stub := &streamingAIStub{stream: func(llmCtx context.Context, _ domain.LLMConfig, text, target string, delta func(string)) (string, error) {
		delta("首字")
		select {
		case <-llmCtx.Done():
			return "", llmCtx.Err()
		case <-time.After(time.Second):
			t.Fatal("LLM still running after cancellation")
			return "", nil
		}
	}}
	ctrl, _ := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: &fakeNative{}, LLM: stub}, &fakeSTTEngine{id: domain.STTAppleSpeech}, func(settings *domain.Settings) {
		settings.LLM = domain.LLMConfig{Provider: "omlx", Model: "model"}
	})
	result, err := ctrl.RemoteCompute(ctx, domain.ComputeRequest{Text: "原稿", ExplicitPolish: true, OnDelta: func(string) { cancel() }})
	if !errors.Is(err, context.Canceled) || result.Polished {
		t.Fatal(result, err)
	}
}

func TestRemoteSharedStreamReplay(t *testing.T) {
	for _, mode := range []string{"accept", "replay", "repeat", "failed"} {
		t.Run(mode, func(t *testing.T) {
			audio := domain.AudioBuffer{Format: domain.AudioFormat{SampleRate: 16000, Channels: 1}, Samples: []float32{.2, .3, .4, .5}}
			var batch, finish int
			pushed := make(chan struct{}, 2)
			engine := &fakeStreamEngine{fakeSTTEngine: &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(_ context.Context, buf domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
				batch++
				if !slices.Equal(buf.Samples, audio.Samples) {
					t.Fatal(buf)
				}
				if mode == "failed" {
					return domain.Transcription{}, domain.ErrNoSpeech
				}
				return domain.Transcription{Text: "纠正稿"}, nil
			}}, start: func(_ context.Context, _ domain.TranscribeOptions, partial func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
				return &fakeIncrementalStreamSession{fakeStreamSession: fakeStreamSession{push: func(domain.AudioChunk) error {
					partial(domain.PartialTranscript{Text: "初稿"})
					pushed <- struct{}{}
					return nil
				}, cancel: func() {}}, finishInc: func(context.Context) (domain.Transcription, bool, error) {
					finish++
					return domain.Transcription{Text: "初稿"}, true, nil
				}}, nil
			}}
			var passes []bool
			llm := &capturingStreamingLLM{polishStream: func(_ context.Context, _ domain.LLMConfig, req domain.PolishRequest, delta func(string)) (string, error) {
				passes = append(passes, req.CanRequestFullASR)
				if mode == "repeat" || (mode != "accept" && len(passes) == 1) {
					delta("[[")
					delta(domain.FullASRReplayToken[2:])
					return domain.FullASRReplayToken, nil
				}
				delta(req.Text + "。")
				return req.Text + "。", nil
			}}
			ctrl, _ := dictationFixture(t, Deps{LLM: llm, Native: &fakeNative{}, Audio: &fakeAudio{}}, engine, func(s *domain.Settings) {
				s.AutoPolish = true
				s.LiveStreaming = true
				s.LLM = domain.LLMConfig{Provider: "omlx", Model: "model"}
			})
			before := ctrl.Snapshot().Capsule
			chunks := make(chan domain.AudioChunk, 2)
			stream := ctrl.StartSharedStream(chunks)
			if stream == nil {
				t.Fatal("no stream")
			}
			defer stream.Cancel()
			chunks <- domain.AudioChunk{Format: audio.Format, Samples: audio.Samples[:2]}
			awaitValue(t, pushed)
			if text, ok := stream.Preview(); !ok || text != "初稿" || batch != 0 {
				t.Fatal(text, ok, batch)
			}
			chunks <- domain.AudioChunk{Format: audio.Format, Samples: audio.Samples[2:]}
			close(chunks)
			var deltas strings.Builder
			var phases []string
			result, err := ctrl.RemoteCompute(t.Context(), domain.ComputeRequest{Audio: &audio, AppName: "Mypeless Keyboard", SharedStream: stream,
				OnTranscribed: func(raw string) { phases = append(phases, raw) }, OnPolishing: func(model string) { phases = append(phases, model) }, OnDelta: func(d string) { deltas.WriteString(d) }})
			wantRaw := "初稿"
			wantPasses := []bool{true}
			if mode != "accept" {
				wantPasses = append(wantPasses, false)
				if mode != "failed" {
					wantRaw = "纠正稿"
				}
			}
			wantFinal, wantDelta := wantRaw+"。", wantRaw+"。"
			if mode == "repeat" {
				wantFinal, wantDelta = wantRaw, ""
			}
			if err != nil || finish != 1 || batch != len(wantPasses)-1 || !slices.Equal(passes, wantPasses) || result.RawText != wantRaw || result.FinalText != wantFinal || deltas.String() != wantDelta || len(phases) != 2*len(wantPasses) || phases[len(phases)-2] != wantRaw {
				t.Fatal(err, result, finish, batch, passes, phases, deltas.String())
			}
			if after := ctrl.Snapshot().Capsule; after.Phase != before.Phase || after.PartialText != before.PartialText {
				t.Fatal(after)
			}
		})
	}
}

func TestRemoteSharedStreamCancelDuringStartup(t *testing.T) {
	starting := make(chan struct{})
	canceled := make(chan struct{})
	engine := &fakeStreamEngine{fakeSTTEngine: &fakeSTTEngine{id: domain.STTAppleSpeech}, start: func(ctx context.Context, _ domain.TranscribeOptions, _ func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
		close(starting)
		<-ctx.Done()
		return &fakeStreamSession{cancel: func() { close(canceled) }}, nil
	}}
	ctrl, _ := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: &fakeNative{}}, engine, func(s *domain.Settings) {
		s.LiveStreaming = true
	})
	stream := ctrl.StartSharedStream(make(chan domain.AudioChunk))
	if stream == nil {
		t.Fatal("no stream")
	}
	awaitValue(t, starting)
	stream.Cancel()
	awaitValue(t, canceled)
}

func TestRemoteSharedStreamDefaultPauseChunkerAndCodexWarmup(t *testing.T) {
	// Speech(3s) + pause(0.5s) + Speech(3s) + trailing pure silence(1s) = 7.5s.
	speech1 := makePauseTone(3.0, 0.35)
	gap := makePauseTone(0.5, 0.0)
	speech2 := makePauseTone(3.0, 0.35)
	tailSilence := makePauseTone(1.0, 0.0)
	var all []float32
	all = append(all, speech1...)
	all = append(all, gap...)
	all = append(all, speech2...)
	all = append(all, tailSilence...)
	full := makePauseBuffer(all)

	var mu sync.Mutex
	var callCount int
	var callDurs []time.Duration
	earlyDone := make(chan struct{}, 4)

	engine := &fakeSTTEngine{
		id: domain.STTAppleSpeech,
		fn: func(_ context.Context, audio domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
			mu.Lock()
			callCount++
			idx := callCount
			callDurs = append(callDurs, audio.Duration)
			mu.Unlock()
			select {
			case earlyDone <- struct{}{}:
			default:
			}
			if idx == 1 {
				return domain.Transcription{Text: "第一段话", Language: "zh"}, nil
			}
			return domain.Transcription{Text: "第二段话", Language: "zh"}, nil
		},
	}
	codex := &codexGuardClient{warmupDone: make(chan struct{})}
	ctrl, _ := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: &fakeNative{}, LLM: codex}, engine, func(s *domain.Settings) {
		s.AutoPolish = true
		s.DisablePolishFastPath = true
		s.LiveStreaming = false
		s.DisablePauseChunkASR = false
		s.LLM = domain.LLMConfig{Provider: "codex", Model: "gpt-6-luna"}
	})

	chunks := make(chan domain.AudioChunk, 256)
	stream := ctrl.StartSharedStream(chunks)
	if stream == nil {
		t.Fatal("expected PauseChunker SharedStream in default mode")
	}
	defer stream.Cancel()

	// Codex silent warmup must be triggered on StartSharedStream.
	awaitValue(t, codex.warmupDone)
	if got := codex.warmupCalls.Load(); got != 1 {
		t.Fatalf("expected 1 Codex warmup call, got %d", got)
	}

	// Stream all chunks; first speech chunk should pre-transcribe on pause before Finish.
	feedPauseChunks(chunks, all, 1600)
	awaitValue(t, earlyDone)

	// In default mode (LiveStreaming=false), Preview returns ("", true) so phonemic
	// shared-dictate preview does not trigger redundant full-buffer batch previews.
	if text, live := stream.Preview(); text != "" || !live {
		t.Fatalf("expected silent live preview (\"\", true) in default pause mode, got (%q, %v)", text, live)
	}

	close(chunks)
	res, err := ctrl.RemoteCompute(t.Context(), domain.ComputeRequest{
		Audio:        &full,
		AppName:      "Mypeless Keyboard",
		SharedStream: stream,
	})
	if err != nil {
		t.Fatalf("RemoteCompute: %v", err)
	}
	if res.RawText != "第一段话 第二段话" && res.RawText != "第一段话第二段话" {
		t.Fatalf("unexpected joined pause-chunk transcript: %q", res.RawText)
	}
	if !res.Polished || res.FinalText != "HARNESS:"+res.RawText {
		t.Fatalf("expected polish strictly through Codex harness, got %+v", res)
	}
	if codex.polishCalls.Load() != 1 || codex.lastReplay.Load() {
		t.Fatalf("expected 1 Codex polish call without CanRequestFullASR replay, calls=%d replay=%v", codex.polishCalls.Load(), codex.lastReplay.Load())
	}
	mu.Lock()
	gotCalls := callCount
	gotDurs := slices.Clone(callDurs)
	mu.Unlock()
	if gotCalls != 2 {
		t.Fatalf("expected 2 STT chunk calls (pure-silence tail skipped, no fullBuf fallback), got %d (%v)", gotCalls, gotDurs)
	}
	for _, d := range gotDurs {
		if d >= full.Duration {
			t.Fatalf("expected chunk duration < full duration %v, got %v", full.Duration, d)
		}
	}
}

func TestRemoteSharedStreamPauseFallbackOnDroppedFrame(t *testing.T) {
	speech := makePauseTone(2.0, 0.35)
	full := makePauseBuffer(speech)
	var batchCalls atomic.Int32
	engine := &fakeSTTEngine{
		id: domain.STTAppleSpeech,
		fn: func(_ context.Context, audio domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
			batchCalls.Add(1)
			if len(audio.Samples) != len(full.Samples) {
				t.Fatalf("expected fullBuf fallback (%d samples), got %d", len(full.Samples), len(audio.Samples))
			}
			return domain.Transcription{Text: "整段回退成功", Language: "zh"}, nil
		},
	}
	ctrl, _ := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: &fakeNative{}}, engine, func(s *domain.Settings) {
		s.LiveStreaming = false
		s.DisablePauseChunkASR = false
	})

	chunks := make(chan domain.AudioChunk, 16)
	stream := ctrl.StartSharedStream(chunks)
	if stream == nil {
		t.Fatal("expected SharedStream")
	}
	defer stream.Cancel()

	// Send first chunk, then skip a gap so offset mismatch marks pauseChunker untrusted.
	chunks <- domain.AudioChunk{Format: full.Format, Samples: speech[:1600], Offset: 0}
	chunks <- domain.AudioChunk{Format: full.Format, Samples: speech[3200:4800], Offset: 200 * time.Millisecond}
	close(chunks)

	res, err := ctrl.RemoteCompute(t.Context(), domain.ComputeRequest{
		Audio:        &full,
		AppName:      "Mypeless Keyboard",
		SharedStream: stream,
	})
	if err != nil || res.RawText != "整段回退成功" || batchCalls.Load() != 1 {
		t.Fatalf("unexpected fallback result: res=%+v err=%v calls=%d", res, err, batchCalls.Load())
	}
}

func TestRemoteSharedStreamPauseLiveStreamingIncrementalPreview(t *testing.T) {
	// Non-native-streaming engine with LiveStreaming=true reuses PauseChunker and emits ordered Preview.
	var all []float32
	all = append(all, makePauseTone(3.0, 0.35)...)
	all = append(all, makePauseTone(0.5, 0.0)...)
	all = append(all, makePauseTone(3.0, 0.35)...)
	full := makePauseBuffer(all)

	var idx atomic.Int32
	engine := &fakeSTTEngine{
		id: domain.STTAppleSpeech,
		fn: func(_ context.Context, _ domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
			if idx.Add(1) == 1 {
				return domain.Transcription{Text: "前段预览", Language: "zh"}, nil
			}
			return domain.Transcription{Text: "后段内容", Language: "zh"}, nil
		},
	}
	ctrl, _ := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: &fakeNative{}}, engine, func(s *domain.Settings) {
		s.LiveStreaming = true
		s.DisablePauseChunkASR = false
	})
	chunks := make(chan domain.AudioChunk, 256)
	stream := ctrl.StartSharedStream(chunks)
	if stream == nil {
		t.Fatal("expected PauseChunker SharedStream for non-streaming engine with LiveStreaming=true")
	}
	defer stream.Cancel()

	feedPauseChunks(chunks, all, 1600)
	deadline := time.Now().Add(2 * time.Second)
	var preview string
	var live bool
	for time.Now().Before(deadline) {
		preview, live = stream.Preview()
		if preview != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !live || preview != "前段预览" {
		t.Fatalf("expected live incremental preview \"前段预览\", got (%q, %v)", preview, live)
	}
	close(chunks)
	res, err := ctrl.RemoteCompute(t.Context(), domain.ComputeRequest{
		Audio:        &full,
		AppName:      "Mypeless Keyboard",
		SharedStream: stream,
	})
	if err != nil || !strings.Contains(res.RawText, "前段预览") || !strings.Contains(res.RawText, "后段内容") {
		t.Fatalf("unexpected final result: res=%+v err=%v", res, err)
	}
}

func TestRemoteSharedStreamDisabledAndPureSilence(t *testing.T) {
	// Both PauseChunkASR and LiveStreaming disabled -> StartSharedStream returns nil.
	ctrlOff, _ := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: &fakeNative{}}, &fakeSTTEngine{id: domain.STTAppleSpeech}, func(s *domain.Settings) {
		s.LiveStreaming = false
		s.DisablePauseChunkASR = true
	})
	if got := ctrlOff.StartSharedStream(make(chan domain.AudioChunk)); got != nil {
		t.Fatalf("expected nil SharedStream when both pause chunking and live streaming are disabled")
	}

	// Pure silence skips STT calls cleanly and returns ErrNoSpeech without falling back to fullBuf.
	var sttCalls atomic.Int32
	silence := makePauseTone(2.0, 0.0)
	full := makePauseBuffer(silence)
	engine := &fakeSTTEngine{
		id: domain.STTAppleSpeech,
		fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			sttCalls.Add(1)
			return domain.Transcription{Text: "should-not-run"}, nil
		},
	}
	ctrl, _ := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: &fakeNative{}}, engine, func(s *domain.Settings) {
		s.LiveStreaming = false
		s.DisablePauseChunkASR = false
	})
	chunks := make(chan domain.AudioChunk, 64)
	stream := ctrl.StartSharedStream(chunks)
	if stream == nil {
		t.Fatal("expected SharedStream")
	}
	defer stream.Cancel()
	feedPauseChunks(chunks, silence, 1600)
	close(chunks)
	if _, err := ctrl.RemoteCompute(t.Context(), domain.ComputeRequest{Audio: &full, AppName: "Mypeless Keyboard", SharedStream: stream}); !errors.Is(err, domain.ErrNoSpeech) {
		t.Fatalf("expected ErrNoSpeech for pure silence, got %v", err)
	}
	if got := sttCalls.Load(); got != 0 {
		t.Fatalf("expected 0 STT calls for pure silence, got %d", got)
	}
}

func TestRemoteSharedStreamPauseCancelCleanShutdown(t *testing.T) {
	started := make(chan struct{})
	var calls atomic.Int32
	engine := &fakeSTTEngine{
		id: domain.STTAppleSpeech,
		fn: func(ctx context.Context, _ domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
			if calls.Add(1) == 1 {
				close(started)
			}
			<-ctx.Done()
			return domain.Transcription{}, ctx.Err()
		},
	}
	ctrl, _ := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: &fakeNative{}}, engine, func(s *domain.Settings) {
		s.LiveStreaming = false
		s.DisablePauseChunkASR = false
	})
	chunks := make(chan domain.AudioChunk, 256)
	stream := ctrl.StartSharedStream(chunks)
	if stream == nil {
		t.Fatal("expected SharedStream")
	}
	var all []float32
	all = append(all, makePauseTone(3.0, 0.35)...)
	all = append(all, makePauseTone(0.5, 0.0)...)
	all = append(all, makePauseTone(3.0, 0.35)...)
	feedPauseChunks(chunks, all, 1600)
	awaitValue(t, started)
	stream.Cancel()
	if text, live := stream.Preview(); text != "" || live {
		t.Fatalf("expected inactive preview after cancel, got (%q, %v)", text, live)
	}
	done := make(chan struct{})
	go func() {
		ctrl.workersWg.Wait()
		close(done)
	}()
	awaitValue(t, done)
}

func TestRemoteStreamPauseChunkerPreservesLiveLevels(t *testing.T) {
	// Speech(3s) + pause(0.5s) + Speech(2s) using realistic phone-mic VOICE_RECOGNITION
	// amplitude (~0.05 peak / ~0.035 RMS), PauseChunkASR=true, LiveStreaming=false.
	var all []float32
	all = append(all, makePauseTone(3.0, 0.05)...)
	all = append(all, makePauseTone(0.5, 0.0)...)
	all = append(all, makePauseTone(2.0, 0.05)...)
	allPCM := make([]byte, len(all)*2)
	for i, s := range all {
		binary.LittleEndian.PutUint16(allPCM[i*2:], uint16(int16(s*32767)))
	}

	var calls atomic.Int32
	engine := &fakeSTTEngine{
		id: domain.STTSGLangOmni,
		fn: func(_ context.Context, _ domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
			if calls.Add(1) == 1 {
				return domain.Transcription{Text: "第一段预识", Language: "zh"}, nil
			}
			return domain.Transcription{Text: "第二段收尾", Language: "zh"}, nil
		},
	}
	ctrl, sub := dictationFixture(t, Deps{
		Audio:             &fakeAudio{},
		Native:            &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Notes", BundleID: "com.apple.Notes", ProcessID: 101}},
		SuccessResetDelay: 50 * time.Millisecond,
	}, engine, func(s *domain.Settings) {
		s.STT = domain.STTConfig{Provider: domain.STTSGLangOmni, Model: "Qwen3-ASR-1.7B-4bit"}
		s.LiveStreaming = false
		s.DisablePauseChunkASR = false
		s.AutoPolish = false
	})

	chunks := make(chan []byte, 256)
	var obsMu sync.Mutex
	var maxLevelBeforePrepared, maxLevelAfterPrepared float32
	var sawPreparedWithLevels, clearedAfterPrepared bool
	var sawNonZero bool
	stopObs := make(chan struct{})
	obsDone := make(chan struct{})
	go func() {
		defer close(obsDone)
		for {
			select {
			case <-stopObs:
				return
			case snap, ok := <-sub:
				if !ok {
					return
				}
				cs := snap.Capsule
				if cs.Phase != domain.CapsuleListening {
					continue
				}
				var mx float32
				for _, v := range cs.Levels {
					if v > mx {
						mx = v
					}
				}
				obsMu.Lock()
				if mx > 0.01 {
					sawNonZero = true
				}
				if cs.PreparedChunks == 0 {
					if mx > maxLevelBeforePrepared {
						maxLevelBeforePrepared = mx
					}
				} else {
					if mx > maxLevelAfterPrepared {
						maxLevelAfterPrepared = mx
					}
					if mx > 0.01 {
						sawPreparedWithLevels = true
					} else if sawNonZero {
						clearedAfterPrepared = true
					}
				}
				obsMu.Unlock()
			}
		}
	}()

	done := make(chan struct {
		res     domain.ComputeResult
		outcome domain.RemoteInjectOutcome
		err     error
	}, 1)
	go func() {
		res, out, err := ctrl.RunRemoteStream(
			t.Context(),
			domain.ComputeRequest{DeviceName: "MEIZU 21 Pro", SessionID: "meizu-pause-levels"},
			domain.AudioFormat{SampleRate: 16000, Channels: 1},
			chunks,
			nil,
			func(context.Context, string) (domain.InjectionResult, error) {
				return domain.InjectionResult{Status: domain.OutputInserted}, nil
			},
		)
		done <- struct {
			res     domain.ComputeResult
			outcome domain.RemoteInjectOutcome
			err     error
		}{res, out, err}
	}()

	// Stream 100ms PCM frames while letting the controller publish live levels & prepared chunks.
	const stepBytes = 3200
	for off := 0; off < len(allPCM); off += stepBytes {
		end := min(off+stepBytes, len(allPCM))
		chunks <- allPCM[off:end]
		if off%(stepBytes*4) == 0 {
			time.Sleep(15 * time.Millisecond)
		}
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ctrl.Snapshot().Capsule.PreparedChunks >= 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	cs := ctrl.Snapshot().Capsule
	if cs.PreparedChunks < 1 {
		close(chunks)
		close(stopObs)
		<-obsDone
		t.Fatalf("expected PreparedChunks >= 1 before stop, got capsule=%+v", cs)
	}
	if cs.MicDeviceName != "MEIZU 21 Pro" || cs.AudioSource != "lan" || cs.STTRoute != "local" {
		close(chunks)
		close(stopObs)
		<-obsDone
		t.Fatalf("unexpected capsule metadata: %+v", cs)
	}
	// Push more audible frames after PreparedChunks >= 1 to verify levels keep flowing.
	extra := makePauseTone(0.4, 0.05)
	extraPCM := make([]byte, len(extra)*2)
	for i, s := range extra {
		binary.LittleEndian.PutUint16(extraPCM[i*2:], uint16(int16(s*32767)))
	}
	chunks <- extraPCM
	time.Sleep(80 * time.Millisecond)

	close(chunks)
	out := <-done
	close(stopObs)
	<-obsDone

	if out.err != nil || !out.outcome.Injected {
		t.Fatalf("RunRemoteStream failed: %+v", out)
	}
	obsMu.Lock()
	defer obsMu.Unlock()
	if maxLevelBeforePrepared < 0.02 || maxLevelAfterPrepared < 0.02 || !sawPreparedWithLevels || clearedAfterPrepared {
		t.Fatalf("levels lost or flat during pause-chunk listening: before=%.4f after=%.4f sawPreparedWithLevels=%v clearedAfterPrepared=%v",
			maxLevelBeforePrepared, maxLevelAfterPrepared, sawPreparedWithLevels, clearedAfterPrepared)
	}
}

func TestRemoteComputePolishStyleForwardingOnlyWhenExplicit(t *testing.T) {
	var gotStyles []string
	client := &fakePolishClient{polish: func(_ context.Context, req domain.PolishRequest) (string, error) {
		gotStyles = append(gotStyles, req.PolishStyle)
		return "polished:" + req.PolishStyle, nil
	}}
	engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(_ context.Context, _ domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
		return domain.Transcription{Text: "今天下午三点开会", Language: "zh"}, nil
	}}
	ctrl, _ := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: &fakeNative{}, LLM: client}, engine, func(settings *domain.Settings) {
		settings.AutoPolish = true
		settings.DisablePolishFastPath = true
		settings.LLM = domain.LLMConfig{Provider: "omlx", Model: "model"}
	})

	// ExplicitPolish=true forwards PolishStyle for all supported values.
	for _, style := range []string{"", domain.PolishStyleConcise, domain.PolishStyleStructured, domain.PolishStyleRich} {
		gotStyles = nil
		res, err := ctrl.RemoteCompute(t.Context(), domain.ComputeRequest{
			Text:           "今天下午三点开会",
			ExplicitPolish: true,
			PolishStyle:    style,
		})
		if err != nil || len(gotStyles) != 1 || gotStyles[0] != style || res.FinalText != "polished:"+style {
			t.Fatalf("explicit style=%q: gotStyles=%v res=%+v err=%v", style, gotStyles, res, err)
		}
	}

	// ExplicitPolish=false (voice dictation) must NOT forward PolishStyle.
	gotStyles = nil
	res, err := ctrl.RemoteCompute(t.Context(), domain.ComputeRequest{
		Audio:          &domain.AudioBuffer{Duration: time.Second},
		ExplicitPolish: false,
		PolishStyle:    domain.PolishStyleConcise,
	})
	if err != nil || len(gotStyles) != 1 || gotStyles[0] != "" || res.FinalText != "polished:" {
		t.Fatalf("non-explicit audio must not forward PolishStyle: gotStyles=%v res=%+v err=%v", gotStyles, res, err)
	}
}

