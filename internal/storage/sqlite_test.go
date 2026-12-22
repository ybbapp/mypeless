package storage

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
)

func TestSQLiteStoreSettingsAndWAL(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "nested", "mypeless.db")
	store, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	var journalMode string
	if err := store.db.QueryRowContext(ctx, `PRAGMA journal_mode;`).Scan(&journalMode); err != nil {
		t.Fatalf("check journal_mode: %v", err)
	}
	if !strings.EqualFold(journalMode, "wal") {
		t.Fatalf("journal_mode = %q, want wal", journalMode)
	}

	var fk int
	if err := store.db.QueryRowContext(ctx, `PRAGMA foreign_keys;`).Scan(&fk); err != nil {
		t.Fatalf("check foreign_keys: %v", err)
	}
	if fk != 1 {
		t.Fatalf("foreign_keys = %d, want 1", fk)
	}

	// New installation returns DefaultSettings.
	got, err := store.LoadSettings(ctx)
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if got.Language != domain.LanguageEnglish || !got.STT.RequireOnDevice || got.DefaultSceneID != string(domain.ScenePolish) {
		t.Fatalf("unexpected default settings: %+v", got)
	}
	if stored, err := store.HasSettings(ctx); err != nil || stored {
		t.Fatalf("new install HasSettings = %v, %v", stored, err)
	}

	got.Language = domain.LanguageChinese
	got.AutoPolish = true
	got.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "https://api.openai.com/v1", Model: "gpt-4o-mini", CredentialKey: "llm_key"}
	if err := store.SaveSettings(ctx, got); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	loaded, err := store.LoadSettings(ctx)
	if err != nil {
		t.Fatalf("LoadSettings after save: %v", err)
	}
	if loaded.Language != domain.LanguageChinese || !loaded.AutoPolish || loaded.LLM.Model != "gpt-4o-mini" {
		t.Fatalf("unexpected loaded settings: %+v", loaded)
	}
	if stored, err := store.HasSettings(ctx); err != nil || !stored {
		t.Fatalf("saved install HasSettings = %v, %v", stored, err)
	}
}

func TestHistoryStoreCRUDOrderingSearchStatsAndPrune(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	t0 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	e1, err := store.CreateHistory(ctx, domain.HistoryEntry{
		CreatedAt:     t0,
		RawText:       "hello world",
		ProcessedText: "Hello, world!",
		Duration:      2 * time.Second,
		Mode:          domain.HotkeyPTT,
		Provider:      domain.STTAppleSpeech,
		OutputStatus:  domain.OutputInserted,
		OutputMessage: domain.Message{Key: "history.outputStatus.inserted"},
	})
	if err != nil {
		t.Fatalf("CreateHistory 1: %v", err)
	}
	// Same timestamp as e1; should sort ahead of e1 by ID DESC.
	e2, err := store.CreateHistory(ctx, domain.HistoryEntry{
		CreatedAt:     t0,
		RawText:       "second same ts",
		ProcessedText: "Second same timestamp.",
		Duration:      3 * time.Second,
		Mode:          domain.HotkeyPTT,
		Provider:      domain.STTAppleSpeech,
		OutputStatus:  domain.OutputCopied,
	})
	if err != nil {
		t.Fatalf("CreateHistory 2: %v", err)
	}
	e3, err := store.CreateHistory(ctx, domain.HistoryEntry{
		CreatedAt:     t0.Add(time.Hour),
		RawText:       "你好世界",
		ProcessedText: "你好，世界！",
		Duration:      5 * time.Second,
		Mode:          domain.HotkeyTranslate,
		Provider:      domain.STTOpenAI,
		OutputStatus:  domain.OutputInserted,
	})
	if err != nil {
		t.Fatalf("CreateHistory 3: %v", err)
	}

	got, err := store.GetHistory(ctx, e2.ID)
	if err != nil || got.ProcessedText != e2.ProcessedText {
		t.Fatalf("GetHistory: got=%+v err=%v", got, err)
	}

	got.ProcessedText = "Updated second timestamp."
	if _, err := store.UpdateHistory(ctx, got); err != nil {
		t.Fatalf("UpdateHistory: %v", err)
	}

	// Search all newest first with pagination.
	page, err := store.SearchHistory(ctx, domain.HistoryQuery{Limit: 2, Offset: 0})
	if err != nil {
		t.Fatalf("SearchHistory: %v", err)
	}
	if page.Total != 3 || len(page.Entries) != 2 {
		t.Fatalf("page total=%d len=%d, want 3 / 2", page.Total, len(page.Entries))
	}
	if page.Entries[0].ID != e3.ID || page.Entries[1].ID != e2.ID {
		t.Fatalf("unexpected ordering: got IDs [%d, %d], want [%d, %d]", page.Entries[0].ID, page.Entries[1].ID, e3.ID, e2.ID)
	}

	// Search by text across raw and processed text.
	filtered, err := store.SearchHistory(ctx, domain.HistoryQuery{Search: "hello"})
	if err != nil || filtered.Total != 1 || filtered.Entries[0].ID != e1.ID {
		t.Fatalf("SearchHistory text filter: got=%+v err=%v", filtered, err)
	}

	// Stats ignore pagination.
	stats, err := store.HistoryStats(ctx, domain.HistoryQuery{Limit: 1, Offset: 1})
	if err != nil {
		t.Fatalf("HistoryStats: %v", err)
	}
	if stats.TotalRecordings != 3 || stats.TotalDuration != 10*time.Second {
		t.Fatalf("unexpected stats: %+v", stats)
	}
	// "Hello, world!" (2) + "Updated second timestamp." (3) + "你好，世界！" (4) = 9
	if stats.TotalWords != 9 {
		t.Fatalf("TotalWords = %d, want 9", stats.TotalWords)
	}

	// Prune by MaxEntries.
	deleted, err := store.PruneHistory(ctx, domain.HistoryRetention{Enabled: true, MaxEntries: 2})
	if err != nil || deleted != 1 {
		t.Fatalf("PruneHistory MaxEntries: deleted=%d err=%v", deleted, err)
	}
	if _, err := store.GetHistory(ctx, e1.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected e1 pruned, got err=%v", err)
	}

	// Delete & Clear.
	if err := store.DeleteHistory(ctx, e2.ID); err != nil {
		t.Fatalf("DeleteHistory: %v", err)
	}
	if err := store.DeleteHistory(ctx, e2.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound on second delete, got %v", err)
	}
	if err := store.ClearHistory(ctx); err != nil {
		t.Fatalf("ClearHistory: %v", err)
	}
	afterClear, err := store.SearchHistory(ctx, domain.HistoryQuery{})
	if err != nil || afterClear.Total != 0 {
		t.Fatalf("expected empty after clear, got=%+v err=%v", afterClear, err)
	}
}

func TestHistoryPruneMaxAgeDays(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	oldEntry, err := store.CreateHistory(ctx, domain.HistoryEntry{
		CreatedAt: time.Now().UTC().AddDate(0, 0, -10),
		RawText:   "old",
	})
	if err != nil {
		t.Fatalf("create old: %v", err)
	}
	newEntry, err := store.CreateHistory(ctx, domain.HistoryEntry{
		CreatedAt: time.Now().UTC(),
		RawText:   "new",
	})
	if err != nil {
		t.Fatalf("create new: %v", err)
	}

	deleted, err := store.PruneHistory(ctx, domain.HistoryRetention{Enabled: true, MaxAgeDays: 7})
	if err != nil || deleted != 1 {
		t.Fatalf("PruneHistory MaxAgeDays: deleted=%d err=%v", deleted, err)
	}
	if _, err := store.GetHistory(ctx, oldEntry.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected old entry deleted, err=%v", err)
	}
	if _, err := store.GetHistory(ctx, newEntry.ID); err != nil {
		t.Fatalf("expected new entry kept, err=%v", err)
	}
}

func TestSQLiteStoreReopensLegacyDatabase(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	legacy, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	_, err = legacy.db.ExecContext(ctx, `
		CREATE TABLE dictionary_entries (word TEXT NOT NULL);
		CREATE TABLE correction_rules (pattern TEXT NOT NULL);
		INSERT INTO dictionary_entries VALUES ('Legacy word');
		INSERT INTO correction_rules VALUES ('Legacy pattern');
		ALTER TABLE scenes ADD COLUMN dictionary_terms TEXT NOT NULL DEFAULT '[]';
		INSERT INTO scenes (id, kind, name, prompt, dictionary_terms, updated_at)
		VALUES ('legacy', 'custom', 'Old scene', 'Be brief.', '["Legacy word"]', 1);
		INSERT INTO history (id, created_at, raw_text, processed_text)
		VALUES (1, 1, 'original', 'Original.');
		INSERT INTO app_style_rules (id, bundle_id, scene_id, instructions)
		VALUES (1, 'com.apple.mail', 'legacy', 'Be polite.');
		INSERT INTO settings (id, data, updated_at)
		VALUES (1, '{"language":"zh-CN","askEnabled":true,"hotkeys":{"bindings":[{"mode":"ask","key":"Space"},{"mode":"ptt","modifiers":["fn"]}]}}', 1);
	`)
	if err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	settings, err := store.LoadSettings(ctx)
	if err != nil || settings.Language != "zh-CN" || len(settings.Hotkeys.Bindings) != 1 || settings.Hotkeys.Bindings[0].Mode != domain.HotkeyPTT {
		t.Fatalf("legacy settings = %+v, err=%v", settings, err)
	}
	settings.STT.Languages = []string{"auto", "zh-CN"}
	settings.PhoneMicID = "lan-mic"
	if err := store.SaveSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	if saved, err := store.LoadSettings(ctx); err != nil || saved.PhoneMicID != settings.PhoneMicID || !slices.Equal(saved.STT.Languages, settings.STT.Languages) {
		t.Fatalf("updated settings = %+v, err=%v", saved, err)
	}
	history, err := store.GetHistory(ctx, 1)
	if err != nil || history.RawText != "original" || history.ProcessedText != "Original." {
		t.Fatalf("legacy history = %+v, err=%v", history, err)
	}
	history.ProcessedText = "Updated."
	if _, err := store.UpdateHistory(ctx, history); err != nil {
		t.Fatal(err)
	}
	scene, err := store.GetScene(ctx, "legacy")
	if err != nil || scene.Prompt != "Be brief." {
		t.Fatalf("legacy scene = %+v, err=%v", scene, err)
	}
	scene.Prompt = "Be concise."
	if _, err := store.SaveScene(ctx, scene); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveScene(ctx, domain.Scene{Name: "New scene", Prompt: "Be clear."}); err != nil {
		t.Fatal(err)
	}
	rule, err := store.GetAppStyleRule(ctx, 1)
	if err != nil || rule.SceneID != "legacy" || rule.Instructions != "Be polite." {
		t.Fatalf("legacy rule = %+v, err=%v", rule, err)
	}
	rule.Instructions = "Be friendly."
	if _, err := store.SaveAppStyleRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	var word, pattern, terms string
	if err := store.db.QueryRowContext(ctx, `
		SELECT word, pattern, dictionary_terms FROM dictionary_entries, correction_rules, scenes WHERE scenes.id = 'legacy'
	`).Scan(&word, &pattern, &terms); err != nil || word != "Legacy word" || pattern != "Legacy pattern" || terms != `["Legacy word"]` {
		t.Fatalf("old dictionary data changed: word=%q pattern=%q terms=%q err=%v", word, pattern, terms, err)
	}
}

func TestSceneAndAppStyleStore(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	// Built-ins included by default.
	list, err := store.ListScenes(ctx)
	if err != nil || len(list) != 6 {
		t.Fatalf("ListScenes: len=%d err=%v", len(list), err)
	}

	// Cannot permanently delete unmodified built-in.
	if err := store.DeleteScene(ctx, "polish"); err == nil {
		t.Fatal("expected error deleting unmodified built-in scene")
	}

	// Override built-in scene, then delete restores default.
	polish, err := store.GetScene(ctx, "polish")
	if err != nil {
		t.Fatalf("GetScene polish: %v", err)
	}
	origPrompt := polish.Prompt
	polish.Prompt = "Custom polish prompt"
	savedBuiltin, err := store.SaveScene(ctx, polish)
	if err != nil || !savedBuiltin.Builtin {
		t.Fatalf("SaveScene builtin override: got=%+v err=%v", savedBuiltin, err)
	}
	gotOverride, _ := store.GetScene(ctx, "polish")
	if gotOverride.Prompt != "Custom polish prompt" {
		t.Fatalf("expected overridden prompt, got %q", gotOverride.Prompt)
	}
	if err := store.DeleteScene(ctx, "polish"); err != nil {
		t.Fatalf("DeleteScene override should restore default: %v", err)
	}
	restored, _ := store.GetScene(ctx, "polish")
	if restored.Prompt != origPrompt {
		t.Fatalf("expected default prompt restored")
	}

	// Create custom scene with empty ID, update, and delete.
	custom, err := store.SaveScene(ctx, domain.Scene{
		Name:   "PR Review",
		Prompt: "Write crisp PR review feedback.",
	})
	if err != nil || custom.ID == "" || custom.Builtin {
		t.Fatalf("SaveScene custom create: got=%+v err=%v", custom, err)
	}
	custom.Name = "PR Review v2"
	if _, err := store.SaveScene(ctx, custom); err != nil {
		t.Fatalf("SaveScene custom update: %v", err)
	}
	if err := store.DeleteScene(ctx, custom.ID); err != nil {
		t.Fatalf("DeleteScene custom: %v", err)
	}
	if _, err := store.GetScene(ctx, custom.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}

	// Unknown ID on SaveScene returns ErrNotFound.
	if _, err := store.SaveScene(ctx, domain.Scene{ID: "missing-id", Name: "X", Prompt: "Y"}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unknown scene ID, got %v", err)
	}

	// AppStyleRule CRUD.
	rule, err := store.SaveAppStyleRule(ctx, domain.AppStyleRule{
		BundleID:     "com.apple.mail",
		AppName:      "Mail",
		SceneID:      "email",
		Instructions: "Keep brief",
		Enabled:      true,
	})
	if err != nil || rule.ID == 0 {
		t.Fatalf("SaveAppStyleRule create: got=%+v err=%v", rule, err)
	}
	rule.Instructions = "Keep polite"
	if _, err := store.SaveAppStyleRule(ctx, rule); err != nil {
		t.Fatalf("SaveAppStyleRule update: %v", err)
	}
	rules, err := store.ListAppStyleRules(ctx)
	if err != nil || len(rules) != 1 || rules[0].Instructions != "Keep polite" {
		t.Fatalf("ListAppStyleRules: got=%+v err=%v", rules, err)
	}
	if err := store.DeleteAppStyleRule(ctx, rule.ID); err != nil {
		t.Fatalf("DeleteAppStyleRule: %v", err)
	}
	if _, err := store.GetAppStyleRule(ctx, rule.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestHistoryAudioPathPersistenceAndCleanup(t *testing.T) {
	ctx := t.Context()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "mypeless.db")
	store, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	audioDir := store.AudioDir()
	if audioDir != filepath.Join(tmpDir, "audio") {
		t.Fatalf("AudioDir = %q, want %q", audioDir, filepath.Join(tmpDir, "audio"))
	}
	if err := os.MkdirAll(audioDir, 0o755); err != nil {
		t.Fatalf("mkdir audioDir: %v", err)
	}

	writeDummy := func(path string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("m4a"), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	assertExists := func(path string, want bool) {
		t.Helper()
		_, err := os.Stat(path)
		exists := err == nil
		if exists != want {
			t.Fatalf("file %s exists=%v, want %v (err=%v)", path, exists, want, err)
		}
	}

	p1 := filepath.Join(audioDir, "1.m4a")
	p2 := filepath.Join(audioDir, "2.m4a")
	p3 := filepath.Join(audioDir, "3.m4a")
	outside := filepath.Join(tmpDir, "outside.m4a")
	writeDummy(p1)
	writeDummy(p2)
	writeDummy(p3)
	writeDummy(outside)

	t0 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	e1, err := store.CreateHistory(ctx, domain.HistoryEntry{CreatedAt: t0, RawText: "one", AudioPath: p1})
	if err != nil {
		t.Fatalf("create e1: %v", err)
	}
	e2, err := store.CreateHistory(ctx, domain.HistoryEntry{CreatedAt: t0.Add(time.Minute), RawText: "two", AudioPath: p2})
	if err != nil {
		t.Fatalf("create e2: %v", err)
	}
	e3, err := store.CreateHistory(ctx, domain.HistoryEntry{CreatedAt: t0.Add(2 * time.Minute), RawText: "three", AudioPath: p3})
	if err != nil {
		t.Fatalf("create e3: %v", err)
	}
	eOut, err := store.CreateHistory(ctx, domain.HistoryEntry{CreatedAt: t0.Add(3 * time.Minute), RawText: "out", AudioPath: outside})
	if err != nil {
		t.Fatalf("create eOut: %v", err)
	}

	got, err := store.GetHistory(ctx, e1.ID)
	if err != nil || got.AudioPath != p1 {
		t.Fatalf("GetHistory AudioPath = %q, want %q (err=%v)", got.AudioPath, p1, err)
	}

	// DeleteHistory removes managed file.
	if err := store.DeleteHistory(ctx, e2.ID); err != nil {
		t.Fatalf("DeleteHistory e2: %v", err)
	}
	assertExists(p2, false)
	assertExists(p1, true)
	assertExists(p3, true)

	// DeleteHistory does not delete files outside AudioDir.
	if err := store.DeleteHistory(ctx, eOut.ID); err != nil {
		t.Fatalf("DeleteHistory eOut: %v", err)
	}
	assertExists(outside, true)

	// PruneHistory removes pruned entry's audio file.
	deleted, err := store.PruneHistory(ctx, domain.HistoryRetention{Enabled: true, MaxEntries: 1})
	if err != nil || deleted != 1 {
		t.Fatalf("PruneHistory: deleted=%d err=%v", deleted, err)
	}
	assertExists(p1, false)
	assertExists(p3, true)

	// ClearHistory removes remaining audio files.
	if err := store.ClearHistory(ctx); err != nil {
		t.Fatalf("ClearHistory: %v", err)
	}
	assertExists(p3, false)
	_ = e3
}

func TestPhoneTrackpadSettingsNormalizationAndPersistence(t *testing.T) {
	ctx := t.Context()

	// Domain defaults and normalization.
	defaults := domain.DefaultSettings()
	if defaults.PhoneTrackpad.DragMode != domain.TrackpadDragBoth ||
		!defaults.PhoneTrackpad.ThreeFingerDragEnabled() ||
		!defaults.PhoneTrackpad.DoubleTapDragEnabled() {
		t.Fatalf("unexpected default PhoneTrackpad: %+v", defaults.PhoneTrackpad)
	}
	for _, tc := range []struct {
		three, double bool
		want          domain.RemoteTrackpadDragMode
	}{
		{true, true, domain.TrackpadDragBoth},
		{true, false, domain.TrackpadDragThreeFinger},
		{false, true, domain.TrackpadDragDoubleTap},
		{false, false, domain.TrackpadDragOff},
	} {
		mode := domain.TrackpadDragModeFor(tc.three, tc.double)
		if mode != tc.want {
			t.Fatalf("TrackpadDragModeFor(%v,%v) = %q, want %q", tc.three, tc.double, mode, tc.want)
		}
		cfg := domain.RemoteTrackpadSettings{DragMode: mode}
		if cfg.Normalized().DragMode != tc.want ||
			cfg.ThreeFingerDragEnabled() != tc.three ||
			cfg.DoubleTapDragEnabled() != tc.double {
			t.Fatalf("unexpected normalized flags for %q: %+v", mode, cfg)
		}
	}
	for _, raw := range []domain.RemoteTrackpadDragMode{"", "unknown", "  "} {
		cfg := (domain.RemoteTrackpadSettings{DragMode: raw}).Normalized()
		if cfg.DragMode != domain.TrackpadDragBoth || !cfg.ThreeFingerDragEnabled() || !cfg.DoubleTapDragEnabled() {
			t.Fatalf("invalid/empty mode %q normalized to %+v, want both", raw, cfg)
		}
	}

	// SQLite persistence and legacy JSON fallback.
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	got, err := store.LoadSettings(ctx)
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if got.PhoneTrackpad.DragMode != domain.TrackpadDragBoth {
		t.Fatalf("new install PhoneTrackpad = %+v, want both", got.PhoneTrackpad)
	}

	for _, mode := range []domain.RemoteTrackpadDragMode{
		domain.TrackpadDragThreeFinger,
		domain.TrackpadDragDoubleTap,
		domain.TrackpadDragOff,
		domain.TrackpadDragBoth,
	} {
		got.PhoneTrackpad = domain.RemoteTrackpadSettings{DragMode: mode}
		if err := store.SaveSettings(ctx, got); err != nil {
			t.Fatalf("SaveSettings(%s): %v", mode, err)
		}
		loaded, err := store.LoadSettings(ctx)
		if err != nil || loaded.PhoneTrackpad.DragMode != mode {
			t.Fatalf("LoadSettings(%s) = %+v, err=%v", mode, loaded.PhoneTrackpad, err)
		}
	}

	// Legacy or invalid stored JSON normalizes to TrackpadDragBoth.
	for _, rawJSON := range []string{
		`{"language":"zh"}`,
		`{"language":"zh","phoneTrackpad":{"dragMode":"invalid_mode"}}`,
	} {
		if _, err := store.db.ExecContext(ctx, `UPDATE settings SET data = ? WHERE id = 1`, rawJSON); err != nil {
			t.Fatalf("update raw settings: %v", err)
		}
		loaded, err := store.LoadSettings(ctx)
		if err != nil {
			t.Fatalf("LoadSettings(%s): %v", rawJSON, err)
		}
		if loaded.PhoneTrackpad.DragMode != domain.TrackpadDragBoth {
			t.Fatalf("LoadSettings(%s) PhoneTrackpad = %+v, want both", rawJSON, loaded.PhoneTrackpad)
		}
	}
}

func TestTouchBarAndClipboardSyncSettingsPersistenceAndSync(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	// Defaults: Touch Bar enabled (Disabled=false), ClipboardSync mode=smart.
	got, err := store.LoadSettings(ctx)
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if got.TouchBar.Disabled {
		t.Fatalf("default TouchBar.Disabled = true, want false")
	}
	if got.ClipboardSync.Mode != domain.ClipboardSyncSmart {
		t.Fatalf("default ClipboardSync.Mode = %q, want %q", got.ClipboardSync.Mode, domain.ClipboardSyncSmart)
	}

	// Round-trip all ClipboardSync modes and TouchBar settings.
	for _, mode := range []domain.ClipboardSyncMode{
		domain.ClipboardSyncAuto,
		domain.ClipboardSyncManual,
		domain.ClipboardSyncOff,
		domain.ClipboardSyncSmart,
	} {
		got.TouchBar = domain.TouchBarSettings{
			Disabled: mode == domain.ClipboardSyncOff,
			CustomProfiles: []domain.TouchBarProfile{{
				ID:        "custom-notes",
				Name:      "Notes",
				MatchApps: []string{"com.apple.notes"},
				Items: []domain.TouchBarItem{{
					ID:        "notes.new",
					Label:     "New Note",
					Kind:      domain.TouchBarKindKey,
					Key:       "n",
					Modifiers: []domain.RemoteModifier{domain.RemoteCmd},
				}},
			}},
		}
		got.ClipboardSync = domain.ClipboardSyncSettings{Mode: mode}
		if err := store.SaveSettings(ctx, got); err != nil {
			t.Fatalf("SaveSettings(%s): %v", mode, err)
		}
		loaded, err := store.LoadSettings(ctx)
		if err != nil {
			t.Fatalf("LoadSettings(%s): %v", mode, err)
		}
		if loaded.ClipboardSync.Mode != mode {
			t.Fatalf("LoadSettings(%s) ClipboardSync.Mode = %q, want %q", mode, loaded.ClipboardSync.Mode, mode)
		}
		if loaded.TouchBar.Disabled != (mode == domain.ClipboardSyncOff) || len(loaded.TouchBar.CustomProfiles) != 1 {
			t.Fatalf("LoadSettings(%s) TouchBar = %+v", mode, loaded.TouchBar)
		}
	}

	// Legacy or invalid stored JSON normalizes ClipboardSync to smart and TouchBar to enabled.
	for _, rawJSON := range []string{
		`{"language":"zh"}`,
		`{"language":"zh","clipboardSync":{"mode":"bogus"}}`,
	} {
		if _, err := store.db.ExecContext(ctx, `UPDATE settings SET data = ? WHERE id = 1`, rawJSON); err != nil {
			t.Fatalf("update raw settings: %v", err)
		}
		loaded, err := store.LoadSettings(ctx)
		if err != nil {
			t.Fatalf("LoadSettings(%s): %v", rawJSON, err)
		}
		if loaded.TouchBar.Disabled {
			t.Fatalf("LoadSettings(%s) TouchBar.Disabled = true, want false", rawJSON)
		}
		if loaded.ClipboardSync.Mode != domain.ClipboardSyncSmart {
			t.Fatalf("LoadSettings(%s) ClipboardSync.Mode = %q, want smart", rawJSON, loaded.ClipboardSync.Mode)
		}
	}

	// iCloud sync Receive applies touchBar and clipboardSync events with normalization.
	if err := store.Join(ctx, newID()); err != nil {
		t.Fatalf("Join: %v", err)
	}
	peer := newID()
	if applied, err := store.Receive(ctx, peer, 1, "MacBook", Event{
		Kind:    "setting",
		Key:     "touchBar",
		Counter: 1,
		Device:  peer,
		Data:    []byte(`{"disabled":true}`),
	}, false); err != nil || !applied {
		t.Fatalf("Receive touchBar: applied=%v err=%v", applied, err)
	}
	if applied, err := store.Receive(ctx, peer, 2, "MacBook", Event{
		Kind:    "setting",
		Key:     "clipboardSync",
		Counter: 2,
		Device:  peer,
		Data:    []byte(`{"mode":"manual"}`),
	}, false); err != nil || !applied {
		t.Fatalf("Receive clipboardSync: applied=%v err=%v", applied, err)
	}
	synced, err := store.LoadSettings(ctx)
	if err != nil {
		t.Fatalf("LoadSettings after Receive: %v", err)
	}
	if !synced.TouchBar.Disabled || synced.ClipboardSync.Mode != domain.ClipboardSyncManual {
		t.Fatalf("after Receive: touchBar=%+v clipboardSync=%+v", synced.TouchBar, synced.ClipboardSync)
	}

	// Invalid clipboardSync mode received via sync normalizes to smart.
	if applied, err := store.Receive(ctx, peer, 3, "MacBook", Event{
		Kind:    "setting",
		Key:     "clipboardSync",
		Counter: 3,
		Device:  peer,
		Data:    []byte(`{"mode":"unknown"}`),
	}, false); err != nil || !applied {
		t.Fatalf("Receive invalid clipboardSync: applied=%v err=%v", applied, err)
	}
	synced, err = store.LoadSettings(ctx)
	if err != nil {
		t.Fatalf("LoadSettings after invalid Receive: %v", err)
	}
	if synced.ClipboardSync.Mode != domain.ClipboardSyncSmart {
		t.Fatalf("after invalid Receive: clipboardSync=%+v, want smart", synced.ClipboardSync)
	}
}
