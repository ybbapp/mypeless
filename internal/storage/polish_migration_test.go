package storage

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestMigrateV8PolishFieldsAndZeroTokenGuard(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "legacy-v7.db")

	// Build a v1..v7 database to test backward-compatible migration to v8.
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations {
		if m.version >= 8 {
			break
		}
		for _, stmt := range m.stmts {
			if _, err := db.Exec(stmt); err != nil {
				t.Fatalf("migration %d: %v", m.version, err)
			}
		}
		if m.version == 3 {
			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			if err := initializeSync(tx); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := db.Exec(`INSERT INTO schema_migrations(version, applied_at) VALUES(?, 1)`, m.version); err != nil {
			t.Fatal(err)
		}
	}

	// Insert a legacy history entry like id=508 (timed-out polish with 0-token usage event).
	createdNs := time.Date(2026, 12, 18, 11, 28, 12, 0, time.UTC).UnixNano()
	res, err := db.Exec(`
		INSERT INTO history(created_at, raw_text, processed_text, provider, app_name, output_status, sync_id, origin_device_id, updated_at, sync_epoch)
		VALUES(?, '呃我记得之前有个接口', '呃我记得之前有个接口', 'omlx', 'Herdr', 'inserted', 'legacy-508', 'dev-1', ?, '')
	`, createdNs, createdNs)
	if err != nil {
		t.Fatal(err)
	}
	legacyID, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO usage_events(created_at, feature, trigger_kind, provider, model, matched_price_id, input_tokens, cache_read_tokens, cache_write_tokens, output_tokens, duration_ms, ttft_ms, tokens_per_sec, cost_usd, cache_savings_usd, local_free, pricing_matched, history_id)
		VALUES(?, 'polish', 'auto', 'openai', 'gpt-6-luna', '', 0, 0, 0, 0, 45006, 0, 0, 0, 0, 0, 0, ?)
	`, createdNs, legacyID); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopen through NewSQLiteStore to trigger v8 migration.
	store, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("NewSQLiteStore v8 migration: %v", err)
	}
	defer store.Close()

	// Verify legacy row keeps PolishStatus="" and does NOT trigger LLMUnpriced for 0-token failure.
	page, err := store.SearchHistory(ctx, domain.HistoryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(page.Entries))
	}
	legacy := page.Entries[0]
	if legacy.PolishStatus != "" || legacy.PolishMessage.Key != "" {
		t.Fatalf("legacy polish fields = %q / %+v, want empty", legacy.PolishStatus, legacy.PolishMessage)
	}
	if legacy.LLMUnpriced {
		t.Fatalf("0-token failed usage event must not set LLMUnpriced=true: %+v", legacy)
	}
	if legacy.EffectivePolishStatus() != domain.PolishFailed {
		t.Fatalf("legacy EffectivePolishStatus() = %q, want %q", legacy.EffectivePolishStatus(), domain.PolishFailed)
	}

	// Verify new entries persist and round-trip PolishStatus + PolishMessage through Create/Get/Update/Search.
	created, err := store.CreateHistory(ctx, domain.HistoryEntry{
		CreatedAt:     time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC),
		RawText:       "raw text",
		ProcessedText: "raw text",
		Provider:      domain.STTOMLX,
		OutputStatus:  domain.OutputInserted,
		PolishStatus:  domain.PolishFailed,
		PolishMessage: domain.Message{Key: "history.polishReason.timeout"},
	})
	if err != nil {
		t.Fatalf("CreateHistory: %v", err)
	}
	got, err := store.GetHistory(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetHistory: %v", err)
	}
	if got.PolishStatus != domain.PolishFailed || got.PolishMessage.Key != "history.polishReason.timeout" {
		t.Fatalf("GetHistory polish = %q / %+v", got.PolishStatus, got.PolishMessage)
	}

	// Verify genuine cloud call with tokens + pricing_matched=0 still reports LLMUnpriced=true.
	got.PolishStatus = domain.PolishDone
	got.PolishMessage = domain.Message{}
	got.ProcessedText = "Polished text."
	if _, err := store.UpdateHistory(ctx, got); err != nil {
		t.Fatalf("UpdateHistory: %v", err)
	}
	if _, err := store.RecordUsage(ctx, domain.UsageEvent{
		CreatedAt:      got.CreatedAt,
		Feature:        domain.UsageFeaturePolish,
		Provider:       "openai",
		Model:          "custom-cloud-model",
		InputTokens:    120,
		OutputTokens:   45,
		DurationMS:     800,
		LocalFree:      false,
		PricingMatched: false,
		HistoryID:      got.ID,
	}); err != nil {
		t.Fatal(err)
	}
	page, err = store.SearchHistory(ctx, domain.HistoryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if page.Entries[0].ID != got.ID || page.Entries[0].PolishStatus != domain.PolishDone || page.Entries[0].PolishMessage.Key != "" {
		t.Fatalf("updated search entry = %+v", page.Entries[0])
	}
	if !page.Entries[0].LLMUnpriced {
		t.Fatalf("expected non-zero-token unpriced cloud call to keep LLMUnpriced=true")
	}
}
