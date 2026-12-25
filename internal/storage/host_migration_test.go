package storage

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestAppStyleRuleHostMigrationAndCRUD(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "legacy_host.db")

	// Simulate an existing DB at schema version 9 (before host column existed).
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL);`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	for _, m := range migrations {
		if m.version >= 10 {
			continue
		}
		for _, stmt := range m.stmts {
			if _, err := db.ExecContext(ctx, stmt); err != nil {
				db.Close()
				t.Fatalf("apply legacy migration %d: %v", m.version, err)
			}
		}
		if m.version == 3 {
			if _, err := db.ExecContext(ctx, `INSERT INTO sync_state(device_id) VALUES('dev1')`); err != nil {
				db.Close()
				t.Fatal(err)
			}
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, 1)`, m.version); err != nil {
			db.Close()
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO app_style_rules (id, bundle_id, app_name, scene_id, instructions, enabled, sync_id, updated_at)
		VALUES (1, 'com.apple.mail', 'Mail', 'email', 'Keep polite.', 1, 'r1', 1);
	`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("NewSQLiteStore migration: %v", err)
	}

	// Legacy rule migrates with empty Host.
	legacy, err := store.GetAppStyleRule(ctx, 1)
	if err != nil || legacy.Host != "" || legacy.Instructions != "Keep polite." {
		t.Fatalf("legacy rule = %+v, err=%v", legacy, err)
	}

	// Re-open to verify migration is idempotent.
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer store.Close()

	// Reject rule with empty BundleID, AppName, and Host.
	if _, err := store.SaveAppStyleRule(ctx, domain.AppStyleRule{SceneID: "polish", Enabled: true}); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for empty target rule, got %v", err)
	}

	// Reject non-empty invalid Host even when AppName is provided (never silently wipe Host).
	if _, err := store.SaveAppStyleRule(ctx, domain.AppStyleRule{
		AppName: "Google Chrome",
		Host:    "file:///etc/passwd",
		SceneID: "polish",
		Enabled: true,
	}); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for invalid host with appName, got %v", err)
	}
	if _, err := store.SaveAppStyleRule(ctx, domain.AppStyleRule{
		AppName: "Google Chrome",
		Host:    "bad host!!",
		SceneID: "polish",
		Enabled: true,
	}); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for malformed host with appName, got %v", err)
	}

	// Create pure-host rule (normalized from full URL).
	hostOnly, err := store.SaveAppStyleRule(ctx, domain.AppStyleRule{
		Host:         "https://GitHub.com/org/repo",
		SceneID:      "code_comment",
		Instructions: "Concise PR comments.",
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("save pure host rule: %v", err)
	}
	if hostOnly.Host != "github.com" {
		t.Fatalf("hostOnly.Host = %q, want github.com", hostOnly.Host)
	}

	// Create App + wildcard host rule.
	appHost, err := store.SaveAppStyleRule(ctx, domain.AppStyleRule{
		AppName:      "Google Chrome",
		Host:         "*.Feishu.CN.",
		SceneID:      "meeting_notes",
		Instructions: "Bullet points.",
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("save app+host rule: %v", err)
	}
	if appHost.Host != "*.feishu.cn" {
		t.Fatalf("appHost.Host = %q, want *.feishu.cn", appHost.Host)
	}

	// Update host on existing rule.
	hostOnly.Host = "gitlab.com"
	updated, err := store.SaveAppStyleRule(ctx, hostOnly)
	if err != nil || updated.Host != "gitlab.com" {
		t.Fatalf("update host rule = %+v, err=%v", updated, err)
	}

	got, err := store.GetAppStyleRule(ctx, hostOnly.ID)
	if err != nil || got.Host != "gitlab.com" || got.AppName != "" || got.BundleID != "" {
		t.Fatalf("GetAppStyleRule = %+v, err=%v", got, err)
	}

	rules, err := store.ListAppStyleRules(ctx)
	if err != nil || len(rules) != 3 {
		t.Fatalf("ListAppStyleRules len=%d err=%v", len(rules), err)
	}
}
