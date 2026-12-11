package storage

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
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

func TestDictionaryStoreCRUDImportPreviewAndExport(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	word, err := store.CreateDictionaryEntry(ctx, domain.DictionaryEntry{
		Word:          "Kubernetes",
		Category:      "infra",
		Weight:        1.5,
		Pronunciation: "k8s",
		Aliases:       []string{"k8s", "kube"},
	})
	if err != nil {
		t.Fatalf("CreateDictionaryEntry: %v", err)
	}
	corr, err := store.CreateCorrection(ctx, domain.CorrectionRule{
		Pattern:     "k8",
		Replacement: "Kubernetes",
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("CreateCorrection: %v", err)
	}

	word.Weight = 2.0
	if _, err := store.UpdateDictionaryEntry(ctx, word); err != nil {
		t.Fatalf("UpdateDictionaryEntry: %v", err)
	}
	corr.Enabled = false
	if _, err := store.UpdateCorrection(ctx, corr); err != nil {
		t.Fatalf("UpdateCorrection: %v", err)
	}

	payload := `{"version":1,"words":[{"word":"Kubernetes"},{"word":"MyGo"}],"corrections":[{"pattern":"my go","replacement":"MyGo","enabled":true}]}`

	// Preview does not write.
	previewReport, err := store.ImportDictionary(ctx, domain.DictionaryJSON, strings.NewReader(payload), true)
	if err != nil {
		t.Fatalf("ImportDictionary preview: %v", err)
	}
	if previewReport.Accepted != 2 || previewReport.SkippedDuplicates != 1 {
		t.Fatalf("unexpected preview report: %+v", previewReport)
	}
	words, _ := store.ListDictionary(ctx)
	if len(words) != 1 {
		t.Fatalf("preview should not persist words, got %d", len(words))
	}

	// Commit import.
	commitReport, err := store.ImportDictionary(ctx, domain.DictionaryJSON, strings.NewReader(payload), false)
	if err != nil {
		t.Fatalf("ImportDictionary commit: %v", err)
	}
	if commitReport.Accepted != 2 || commitReport.SkippedDuplicates != 1 {
		t.Fatalf("unexpected commit report: %+v", commitReport)
	}

	words, _ = store.ListDictionary(ctx)
	corrs, _ := store.ListCorrections(ctx)
	if len(words) != 2 || len(corrs) != 2 {
		t.Fatalf("expected 2 words & 2 corrections, got %d & %d", len(words), len(corrs))
	}

	var csvOut bytes.Buffer
	if err := store.ExportDictionary(ctx, domain.DictionaryCSV, &csvOut); err != nil {
		t.Fatalf("ExportDictionary CSV: %v", err)
	}
	if !strings.Contains(csvOut.String(), "MyGo") || !strings.Contains(csvOut.String(), "my go") {
		t.Fatalf("unexpected CSV export: %s", csvOut.String())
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
