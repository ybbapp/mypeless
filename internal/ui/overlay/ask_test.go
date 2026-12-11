package overlay

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

func TestAskWindowOptions(t *testing.T) {
	ctrl := newFakeController(domain.AppSnapshot{})
	opts := AskWindowOptions(ctrl, &i18n.Translator{})

	if !opts.Panel || !opts.Frameless || !opts.Transparent || !opts.AlwaysOnTop || opts.DisableFocus {
		t.Fatalf("unexpected Ask window flags: %+v", opts)
	}
	if opts.Content == nil {
		t.Fatal("expected Content to be configured")
	}
}

func TestAskInteractionsAndStreaming(t *testing.T) {
	settings := domain.DefaultSettings()
	settings.Language = domain.LanguageEnglish
	settings.Theme = domain.ThemeDark

	longSelection := strings.Repeat("Selected paragraph context for Ask Anything panel testing. ", 6)

	ctrl := newFakeController(domain.AppSnapshot{
		Settings: settings,
		Ask:      nil,
	})

	tester := ui.NewTester(NewAskView(ctrl, &i18n.Translator{}), askWindowWidth, askWindowHeight)

	if tester.HasText("Ask Panel") {
		t.Fatalf("expected Ask panel to be hidden when Ask is nil, texts=%q", tester.Texts())
	}

	// Open Ask session asynchronously.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Ask = &domain.AskSession{
			ID:    "sess-1",
			Phase: domain.AskReady,
			Target: domain.ActiveAppContext{
				AppName:      "Cursor",
				BundleID:     "com.todesktop.230313mzl4w4u92",
				SelectedText: longSelection,
			},
		}
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("Cursor") && tester.HasText("Using selected text") && tester.HasText("Polish")
	})

	// Toggle selection preview expand/collapse.
	if tester.HasExactText(longSelection) {
		t.Fatal("expected long selection to start truncated")
	}
	if err := tester.Click("Details"); err != nil {
		t.Fatalf("click Details: %v", err)
	}
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasExactText(longSelection) && tester.HasText("Hide")
	})
	if err := tester.Click("Hide"); err != nil {
		t.Fatalf("click Hide: %v", err)
	}
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("Details")
	})

	// Click quick prompt chip -> triggers SubmitAsk.
	if err := tester.Click("Polish"); err != nil {
		t.Fatalf("click Polish chip: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		return len(ctrl.SubmitCalls()) == 1
	})
	if got := ctrl.SubmitCalls()[0]; got.SessionID != "sess-1" || got.Question == "" {
		t.Fatalf("unexpected quick prompt submit call: %+v", got)
	}

	// Type a custom question and click Ask.
	if err := tester.Focus("Question"); err != nil {
		t.Fatalf("focus Question input: %v", err)
	}
	tester.Type("Make this shorter")
	if err := tester.Click("Ask"); err != nil {
		t.Fatalf("click Ask send button: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		return len(ctrl.SubmitCalls()) == 2
	})
	if got := ctrl.SubmitCalls()[1]; got.SessionID != "sess-1" || got.Question != "Make this shorter" {
		t.Fatalf("unexpected typed submit call: %+v", got)
	}

	// Transition to AskThinking.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Ask.Phase = domain.AskThinking
		s.Ask.Messages = []domain.AskMessage{
			{ID: "u1", Role: domain.AskRoleUser, Text: "Make this shorter"},
		}
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("Thinking") && tester.HasText("Stop answering")
	})

	// Transition to AskStreaming with incremental tokens.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Ask.Phase = domain.AskStreaming
		s.Ask.Messages = []domain.AskMessage{
			{ID: "u1", Role: domain.AskRoleUser, Text: "Make this shorter"},
			{ID: "a1", Role: domain.AskRoleAssistant, Text: "Here is "},
		}
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("Here is ")
	})

	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Ask.Messages[1].Text = "Here is a concise rewrite."
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("Here is a concise rewrite.")
	})

	// Click Stop answering during streaming -> triggers CancelAsk.
	if err := tester.Click("Stop answering"); err != nil {
		t.Fatalf("click Stop answering: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		return len(ctrl.CancelAskCalls()) == 1 && ctrl.CancelAskCalls()[0] == "sess-1"
	})

	// Escape while streaming also triggers CancelAsk.
	tester.Key(0, ui.KeyEscape)
	waitCond(t, time.Second, func() bool {
		return len(ctrl.CancelAskCalls()) == 2
	})

	// Complete state enables Copy / Replace / Insert action buttons.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Ask.Phase = domain.AskComplete
		s.Ask.Actions = []domain.AskAction{domain.AskCopy, domain.AskReplace, domain.AskInsert}
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("Copy answer") && tester.HasText("Replace selection") && tester.HasText("Insert at cursor")
	})

	if err := tester.Click("Copy answer"); err != nil {
		t.Fatalf("click Copy answer: %v", err)
	}
	if err := tester.Click("Insert at cursor"); err != nil {
		t.Fatalf("click Insert at cursor: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		return len(ctrl.ActionCalls()) == 2
	})
	if calls := ctrl.ActionCalls(); calls[0].Action != domain.AskCopy || calls[0].MessageID != "a1" || calls[1].Action != domain.AskInsert {
		t.Fatalf("unexpected action calls: %+v", calls)
	}

	// Simulate ErrTargetChanged on Replace -> shows target-changed banner and Copy fallback.
	ctrl.mu.Lock()
	ctrl.actionFn = func(_ context.Context, req domain.AskActionRequest) (domain.InjectionResult, error) {
		if req.Action == domain.AskReplace {
			return domain.InjectionResult{Status: domain.OutputFailed}, domain.ErrTargetChanged
		}
		return domain.InjectionResult{Status: domain.OutputCopied}, nil
	}
	ctrl.mu.Unlock()

	if err := tester.Click("Replace selection"); err != nil {
		t.Fatalf("click Replace selection: %v", err)
	}
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("The original app or selection has changed.") && tester.HasText("Target Changed Banner")
	})

	// Click Copy in the target-changed fallback banner.
	if err := tester.Click("Copy"); err != nil {
		t.Fatalf("click fallback Copy: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		calls := ctrl.ActionCalls()
		return len(calls) >= 4 && calls[len(calls)-1].Action == domain.AskCopy
	})

	// Switch to Chinese & Light theme.
	ctrl.Publish(func(s *domain.AppSnapshot) {
		s.Settings.Language = domain.LanguageChinese
		s.Settings.Theme = domain.ThemeLight
	})
	waitUntil(t, tester, time.Second, func() bool {
		return tester.HasText("替换选中文本") && tester.HasText("关闭问答")
	})

	// Click Close Ask -> triggers CloseAsk.
	if err := tester.Click("关闭问答"); err != nil {
		t.Fatalf("click close ask: %v", err)
	}
	waitCond(t, time.Second, func() bool {
		return len(ctrl.CloseAskCalls()) == 1 && ctrl.CloseAskCalls()[0] == "sess-1"
	})

	// Escape when complete also triggers CloseAsk.
	tester.Key(0, ui.KeyEscape)
	waitCond(t, time.Second, func() bool {
		return len(ctrl.CloseAskCalls()) == 2
	})

	assertCleanReactivity(t, tester)
}
