package ui

import (
	"context"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

type fakeSyncCommands struct {
	ctrl *fakeController
	pass string
}

func (commands *fakeSyncCommands) change(ctx context.Context, update func(*domain.SyncSnapshot) error) error {
	if _, ok := ctx.Deadline(); !ok {
		return context.DeadlineExceeded
	}
	ctrl := commands.ctrl
	ctrl.mu.Lock()
	defer ctrl.mu.Unlock()
	if err := update(&ctrl.snap.Sync); err != nil {
		return err
	}
	ctrl.snap.Settings.Sync.Enabled = ctrl.snap.Sync.Enabled
	ctrl.publishLocked(false)
	return nil
}

func (commands *fakeSyncCommands) SetSyncEnabled(ctx context.Context, enabled bool) error {
	return commands.change(ctx, func(status *domain.SyncSnapshot) error {
		status.Enabled = enabled
		status.State = domain.SyncIdle
		if !enabled {
			status.State = domain.SyncDisabled
		}
		return nil
	})
}

func (commands *fakeSyncCommands) TriggerSyncNow(ctx context.Context) error {
	return commands.change(ctx, func(status *domain.SyncSnapshot) error {
		status.PeerDeviceCount++
		return nil
	})
}

func (commands *fakeSyncCommands) SetSyncPassphrase(ctx context.Context, pass string) error {
	return commands.change(ctx, func(status *domain.SyncSnapshot) error {
		commands.pass = pass
		status.CredentialState = domain.CredentialSyncUnlocked
		return nil
	})
}

func (commands *fakeSyncCommands) UnlockSyncSecrets(ctx context.Context, pass string) error {
	return commands.change(ctx, func(status *domain.SyncSnapshot) error {
		if pass != commands.pass {
			return domain.ErrSyncPassphrase
		}
		status.CredentialState = domain.CredentialSyncUnlocked
		return nil
	})
}

func (commands *fakeSyncCommands) LockSyncSecrets(ctx context.Context) error {
	return commands.change(ctx, func(status *domain.SyncSnapshot) error {
		status.CredentialState = domain.CredentialSyncNeedsUnlock
		return nil
	})
}

func syncClick(test *testing.T, view *mygoui.Tester, label string) {
	test.Helper()
	if err := view.Click(label); err != nil {
		test.Fatal(err)
	}
}

func TestSyncSettings(test *testing.T) {
	ctrl := newFakeController(true)
	ctrl.SyncCommands = &fakeSyncCommands{ctrl: ctrl}
	ctrl.snap.Sync = domain.SyncSnapshot{Enabled: true, State: domain.SyncIdle, CredentialState: domain.CredentialSyncNotConfigured}
	var clipboard []string
	view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(ctrl, PageSettings, &clipboard)), 980, 740)
	click := func(label string) { syncClick(test, view, label) }
	visible := func(text string) {
		waitFor(test, view, text, func() bool { return view.HasExactText(text) })
	}
	click("System & Devices")
	click("Devices & Sync")
	visible("Submitted to iCloud Drive")
	click("Enable iCloud Sync")
	waitFor(test, view, "iCloud disabled", func() bool { return !view.HasExactText("Submitted to iCloud Drive") && !ctrl.Snapshot().Sync.Enabled })
	click("Enable iCloud Sync")
	visible("Submitted to iCloud Drive")
	click("Sync Now")
	visible("Other Macs: 1")
	for _, step := range []struct {
		state domain.SyncState
		text  string
	}{
		{domain.SyncRunning, "Syncing…"},
		{domain.SyncDownloading, "Downloading from iCloud…"},
		{domain.SyncUnavailable, "Waiting for iCloud Drive"},
		{domain.SyncError, "Sync failed"},
	} {
		ctrl.mu.Lock()
		ctrl.snap.Sync.State = step.state
		ctrl.snap.Sync.PendingDownloads = 2
		if step.state == domain.SyncError {
			ctrl.snap.Sync.LastErrorKey = "sync.invalidData"
			ctrl.snap.Sync.LastErrorArgs = []any{"private detail"}
		}
		ctrl.publishLocked(false)
		ctrl.mu.Unlock()
		visible(step.text)
	}
	visible("Pending uploads: 0 · Downloads: 2")
	visible("Some iCloud data could not be read.")
	if view.HasText("private detail") {
		test.Fatal("raw sync error leaked")
	}
	click("Generate Passphrase")
	click("Copy Passphrase")
	if len(clipboard) != 1 || len(clipboard[0]) < 24 {
		test.Fatal("generated passphrase missing")
	}
	click("Enable Encrypted Sync")
	visible("Lock")
	click("Lock")
	visible("Unlock")
	click("Sync passphrase")
	view.Type(clipboard[0][:5])
	click("Unlock")
	visible("Incorrect sync passphrase. Try again.")
	click("Sync passphrase")
	view.Key(0, mygoui.KeyEnd)
	view.Type(clipboard[0][5:])
	click("Unlock")
	visible("Lock")
	assertNoReactiveBugs(test, view)
}

func TestSyncHistoryRefresh(test *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Sync.Enabled = true
	ctrl.snap.Sync.Joined = true
	opts := newTestOptions(ctrl, PageHistory, nil)
	opts.HistoryAudioPlayer = &fakeHistoryAudioPlayer{}
	view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 740)
	waitFor(test, view, "initial history", func() bool { return view.HasText("Hey team") })
	ctrl.mu.Lock()
	ctrl.history = []domain.HistoryEntry{{ID: 55, RawText: "Other Mac text", CreatedAt: time.Now()}}
	ctrl.publishLocked(true)
	ctrl.mu.Unlock()
	waitFor(test, view, "remote history", func() bool { return view.HasText("Other Mac text") && !view.HasText("Hey team") })
	if view.HasText(i18n.T(domain.LanguageEnglish, "history.playAudio")) {
		test.Fatal("play button for text-only history")
	}
	syncClick(test, view, "Clear All History")
	waitFor(test, view, "synced clear warning", func() bool { return view.HasText("all synced Macs") })
}

func TestSyncSettingsPreserveDraft(test *testing.T) {
	ctrl := newFakeController(true)
	view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(ctrl, PageSettings, nil)), 980, 960)
	syncClick(test, view, "LLM Model")
	view.KeyPress(mygoui.Super, mygoui.KeyA)
	view.KeyPress(0, mygoui.KeyBackspace)
	view.Type("gpt-4.1-local")
	ctrl.mu.Lock()
	ctrl.snap.Settings.Theme = domain.ThemeDark
	ctrl.snap.Sync.Enabled = true
	ctrl.publishLocked(true)
	ctrl.mu.Unlock()
	syncClick(test, view, "System & Devices")
	syncClick(test, view, "Devices & Sync")
	waitFor(test, view, "remote update", func() bool { return view.HasText("Syncing…") })
	syncClick(test, view, "Save Settings")
	waitFor(test, view, "merged settings", func() bool {
		settings := ctrl.Snapshot().Settings
		return settings.Theme == domain.ThemeDark && settings.LLM.Model == "gpt-4.1-local"
	})
}

func TestSyncRefreshPreservesPendingKey(test *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Providers = []domain.ProviderProfile{
		{
			ID:              "openai",
			PluginID:        "openai",
			Name:            "OpenAI",
			Protocol:        domain.ProtocolOpenAICompatible,
			BaseURL:         "https://api.openai.com/v1",
			CredentialKey:   "provider.openai.api_key",
			Capabilities:    []string{"llm", "stt"},
			Enabled:         true,
			RequiresAPIKey:  true,
			DefaultLLMModel: "gpt-4o-mini",
		},
	}
	view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, newTestOptions(ctrl, PageSettings, nil)), 980, 960)
	syncClick(test, view, "API Providers")
	syncClick(test, view, "Edit OpenAI")
	syncClick(test, view, "API Key openai")
	view.Type("pending-key")
	ctrl.mu.Lock()
	ctrl.snap.Settings.Theme = domain.ThemeDark
	ctrl.publishLocked(true)
	ctrl.mu.Unlock()
	waitFor(test, view, "remote theme synced while preserving pending key", func() bool {
		return ctrl.Snapshot().Settings.Theme == domain.ThemeDark && view.HasText("Save Key openai")
	})
	syncClick(test, view, "Save Key openai")
	waitFor(test, view, "pending key saved", func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return string(ctrl.secrets["provider.openai.api_key"]) == "pending-key"
	})
}
